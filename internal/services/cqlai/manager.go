package cqlai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// TunnelSource resolves an SSH tunnel to the local port it listens on. It
// returns an error unless the tunnel is open.
type TunnelSource interface {
	LocalPort(ctx context.Context, id string) (int, error)
}

// SecretSource reads a keychain entry. keychain.Store implements it.
type SecretSource interface {
	Get(ctx context.Context, service, account string) (string, error)
}

// GrantReader redeems a single-use file grant. files.Manager implements it.
type GrantReader interface {
	ReadGrant(ctx context.Context, token string) ([]byte, error)
}

// Logger receives session log lines. logging.Manager implements it. Lines
// never carry hosts, user names, statements or secrets.
type Logger interface {
	AddLog(ctx context.Context, logType, message string) error
}

// clusterSecretsService is the keychain service the renderer keeps the JSON
// of a connection's secrets in, under the connection ID as account.
const clusterSecretsService = "AxonOpsWorkbenchClustersSecrets"

// Limits bound what the sessions can do. Zero fields take the defaults.
type Limits struct {
	// MaxSessions caps open sessions, counting those still connecting.
	MaxSessions int
	// MaxCalls caps driver calls in flight in all sessions, abandoned ones
	// included (they hold their slot until the driver returns).
	MaxCalls int
	// MaxStatementBytes caps the size of one statement.
	MaxStatementBytes int
	// DefaultPageRows is the page size when the request has none; MaxPageRows
	// caps it.
	DefaultPageRows int
	MaxPageRows     int
	// MaxResultBytes caps the JSON-encoded size of one page's rows.
	MaxResultBytes int
	// MaxCursors caps the unfinished paged results a session keeps; the
	// oldest is dropped first.
	MaxCursors int
	// MaxListItems caps the entries of a metadata list.
	MaxListItems int
	// ConnectTimeout, ExecTimeout and MetadataTimeout are the defaults;
	// MaxTimeout caps a timeout the request asks for. The driver cannot stop
	// a connect, which holds a session and a call slot until it returns, and
	// it tries up to three protocol versions in turn, so connect timeouts
	// (the default included) are capped by MaxConnectTimeout, which is
	// smaller.
	ConnectTimeout    time.Duration
	MaxConnectTimeout time.Duration
	ExecTimeout       time.Duration
	MetadataTimeout   time.Duration
	MaxTimeout        time.Duration
	// AITimeout bounds one turn of an AI conversation, the provider's answer
	// included.
	AITimeout time.Duration
}

// DefaultLimits are the caps used when a field of Limits is zero.
var DefaultLimits = Limits{
	MaxSessions:       16,
	MaxCalls:          32,
	MaxStatementBytes: 256 * 1024,
	DefaultPageRows:   100,
	MaxPageRows:       5000,
	MaxResultBytes:    8 << 20,
	MaxCursors:        8,
	MaxListItems:      10000,
	ConnectTimeout:    30 * time.Second,
	MaxConnectTimeout: 60 * time.Second,
	ExecTimeout:       2 * time.Minute,
	MetadataTimeout:   60 * time.Second,
	MaxTimeout:        15 * time.Minute,
	AITimeout:         defaultAITimeout,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	setI := func(dst *int, v int) {
		if v > 0 {
			*dst = v
		}
	}
	setD := func(dst *time.Duration, v time.Duration) {
		if v > 0 {
			*dst = v
		}
	}
	setI(&d.MaxSessions, l.MaxSessions)
	setI(&d.MaxCalls, l.MaxCalls)
	setI(&d.MaxStatementBytes, l.MaxStatementBytes)
	setI(&d.DefaultPageRows, l.DefaultPageRows)
	setI(&d.MaxPageRows, l.MaxPageRows)
	setI(&d.MaxResultBytes, l.MaxResultBytes)
	setI(&d.MaxCursors, l.MaxCursors)
	setI(&d.MaxListItems, l.MaxListItems)
	setD(&d.ConnectTimeout, l.ConnectTimeout)
	setD(&d.MaxConnectTimeout, l.MaxConnectTimeout)
	setD(&d.ExecTimeout, l.ExecTimeout)
	setD(&d.MetadataTimeout, l.MetadataTimeout)
	setD(&d.MaxTimeout, l.MaxTimeout)
	setD(&d.AITimeout, l.AITimeout)
	d.DefaultPageRows = min(d.DefaultPageRows, d.MaxPageRows)
	d.MaxConnectTimeout = min(d.MaxConnectTimeout, d.MaxTimeout)
	d.ConnectTimeout = min(d.ConnectTimeout, d.MaxConnectTimeout)
	return d
}

