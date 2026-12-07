package vault

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/httpclient"
)

const (
	// MaxBody is the most of an answer that is read.
	MaxBody = 1 << 20
	// DefaultTimeout bounds one call to the server.
	DefaultTimeout = 15 * time.Second

	maxAddrLen      = 1024
	maxPathLen      = 512
	maxNamespaceLen = 256
	maxTokenLen     = 4096
	maxCABytes      = 1 << 20
	maxSecretBytes  = 2048
	shutdownBudget  = 10 * time.Second
)

// Settings say where a secret is. They hold no secret: the token is passed
// apart and the CA certificate is a certificate.
type Settings struct {
	// Addr is the server's address, such as https://vault.example.com:8200.
	// Empty falls back to BAO_ADDR, then VAULT_ADDR.
	Addr string
	// Path is the secret path, such as database/creds/readonly or
	// secret/data/cassandra. A leading v1/ is dropped.
	Path string
	// Namespace is sent as X-Vault-Namespace. Empty falls back to
	// BAO_NAMESPACE, then VAULT_NAMESPACE.
	Namespace string
	// CAPEM is the PEM content of the CA certificate that signed the server's.
	// Empty uses the CA file named by BAO_CACERT or VAULT_CACERT, if set, and
	// otherwise the system roots.
	CAPEM string
}

// Manager reads secrets and keeps track of the leases it was handed so that
// Shutdown can end those still open.
type Manager struct {
	timeout time.Duration
	budget  time.Duration // for Shutdown as a whole
	getenv  func(string) string

	mu     sync.Mutex
	leases map[*Lease]struct{}
}

// Option changes a Manager.
type Option func(*Manager)

// WithTimeout bounds each call to the server; the default is DefaultTimeout.
func WithTimeout(d time.Duration) Option {
	return func(m *Manager) {
		if d > 0 {
			m.timeout = d
		}
	}
}

// withShutdownBudget bounds Shutdown as a whole; the default is ten seconds.
func withShutdownBudget(d time.Duration) Option { return func(m *Manager) { m.budget = d } }

// WithEnv replaces the process environment the address, namespace and CA file
// fall back to.
func WithEnv(get func(string) string) Option {
	return func(m *Manager) {
		if get != nil {
			m.getenv = get
		}
	}
}

// NewManager makes a Manager.
func NewManager(opts ...Option) *Manager {
	m := &Manager{timeout: DefaultTimeout, budget: shutdownBudget, getenv: os.Getenv, leases: map[*Lease]struct{}{}}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Lease is the lease behind credentials read from a secrets engine. It holds
// what is needed to end it, the token included, and prints as a fixed text.
type Lease struct {
	m    *Manager
	c    *conn
	id   string
	once sync.Once
}

func (*Lease) String() string   { return "vault.Lease{" + redacted + "}" }
func (*Lease) GoString() string { return "vault.Lease{" + redacted + "}" }

// Format keeps a verb such as %+v from showing the token.
func (*Lease) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("vault.Lease{" + redacted + "}")) }

// Revoke ends the lease, once. A token that may read credentials is often not
// allowed to revoke them and the lease then runs out on its own, so a failure
// is not reported. It is safe on a nil Lease. The call is not cut short when
// ctx is canceled: that is when it matters.
func (l *Lease) Revoke(ctx context.Context) {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.m.mu.Lock()
		delete(l.m.leases, l)
		l.m.mu.Unlock()
		// A cancellation does not stop the revoke, a deadline bounds it.
		limit := l.m.timeout
		if d, ok := ctx.Deadline(); ok {
			limit = min(limit, max(time.Until(d), 0))
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
		defer cancel()
		body, err := json.Marshal(map[string]string{"lease_id": l.id})
		if err != nil {
			return
		}
		_, _, _ = l.c.do(rctx, http.MethodPut, "sys/leases/revoke", body)
	})
}

// Shutdown ends every lease still open, within a bounded time.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	open := make([]*Lease, 0, len(m.leases))
	for l := range m.leases {
		open = append(open, l)
	}
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), m.budget)
	defer cancel()
	var wg sync.WaitGroup
	for _, l := range open {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Revoke(ctx)
		}()
	}
	wg.Wait()
}

