package sshtunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

// KeyReader redeems a single-use key file grant. files.Manager implements it.
type KeyReader interface {
	ReadGrant(ctx context.Context, token string) ([]byte, error)
}

// ConfigSource reads the app config. config.Store implements it.
type ConfigSource interface {
	Get(ctx context.Context, section, key string) (value string, found bool, err error)
}

// Logger receives session log lines. logging.Manager implements it. Lines
// never carry hosts, user names or secrets.
type Logger interface {
	AddLog(ctx context.Context, logType, message string) error
}

// Limits bound what the tunnels can do. Zero fields take the defaults.
type Limits struct {
	// MaxTunnels caps tunnels, counting those still connecting and those
	// whose server dropped but that were not closed yet.
	MaxTunnels int
	// MaxConns caps simultaneous forwarded connections per tunnel; further
	// ones are closed at once.
	MaxConns int
	// KeepAliveInterval is the time between keepalive requests.
	KeepAliveInterval time.Duration
	// KeepAliveTimeout is how long a keepalive reply may take before the
	// tunnel is considered lost.
	KeepAliveTimeout time.Duration
}

// DefaultLimits are the caps used when a field of Limits is zero.
var DefaultLimits = Limits{
	MaxTunnels:        16,
	MaxConns:          64,
	KeepAliveInterval: 30 * time.Second,
	KeepAliveTimeout:  15 * time.Second,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxTunnels > 0 {
		d.MaxTunnels = l.MaxTunnels
	}
	if l.MaxConns > 0 {
		d.MaxConns = l.MaxConns
	}
	if l.KeepAliveInterval > 0 {
		d.KeepAliveInterval = l.KeepAliveInterval
	}
	if l.KeepAliveTimeout > 0 {
		d.KeepAliveTimeout = l.KeepAliveTimeout
	}
	return d
}

// Caps on request fields.
const (
	maxHostBytes       = 253
	maxUserBytes       = 128
	maxPasswordBytes   = 4096
	maxPassphraseBytes = 4096
	maxKeyBytes        = 64 * 1024

	defaultTimeout = 60 * time.Second
	minTimeout     = time.Second
	maxTimeout     = 10 * time.Minute
)

// OpenRequest describes a tunnel. The secret fields are one-shot: they are
// used for this call only.
type OpenRequest struct {
	// Host and Port locate the SSH server. Port defaults to 22.
	Host string `json:"host"`
	Port int    `json:"port"`
	// Username logs in on the SSH server.
	Username string `json:"username"`
	// Password, PrivateKey (the key's content) and KeyGrant (a token from an
	// open-file dialog) are the credentials; at least one is needed, and
	// PrivateKey and KeyGrant exclude each other. Passphrase unlocks an
	// encrypted key.
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
	KeyGrant   string `json:"keyGrant"`
	Passphrase string `json:"passphrase"`
	// DstAddr and DstPort are the destination as the SSH server sees it.
	// DstAddr defaults to 127.0.0.1.
	DstAddr string `json:"dstAddr"`
	DstPort int    `json:"dstPort"`
}

// OpenResult identifies the new tunnel.
type OpenResult struct {
	// ID is an opaque handle for Status and Close.
	ID string `json:"id"`
	// LocalPort is the 127.0.0.1 port that forwards to the destination.
	LocalPort int `json:"localPort"`
}

// Tunnel states.
const (
	StateConnecting = "connecting"
	StateOpen       = "open"
	// StateLost means the SSH connection ended (the server dropped it or a
	// keepalive went unanswered). The tunnel no longer forwards; Close
	// releases its slot.
	StateLost = "lost"
)

// Status is what Status reports about a tunnel.
type Status struct {
	State     string `json:"state"`
	LocalPort int    `json:"localPort"`
}

// Option customises a Manager.
type Option func(*Manager)

// WithLimits replaces the default caps.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithKeyReader sets how KeyGrant tokens are redeemed. Without one KeyGrant
// is refused.
func WithKeyReader(r KeyReader) Option { return func(m *Manager) { m.keys = r } }

// WithConfig sets where the readyTimeout and forwardTimeout come from.
func WithConfig(c ConfigSource) Option { return func(m *Manager) { m.cfg = c } }

// WithLogger sets the session logger.
func WithLogger(l Logger) Option { return func(m *Manager) { m.log = l } }