// Option customises a Manager.
type Option func(*Manager)

// WithLimits replaces the default caps.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithTunnels sets how TunnelID is resolved. Without it TunnelID is refused.
func WithTunnels(t TunnelSource) Option { return func(m *Manager) { m.tunnels = t } }

// WithSecrets sets where SecretsID is read. Without it SecretsID is refused.
func WithSecrets(s SecretSource) Option { return func(m *Manager) { m.secrets = s } }

// WithGrants sets how certificate grants are redeemed. Without it grants are
// refused.
func WithGrants(g GrantReader) Option { return func(m *Manager) { m.grants = g } }

// WithLogger sets the session logger.
func WithLogger(l Logger) Option { return func(m *Manager) { m.log = l } }

// Manager owns the sessions. It must not be registered as a webview service;
// use Service.
type Manager struct {
	limits  Limits
	drv     Driver
	tunnels TunnelSource
	secrets SecretSource
	grants  GrantReader
	log     Logger
	// aiConfig reads the AI settings; nil refuses every question.
	aiConfig AIConfigSource
	// aiDiagnose explains a failed turn; nil sorts it from the error text.
	aiDiagnose AIDiagnose

	// calls bounds the driver calls in flight (each holds one slot).
	calls chan struct{}

	mu         sync.Mutex
	closed     bool
	connecting int
	sessions   map[string]*session
}

// NewManager returns a Manager that opens sessions with drv.
func NewManager(drv Driver, opts ...Option) *Manager {
	m := &Manager{limits: DefaultLimits, drv: drv, sessions: make(map[string]*session)}
	for _, o := range opts {
		o(m)
	}
	m.calls = make(chan struct{}, m.limits.MaxCalls)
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
		return "", ErrExecute
	}
	return hex.EncodeToString(b[:]), nil
}

// SSLRequest is the TLS setup of a connection. Each of the three files is
// given as PEM content or as a grant token from an open-file dialog, not as a
// path: the webview cannot make Go read a path it names.
type SSLRequest struct {
	Enabled            bool   `json:"enabled"`
	HostVerification   bool   `json:"hostVerification"`
	InsecureSkipVerify bool   `json:"insecureSkipVerify"`
	AllowLegacyCN      bool   `json:"allowLegacyCN"`
	CACert             string `json:"caCert"`
	CACertGrant        string `json:"caCertGrant"`
	ClientCert         string `json:"clientCert"`
	ClientCertGrant    string `json:"clientCertGrant"`
	ClientKey          string `json:"clientKey"`
	ClientKeyGrant     string `json:"clientKeyGrant"`
}

// ConnectRequest describes a session. Password and the PEM fields are
// one-shot: they are used for this call only.
type ConnectRequest struct {
	// Host and Port locate the node. Port defaults to 9042. They are ignored
	// when TunnelID is set: the session then connects to 127.0.0.1 on the
	// local port of that open SSH tunnel.
	Host     string `json:"host"`
	Port     int    `json:"port"`
	TunnelID string `json:"tunnelID"`
	// Username and Password are the credentials. SecretsID names a saved
	// connection whose keychain secrets hold them (JSON "username" and
	// "password"); explicit fields win over saved ones.
	Username  string `json:"username"`
	Password  string `json:"password"`
	SecretsID string `json:"secretsID"`
	// VaultPath is not supported by this service (see package documentation:
	// the ipc layer resolves Vault into Username and Password first); a value
	// is refused with ErrUnsupported rather than silently dropped.
	VaultPath string `json:"vaultPath"`
	Keyspace  string `json:"keyspace"`
	// Consistency is the default level of the session; empty is LOCAL_ONE.
	Consistency string     `json:"consistency"`
	SSL         SSLRequest `json:"ssl"`
	// ConnectTimeoutSeconds and RequestTimeoutSeconds are optional.
	ConnectTimeoutSeconds int `json:"connectTimeoutSeconds"`
	RequestTimeoutSeconds int `json:"requestTimeoutSeconds"`
}