// conn is one server, one token, one namespace.
type conn struct {
	base      string // scheme://host[:port][/prefix], no trailing slash
	token     Secret
	namespace string
	client    *http.Client
	timeout   time.Duration
}

func (*conn) String() string   { return "vault.conn{" + redacted + "}" }
func (*conn) GoString() string { return "vault.conn{" + redacted + "}" }

// Format keeps a verb such as %+v from showing the token.
func (*conn) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("vault.conn{" + redacted + "}")) }

// ValidAddr says whether addr is an address this package will talk to: https,
// or http for the machine itself, with a host, no user name, no query and no
// fragment.
func ValidAddr(addr string) bool {
	_, err := parseAddr(addr)
	return err == nil
}

func parseAddr(addr string) (*url.URL, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" || len(addr) > maxAddrLen || !cleanText(addr) || strings.ContainsAny(addr, " \"'`<>\\") {
		return nil, ErrInvalidRequest
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, ErrInvalidRequest
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !loopback(u.Hostname()) {
			return nil, ErrInvalidRequest
		}
	default:
		return nil, ErrInvalidRequest
	}
	u.Scheme = strings.ToLower(u.Scheme)
	return u, nil
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// cleanText is valid UTF-8 without control characters.
func cleanText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// escapePath is the secret path as it goes into the URL, or false when it is
// not a plain path: empty, with an empty, . or .. part, a query or a fragment.
func escapePath(path string) (string, bool) {
	path = strings.Trim(strings.TrimSpace(path), "/")
	path = strings.TrimPrefix(path, "v1/")
	if path == "" || len(path) > maxPathLen || !cleanText(path) || strings.ContainsAny(path, "?#\\") {
		return "", false
	}
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", false
		}
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/"), true
}