// Manager owns the tunnels. It must not be registered as a webview service;
// use Service.
type Manager struct {
	limits Limits
	hosts  HostKeyStore
	keys   KeyReader
	cfg    ConfigSource
	log    Logger

	// hostMu serialises check-then-trust of host keys, so two first
	// connections to one server cannot store different keys.
	hostMu sync.Mutex

	mu      sync.Mutex
	closed  bool
	entries map[string]*entry
	// labels maps an owner's label to the ID of the entry that carries it, and
	// queued holds labels whose creation was terminated before it began (see
	// labels.go). Both are guarded by mu.
	labels map[string]string
	queued map[string]time.Time
	now    func() time.Time
}

type entry struct {
	cancel     context.CancelFunc // set while connecting
	t          *tunnel            // set once open
	label      string             // the owner's name for it, or ""
	terminated bool               // ended by Terminate; under Manager.mu
}

// NewManager returns a Manager. A nil hosts store keeps trusted keys in
// memory for the life of the process.
func NewManager(hosts HostKeyStore, opts ...Option) *Manager {
	if hosts == nil {
		hosts = NewMemoryHostKeys()
	}
	m := &Manager{limits: DefaultLimits, hosts: hosts, entries: make(map[string]*entry), labels: map[string]string{}, queued: map[string]time.Time{}, now: time.Now}
	for _, o := range opts {
		o(m)
	}
	return m
}

func (m *Manager) logf(ctx context.Context, msg string) {
	if m.log != nil {
		_ = m.log.AddLog(ctx, "network", msg)
	}
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrConnect
	}
	return hex.EncodeToString(b[:]), nil
}

func cleanText(s string, max int) bool {
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

// normalize checks the request and fills the defaults.
func normalize(r OpenRequest) (OpenRequest, error) {
	if r.Port == 0 {
		r.Port = 22
	}
	if r.DstAddr == "" {
		r.DstAddr = "127.0.0.1"
	}
	r.Host = strings.ToLower(strings.TrimSuffix(r.Host, "."))
	switch {
	case !cleanText(r.Host, maxHostBytes), !cleanText(r.DstAddr, maxHostBytes),
		!validPort(r.Port), !validPort(r.DstPort),
		r.Username == "" || len(r.Username) > maxUserBytes || !utf8.ValidString(r.Username) || strings.ContainsAny(r.Username, "\x00\r\n"),
		len(r.Password) > maxPasswordBytes, len(r.Passphrase) > maxPassphraseBytes, len(r.PrivateKey) > maxKeyBytes,
		strings.ContainsRune(r.Password, 0), strings.ContainsRune(r.Passphrase, 0),
		r.PrivateKey != "" && r.KeyGrant != "",
		r.Password == "" && r.PrivateKey == "" && r.KeyGrant == "":
		return r, ErrInvalidRequest
	}
	return r, nil
}

// timeouts reads [sshtunnel] readyTimeout and forwardTimeout (milliseconds).
// A missing, non-numeric or zero value is 60 s, as in parseInt(..) || 60000.
func (m *Manager) timeouts(ctx context.Context) (ready, forward time.Duration) {
	get := func(key string) time.Duration {
		if m.cfg == nil {
			return defaultTimeout
		}
		v, ok, err := m.cfg.Get(ctx, "sshtunnel", key)
		if err != nil || !ok {
			return defaultTimeout
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			return defaultTimeout
		}
		d := time.Duration(n) * time.Millisecond
		return min(max(d, minTimeout), maxTimeout)
	}
	return get("readyTimeout"), get("forwardTimeout")
}

// signer builds the private key signer from the request, redeeming a grant if
// needed.
func (m *Manager) signer(ctx context.Context, r OpenRequest) (ssh.Signer, error) {
	pem := []byte(r.PrivateKey)
	if r.KeyGrant != "" {
		if m.keys == nil {
			return nil, ErrGrant
		}
		b, err := m.keys.ReadGrant(ctx, r.KeyGrant)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			return nil, ErrGrant
		}
		if len(b) > maxKeyBytes {
			return nil, ErrGrant
		}
		pem = b
	}
	if len(pem) == 0 {
		return nil, nil
	}
	var (
		s   ssh.Signer
		err error
	)
	if r.Passphrase != "" {
		s, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(r.Passphrase))
	} else {
		s, err = ssh.ParsePrivateKey(pem)
	}
	if err != nil {
		return nil, ErrKey // the parser's text can describe the key
	}
	return s, nil
}