// ConnectResult identifies the new session.
type ConnectResult struct {
	// ID is an opaque handle for the other calls.
	ID string `json:"id"`
	// Version is the Cassandra release version.
	Version string `json:"version"`
}

const (
	maxHostBytes    = 253
	maxSecretBytes  = 4096
	maxNameBytes    = 256
	maxPEMBytes     = 64 * 1024
	maxIDBytes      = 128
	maxErrorBytes   = 1024
	maxWarnings     = 16
	maxWarningBytes = 512
	maxSecretsJSON  = 64 * 1024
)

var connectLevels = map[string]bool{
	"ANY": true, "ONE": true, "TWO": true, "THREE": true, "QUORUM": true, "ALL": true,
	"LOCAL_QUORUM": true, "EACH_QUORUM": true, "LOCAL_ONE": true,
}

var queryLevels = func() map[string]bool {
	m := map[string]bool{"SERIAL": true, "LOCAL_SERIAL": true}
	for k := range connectLevels {
		m[k] = true
	}
	return m
}()

func plainText(s string, max int) bool {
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

// freeText accepts any UTF-8 without control characters.
func freeText(s string, max int) bool {
	if s == "" || len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validSecret(s string) bool {
	return len(s) <= maxSecretBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validRecordID(id string) bool {
	return freeText(id, maxIDBytes) && !strings.ContainsAny(id, "/:")
}

func clampSeconds(n int, def, max time.Duration) (time.Duration, bool) {
	if n < 0 {
		return 0, false
	}
	if n == 0 {
		return def, true
	}
	return min(time.Duration(n)*time.Second, max), true
}

// validHost accepts what a DNS name, an IPv4 address or an IPv6 literal (with
// brackets or a zone) is made of, and nothing else: bytes outside it are
// refused, not rewritten.
func validHost(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("._:-[]%", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// check validates the request without reading anything outside it, and
// builds the connect parameters that do not need the tunnel, the keychain or
// the grants.
func (m *Manager) check(r ConnectRequest) (ConnectParams, error) {
	var p ConnectParams
	if r.VaultPath != "" {
		return p, ErrUnsupported
	}
	if r.Port == 0 {
		r.Port = 9042
	}
	level := strings.ToUpper(strings.TrimSpace(r.Consistency))
	if level == "" {
		level = "LOCAL_ONE"
	}
	connT, ok1 := clampSeconds(r.ConnectTimeoutSeconds, m.limits.ConnectTimeout, m.limits.MaxConnectTimeout)
	// The driver's per-request timeout ends a request before any longer
	// Execute deadline does, so by default it is the Execute timeout.
	reqT, ok2 := clampSeconds(r.RequestTimeoutSeconds, m.limits.ExecTimeout, m.limits.MaxTimeout)
	switch {
	case !ok1, !ok2, !connectLevels[level],
		!validSecret(r.Username), !validSecret(r.Password),
		r.Keyspace != "" && !m.validName(r.Keyspace),
		r.TunnelID == "" && (!plainText(r.Host, maxHostBytes) || !validHost(r.Host) || r.Port < 1 || r.Port > 65535),
		r.TunnelID != "" && !validRecordID(r.TunnelID),
		r.SecretsID != "" && !validRecordID(r.SecretsID),
		!checkSSL(r.SSL):
		return p, ErrInvalidRequest
	}
	return ConnectParams{
		Host: strings.ToLower(r.Host), Port: r.Port, Keyspace: r.Keyspace, Consistency: level,
		Username: r.Username, Password: r.Password, ConnectTimeout: connT, RequestTimeout: reqT,
	}, nil
}

// checkSSL is the part of the TLS validation that needs no grant redeemed, so
// a request that is bound to fail does not use up single-use grants.
func checkSSL(r SSLRequest) bool {
	if !r.Enabled {
		return true
	}
	for _, f := range [][2]string{{r.CACert, r.CACertGrant}, {r.ClientCert, r.ClientCertGrant}, {r.ClientKey, r.ClientKeyGrant}} {
		if f[0] != "" && (f[1] != "" || len(f[0]) > maxPEMBytes || !strings.Contains(f[0], "-----BEGIN ")) {
			return false
		}
	}
	hasCert := r.ClientCert != "" || r.ClientCertGrant != ""
	hasKey := r.ClientKey != "" || r.ClientKeyGrant != ""
	return hasCert == hasKey
}

// resolve reads what the request names outside itself: the port of the
// tunnel, the saved credentials and the certificate grants. It runs after the
// session and call slots are taken, so a request the Manager would refuse for
// lack of room does not redeem a grant or read the keychain.
func (m *Manager) resolve(ctx context.Context, r ConnectRequest, p ConnectParams) (ConnectParams, error) {
	if r.TunnelID != "" {
		if m.tunnels == nil {
			return p, ErrTunnel
		}
		port, err := m.tunnels.LocalPort(ctx, r.TunnelID)
		if err != nil || port < 1 || port > 65535 {
			return p, ErrTunnel
		}
		p.Host, p.Port = "127.0.0.1", port
	}

	if r.SecretsID != "" && (p.Username == "" || p.Password == "") {
		u, pw, err := m.savedCredentials(ctx, r.SecretsID)
		if err != nil {
			return p, err
		}
		if p.Username == "" {
			p.Username = u
		}
		if p.Password == "" {
			p.Password = pw
		}
	}

	ssl, err := m.resolveSSL(ctx, r.SSL)
	if err != nil {
		return p, err
	}
	p.SSL = ssl
	return p, nil
}

func (m *Manager) savedCredentials(ctx context.Context, id string) (user, pass string, err error) {
	if m.secrets == nil {
		return "", "", ErrCredentials
	}
	raw, err := m.secrets.Get(ctx, clusterSecretsService, id)
	if err != nil || len(raw) > maxSecretsJSON {
		return "", "", ErrCredentials
	}
	var s struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil || !validSecret(s.Username) || !validSecret(s.Password) {
		return "", "", ErrCredentials
	}
	return s.Username, s.Password, nil
}

// pem returns the content or the redeemed grant, not both.
func (m *Manager) pem(ctx context.Context, content, grant string) ([]byte, error) {
	switch {
	case content != "" && grant != "":
		return nil, ErrInvalidRequest
	case content != "":
		if len(content) > maxPEMBytes || !strings.Contains(content, "-----BEGIN ") {
			return nil, ErrInvalidRequest
		}
		return []byte(content), nil
	case grant != "":
		if m.grants == nil {
			return nil, ErrGrant
		}
		b, err := m.grants.ReadGrant(ctx, grant)
		if err != nil || len(b) > maxPEMBytes || !strings.Contains(string(b), "-----BEGIN ") {
			return nil, ErrGrant
		}
		return b, nil
	}
	return nil, nil
}

func (m *Manager) resolveSSL(ctx context.Context, r SSLRequest) (SSLParams, error) {
	out := SSLParams{
		Enabled: r.Enabled, HostVerification: r.HostVerification,
		InsecureSkipVerify: r.InsecureSkipVerify, AllowLegacyCN: r.AllowLegacyCN,
	}
	if !r.Enabled {
		return SSLParams{}, nil
	}
	var err error
	if out.CACert, err = m.pem(ctx, r.CACert, r.CACertGrant); err != nil {
		return SSLParams{}, err
	}
	if out.ClientCert, err = m.pem(ctx, r.ClientCert, r.ClientCertGrant); err != nil {
		return SSLParams{}, err
	}
	if out.ClientKey, err = m.pem(ctx, r.ClientKey, r.ClientKeyGrant); err != nil {
		return SSLParams{}, err
	}
	if (out.ClientCert == nil) != (out.ClientKey == nil) {
		return SSLParams{}, ErrInvalidRequest
	}
	m.logf(ctx, "cqlai: TLS with CA "+pemSummary(out.CACert)+", client certificate "+pemSummary(out.ClientCert)+", client key "+pemSummary(out.ClientKey))
	return out, nil
}

// pemSummary says what a PEM input holds by its block types only, so a TLS
// failure can be told from missing or mislabelled material in the log.
func pemSummary(b []byte) string {
	if len(b) == 0 {
		return "none"
	}
	var types []string
	for rest := b; ; {
		var blk *pem.Block
		if blk, rest = pem.Decode(rest); blk == nil {
			break
		}
		if len(types) == 8 {
			types = append(types, "...")
			break
		}
		types = append(types, blk.Type)
	}
	if len(types) == 0 {
		return "not PEM"
	}
	return "[" + strings.Join(types, ", ") + "]"
}

// connectState is shared by Connect and the goroutine that opens the session,
// guarded by Manager.mu.
type connectState struct {
	abandoned  bool
	registered bool
	id         string
}

// Connect opens a session. The driver's constructor cannot be cancelled, so
// when ctx ends or the timeout expires Connect returns and the constructor
// finishes on its own goroutine; a session it then produces is closed. Such a
// goroutine keeps its call slot and its session slot until it returns.
func (m *Manager) Connect(ctx context.Context, req ConnectRequest) (ConnectResult, error) {
	if err := ctx.Err(); err != nil {
		return ConnectResult{}, err
	}
	p, err := m.check(req)
	if err != nil {
		return ConnectResult{}, err
	}
	id, err := newID()
	if err != nil {
		return ConnectResult{}, err
	}

	if err := m.reserve(); err != nil {
		return ConnectResult{}, err
	}
	// The slots are the goroutine's from here on; until it starts they go
	// back on any failure.
	if p, err = m.resolve(ctx, req, p); err != nil {
		m.unreserve()
		return ConnectResult{}, err
	}

	// The driver tries up to three protocol versions, each with its own
	// connect timeout (itself capped by MaxConnectTimeout).
	cctx, cancel := context.WithTimeoutCause(ctx, min(3*p.ConnectTimeout+5*time.Second, m.limits.MaxTimeout), ErrTimeout)
	st := &connectState{id: id}
	type opened struct {
		res ConnectResult
		err error
	}
	ch := make(chan opened, 1)

	go func() {
		defer cancel()
		var s Session
		var oerr error
		func() {
			defer func() {
				if recover() != nil {
					s, oerr = nil, ErrConnect
				}
			}()
			s, oerr = m.drv.Open(cctx, p)
		}()
		<-m.calls
		// Decided before the deferred cancel ends cctx.
		if oerr != nil && cctx.Err() != nil {
			oerr = mapCtx(cctx, ctx, oerr)
		}

		m.mu.Lock()
		m.connecting--
		switch {
		case oerr != nil || s == nil:
			m.mu.Unlock()
			if oerr == nil {
				oerr = ErrConnect
			}
			ch <- opened{err: oerr}
		case st.abandoned || m.closed:
			m.mu.Unlock()
			func() {
				defer func() { _ = recover() }()
				s.Close()
			}()
			ch <- opened{err: ErrClosed}
		default:
			ss := newSession(id, s, m.limits)
			m.sessions[id] = ss
			st.registered = true
			m.mu.Unlock()
			ch <- opened{res: ConnectResult{ID: id, Version: s.Version()}}
		}
	}()

	// finish logs the outcome whichever select arm delivers it.
	finish := func(r opened) (ConnectResult, error) {
		if r.err != nil {
			if c := Cause(r.err); c != "" {
				m.logf(ctx, "cqlai: connect failed: "+c)
			} else {
				m.logf(ctx, "cqlai: connect failed")
			}
			return ConnectResult{}, r.err
		}
		m.logf(ctx, "cqlai: session opened")
		return r.res, nil
	}

	select {
	case r := <-ch:
		return finish(r)
	case <-cctx.Done():
		// A result sent before the deferred cancel ended cctx wins; both
		// can be ready by the time this select runs.
		select {
		case r := <-ch:
			return finish(r)
		default:
		}
		m.mu.Lock()
		if st.registered {
			ss := m.sessions[id]
			delete(m.sessions, id)
			m.mu.Unlock()
			if ss != nil {
				ss.shutdown()
			}
		} else {
			st.abandoned = true
			m.mu.Unlock()
		}
		m.logf(ctx, "cqlai: connect failed")
		return ConnectResult{}, mapCtx(cctx, ctx, nil)
	}
}

// reserve takes a session slot and a call slot for a connect, or says why
// there is none. Both are cheap checks that need nothing from the request.
func (m *Manager) reserve() error {
	m.mu.Lock()
	switch {
	case m.closed:
		m.mu.Unlock()
		return ErrClosed
	case len(m.sessions)+m.connecting >= m.limits.MaxSessions:
		m.mu.Unlock()
		return ErrTooMany
	}
	m.connecting++
	m.mu.Unlock()
	select {
	case m.calls <- struct{}{}:
		return nil
	default:
		m.mu.Lock()
		m.connecting--
		m.mu.Unlock()
		return ErrBusy
	}
}

// unreserve gives back the slots of a connect that never started.
func (m *Manager) unreserve() {
	<-m.calls
	m.mu.Lock()
	m.connecting--
	m.mu.Unlock()
}

// mapCtx turns the end of cctx into the right error: the parent's own error
// if the caller gave up, ErrTimeout for the timeout, ErrCanceled for Cancel.
func mapCtx(cctx, parent context.Context, fallback error) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if cctx.Err() != nil {
		cause := context.Cause(cctx)
		if errors.Is(cause, ErrTimeout) || errors.Is(cause, ErrCanceled) {
			return cause
		}
		if errors.Is(cause, context.DeadlineExceeded) {
			return ErrTimeout
		}
		return ErrCanceled
	}
	return fallback
}

func (m *Manager) get(id string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	ss, ok := m.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	return ss, nil
}

// Close closes one session, aborting a running call.
func (m *Manager) Close(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	ss, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	ss.shutdown()
	m.logf(ctx, "cqlai: session closed")
	return nil
}

// CloseAll closes every session.
func (m *Manager) CloseAll(ctx context.Context) error {
	for _, ss := range m.drain() {
		ss.shutdown()
	}
	m.logf(ctx, "cqlai: all sessions closed")
	return nil
}

func (m *Manager) drain() []*session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*session, 0, len(m.sessions))
	for id, ss := range m.sessions {
		out = append(out, ss)
		delete(m.sessions, id)
	}
	return out
}

// Shutdown closes every session and refuses further connects. It is safe to
// call more than once.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	for _, ss := range m.drain() {
		ss.shutdown()
	}
}

// Cancel aborts the call running on a session, if any. It reports whether a
// call was running.
func (m *Manager) Cancel(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ss, err := m.get(id)
	if err != nil {
		return false, err
	}
	return ss.cancelRunning(), nil
}

// Status is the state of a session.
type Status struct {
	// State is "idle" or "busy".
	State   string `json:"state"`
	Version string `json:"version"`
}

// Status reports the state of a session.
func (m *Manager) Status(ctx context.Context, id string) (Status, error) {
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	ss, err := m.get(id)
	if err != nil {
		return Status{}, err
	}
	state := "idle"
	if ss.isBusy() {
		state = "busy"
	}
	return Status{State: state, Version: ss.version}, nil
}