func (m *Manager) env(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(m.getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

// client builds the connection's client. A CA given with the settings
// or named by BAO_CACERT or VAULT_CACERT is the only root trusted; otherwise
// the shared constructor applies the proxy variables and the system roots plus
// any SSL_CERT_FILE or SSL_CERT_DIR bundle.
func (m *Manager) client(caPEM string) (*http.Client, error) {
	pem := []byte(caPEM)
	if len(pem) == 0 {
		if file := m.env("BAO_CACERT", "VAULT_CACERT"); file != "" {
			f, err := os.Open(file) //nolint:gosec // G304: the machine owner's own setting, as the vault and bao tools read it
			if err != nil {
				return nil, ErrCA
			}
			defer func() { _ = f.Close() }()
			if pem, err = io.ReadAll(io.LimitReader(f, maxCABytes+1)); err != nil {
				return nil, ErrCA
			}
		}
	}
	if len(pem) > maxCABytes {
		return nil, ErrCA
	}
	c, err := httpclient.NewClient(httpclient.Options{
		Getenv: m.getenv, RootPEM: pem, Timeout: m.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
	if err != nil {
		return nil, ErrCA
	}
	return c, nil
}

// Credentials reads the username and password at s.Path with token. The lease
// is nil when the answer carried none (a key-value secret); otherwise it is
// tracked until it is revoked or Shutdown.
func (m *Manager) Credentials(ctx context.Context, s Settings, token Secret) (Credentials, *Lease, error) {
	addr := s.Addr
	if strings.TrimSpace(addr) == "" {
		addr = m.env("BAO_ADDR", "VAULT_ADDR")
	}
	u, err := parseAddr(addr)
	if err != nil {
		return Credentials{}, nil, err
	}
	path, ok := escapePath(s.Path)
	if !ok {
		return Credentials{}, nil, ErrInvalidRequest
	}
	ns := strings.TrimSpace(s.Namespace)
	if ns == "" {
		ns = m.env("BAO_NAMESPACE", "VAULT_NAMESPACE")
	}
	if len(ns) > maxNamespaceLen || !cleanText(ns) {
		return Credentials{}, nil, ErrInvalidRequest
	}
	tok := Secret(strings.TrimSpace(token.Reveal()))
	if tok == "" {
		return Credentials{}, nil, ErrNoToken
	}
	if len(tok) > maxTokenLen || !cleanText(tok.Reveal()) {
		return Credentials{}, nil, ErrInvalidRequest
	}
	hc, err := m.client(s.CAPEM)
	if err != nil {
		return Credentials{}, nil, err
	}
	c := &conn{
		base:      u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/"),
		token:     tok,
		namespace: ns,
		client:    hc,
		timeout:   m.timeout,
	}
	rctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	status, data, err := c.do(rctx, http.MethodGet, path, nil)
	if err != nil {
		return Credentials{}, nil, err
	}
	switch {
	case status == http.StatusOK:
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return Credentials{}, nil, ErrDenied
	case status == http.StatusNotFound:
		return Credentials{}, nil, ErrNotFound
	case status >= 300 && status < 400:
		return Credentials{}, nil, ErrRedirect
	default:
		return Credentials{}, nil, ErrResponse
	}
	creds, leaseID, err := parseSecret(data)
	if err != nil {
		return Credentials{}, nil, err
	}
	if leaseID == "" {
		return creds, nil, nil
	}
	l := &Lease{m: m, c: c, id: leaseID}
	m.mu.Lock()
	m.leases[l] = struct{}{}
	m.mu.Unlock()
	return creds, l, nil
}

// do sends one request and returns the status and the body, read up to
// MaxBody. A redirect is not followed: its status is returned.
func (c *conn) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/v1/"+path, rd)
	if err != nil {
		return 0, nil, ErrInvalidRequest
	}
	req.Header.Set("X-Vault-Token", c.token.Reveal())
	req.Header.Set("X-Vault-Request", "true")
	req.Header.Set("Accept", "application/json")
	if c.namespace != "" {
		req.Header.Set("X-Vault-Namespace", c.namespace)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	defer c.client.CloseIdleConnections()
	res, err := c.client.Do(req)
	if err != nil {
		return 0, nil, classify(ctx, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.ContentLength > MaxBody {
		return res.StatusCode, nil, ErrResponse
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, MaxBody+1))
	if err != nil {
		return 0, nil, classify(ctx, err)
	}
	if len(data) > MaxBody {
		return res.StatusCode, nil, ErrResponse
	}
	return res.StatusCode, data, nil
}

func classify(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	var (
		verify  *tls.CertificateVerificationError
		unknown x509.UnknownAuthorityError
		host    x509.HostnameError
		invalid x509.CertificateInvalidError
		record  tls.RecordHeaderError
		netErr  net.Error
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrTimeout
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &host),
		errors.As(err, &invalid), errors.As(err, &record):
		return ErrTLS
	case errors.Is(err, context.Canceled):
		return context.Canceled
	}
	return ErrUnreachable
}

// parseSecret takes the username and password out of a Vault answer: the
// data of a database secrets engine and of a KV version 1 secret has them
// directly, a KV version 2 secret one level down. The lease is the answer's
// lease_id.
func parseSecret(body []byte) (Credentials, string, error) {
	var res struct {
		LeaseID string                     `json:"lease_id"`
		Data    map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &res); err != nil || res.Data == nil {
		return Credentials{}, "", ErrResponse
	}
	text := func(m map[string]json.RawMessage, key string) string {
		var s string
		if raw, ok := m[key]; ok && json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	user, pass := text(res.Data, "username"), text(res.Data, "password")
	lease := res.LeaseID
	if user == "" || pass == "" {
		var inner map[string]json.RawMessage
		if raw, ok := res.Data["data"]; ok && json.Unmarshal(raw, &inner) == nil {
			user, pass = text(inner, "username"), text(inner, "password")
			lease = ""
		}
	}
	if user == "" || pass == "" || len(user) > maxSecretBytes || len(pass) > maxSecretBytes ||
		!utf8.ValidString(user) || !utf8.ValidString(pass) || strings.ContainsRune(user, 0) || strings.ContainsRune(pass, 0) {
		return Credentials{}, "", ErrResponse
	}
	if len(lease) > maxPathLen || !cleanText(lease) {
		lease = ""
	}
	return Credentials{Username: user, Password: Secret(pass)}, lease, nil
}