// reserve takes a slot and returns the new ID.
func (m *Manager) reserve(e *entry) (string, error) {
	id, err := newID()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", ErrClosed
	}
	if len(m.entries) >= m.limits.MaxTunnels {
		return "", ErrTooMany
	}
	if e.label != "" {
		if m.takeQueued(e.label) {
			return "", ErrTerminated
		}
		if _, taken := m.labels[e.label]; taken {
			return "", ErrInvalidRequest
		}
		m.labels[e.label] = id
	}
	m.entries[id] = e
	return id, nil
}

func (m *Manager) release(id string) {
	m.mu.Lock()
	m.drop(id)
	m.mu.Unlock()
}

// drop removes an entry and its label. The caller holds mu.
func (m *Manager) drop(id string) *entry {
	e, ok := m.entries[id]
	if !ok {
		return nil
	}
	delete(m.entries, id)
	if e.label != "" && m.labels[e.label] == id {
		delete(m.labels, e.label)
	}
	return e
}

// Open connects to the SSH server, checks the destination and starts
// forwarding. It blocks until the tunnel is ready, fails or ctx ends;
// cancelling ctx (or CloseAll) aborts a tunnel that is still connecting.
func (m *Manager) Open(ctx context.Context, req OpenRequest) (OpenResult, error) {
	return m.open(ctx, "", req)
}

func (m *Manager) open(ctx context.Context, label string, req OpenRequest) (OpenResult, error) {
	if err := ctx.Err(); err != nil {
		return OpenResult{}, err
	}
	r, err := normalize(req)
	if err != nil {
		return OpenResult{}, err
	}
	octx, cancel := context.WithCancel(ctx)
	defer cancel()
	e := &entry{cancel: cancel, label: label}
	id, err := m.reserve(e)
	if err != nil {
		return OpenResult{}, err
	}

	t, err := m.connect(octx, r)
	if err != nil {
		m.release(id)
		if ctx.Err() == nil && octx.Err() != nil {
			err = m.abortReason(e) // CloseAll, shutdown or Terminate aborted it
		}
		m.logf(ctx, "SSH tunnel could not be opened: "+reason(err))
		return OpenResult{}, err
	}

	m.mu.Lock()
	cur, ok := m.entries[id]
	if ok && cur == e && !m.closed && octx.Err() == nil {
		e.t = t
		e.cancel = nil
	} else {
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		t.Close()
		m.release(id)
		if ctx.Err() != nil {
			return OpenResult{}, ctx.Err()
		}
		return OpenResult{}, m.abortReason(e)
	}
	m.logf(ctx, "An SSH tunnel is open")
	return OpenResult{ID: id, LocalPort: t.port}, nil
}

func reason(err error) string {
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return s.Error()
		}
	}
	return "canceled"
}

// Status reports the state of a tunnel.
func (m *Manager) Status(ctx context.Context, id string) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	e, ok := m.entries[id]
	var t *tunnel
	if ok {
		t = e.t // written by Open under m.mu
	}
	m.mu.Unlock()
	if !ok {
		return Status{}, ErrNotFound
	}
	if t == nil {
		return Status{State: StateConnecting}, nil
	}
	return Status{State: t.state(), LocalPort: t.port}, nil
}

// Close closes one tunnel (or aborts it while it connects), stops its
// goroutines and frees its slot.
func (m *Manager) Close(ctx context.Context, id string) error {
	m.mu.Lock()
	e := m.drop(id)
	m.mu.Unlock()
	if e == nil {
		return ErrNotFound
	}
	m.stop(e)
	return nil
}

func (m *Manager) stop(e *entry) {
	m.mu.Lock()
	cancel, t := e.cancel, e.t
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if t != nil {
		t.Close()
	}
}

// CloseAll closes every tunnel and aborts those still connecting.
func (m *Manager) CloseAll(ctx context.Context) error {
	m.mu.Lock()
	all := make([]*entry, 0, len(m.entries))
	for id, e := range m.entries {
		all = append(all, e)
		m.drop(id)
	}
	m.mu.Unlock()
	for _, e := range all {
		m.stop(e)
	}
	return nil
}

// Shutdown closes every tunnel and makes later Open calls fail with
// ErrClosed. Call it when the app exits.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	_ = m.CloseAll(context.Background())
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}
