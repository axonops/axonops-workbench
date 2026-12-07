package vault

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const goodToken = "s.tok-3n-Zx9"

// standIn is a Vault server that answers a few paths.
type standIn struct {
	*httptest.Server
	mu      sync.Mutex
	revoked []string
	ns      string
	hits    atomic.Int32
}

func newStandIn(t *testing.T, tls bool) *standIn {
	t.Helper()
	s := &standIn{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		s.ns = r.Header.Get("X-Vault-Namespace")
		s.mu.Unlock()
		if r.Header.Get("X-Vault-Token") != goodToken {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"errors":["permission denied"]}`)
			return
		}
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/sys/leases/revoke":
			var b struct {
				LeaseID string `json:"lease_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			s.mu.Lock()
			s.revoked = append(s.revoked, b.LeaseID)
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/secret/cassandra":
			_, _ = io.WriteString(w, `{"data":{"username":"kvuser","password":"kvpass"}}`)
		case r.URL.Path == "/v1/secret/data/cassandra":
			_, _ = io.WriteString(w, `{"data":{"data":{"username":"v2user","password":"v2pass"},"metadata":{"version":3}}}`)
		case r.URL.Path == "/v1/database/creds/readonly":
			_, _ = io.WriteString(w, `{"lease_id":"database/creds/readonly/abc123","lease_duration":3600,"data":{"username":"v-token-ro-1","password":"A1b-2"}}`)
		case r.URL.Path == "/v1/secret/nopass":
			_, _ = io.WriteString(w, `{"data":{"username":"only"}}`)
		case r.URL.Path == "/v1/secret/notjson":
			_, _ = io.WriteString(w, `<html>`)
		case r.URL.Path == "/v1/secret/huge":
			_, _ = io.WriteString(w, `{"data":{"username":"u","password":"p","pad":"`)
			_, _ = io.WriteString(w, strings.Repeat("x", MaxBody))
			_, _ = io.WriteString(w, `"}}`)
		case r.URL.Path == "/v1/secret/hugechunked":
			w.Header().Set("Content-Type", "application/json")
			fl := w.(http.Flusher)
			_, _ = io.WriteString(w, `{"data":{"username":"u","password":"p","pad":"`)
			fl.Flush()
			_, _ = io.WriteString(w, strings.Repeat("x", MaxBody))
		case r.URL.Path == "/v1/secret/slow":
			select {
			case <-time.After(3 * time.Second):
			case <-r.Context().Done():
			}
			_, _ = io.WriteString(w, `{"data":{"username":"u","password":"p"}}`)
		case r.URL.Path == "/v1/secret/moved":
			http.Redirect(w, r, "http://127.0.0.1:1/v1/secret/cassandra", http.StatusTemporaryRedirect)
		case r.URL.Path == "/v1/secret/error":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"errors":["boom with the token `+goodToken+`"]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errors":[]}`)
		}
	})
	if tls {
		s.Server = httptest.NewTLSServer(h)
	} else {
		s.Server = httptest.NewServer(h)
	}
	t.Cleanup(s.Close)
	return s
}

func (s *standIn) namespace() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ns
}

func (s *standIn) revokedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.revoked...)
}

func caPEM(s *httptest.Server) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
}

func noEnv(string) string { return "" }

func newMgr(opts ...Option) *Manager {
	return NewManager(append([]Option{WithEnv(noEnv)}, opts...)...)
}

func TestCredentials_KVv1(t *testing.T) {
	s := newStandIn(t, false)
	c, l, err := newMgr().Credentials(context.Background(), Settings{Addr: s.URL, Path: "secret/cassandra", Namespace: "team-a"}, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "kvuser" || c.Password.Reveal() != "kvpass" || l != nil {
		t.Fatalf("got %v lease=%v", c.Username, l)
	}
	if got := s.namespace(); got != "team-a" {
		t.Fatalf("namespace header %q", got)
	}
}

func TestCredentials_KVv2(t *testing.T) {
	s := newStandIn(t, false)
	c, l, err := newMgr().Credentials(context.Background(), Settings{Addr: s.URL + "/", Path: "/v1/secret/data/cassandra/"}, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "v2user" || c.Password.Reveal() != "v2pass" || l != nil {
		t.Fatalf("got %v lease=%v", c.Username, l)
	}
}

func TestCredentials_DatabaseEngineLeaseRevoked(t *testing.T) {
	s := newStandIn(t, false)
	m := newMgr()
	c, l, err := m.Credentials(context.Background(), Settings{Addr: s.URL, Path: "database/creds/readonly"}, " "+goodToken+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Username != "v-token-ro-1" || l == nil {
		t.Fatalf("got %v lease=%v", c.Username, l)
	}
	l.Revoke(context.Background())
	l.Revoke(context.Background())
	if got := s.revokedIDs(); len(got) != 1 || got[0] != "database/creds/readonly/abc123" {
		t.Fatalf("revoked %v", got)
	}
}

func TestShutdown_RevokesOpenLeases(t *testing.T) {
	s := newStandIn(t, false)
	m := newMgr()
	for range 2 {
		if _, _, err := m.Credentials(context.Background(), Settings{Addr: s.URL, Path: "database/creds/readonly"}, goodToken); err != nil {
			t.Fatal(err)
		}
	}
	_, l, _ := m.Credentials(context.Background(), Settings{Addr: s.URL, Path: "database/creds/readonly"}, goodToken)
	l.Revoke(context.Background())
	before := len(s.revokedIDs())
	m.Shutdown()
	if got := len(s.revokedIDs()); got != before+2 {
		t.Fatalf("revoked %d after shutdown, %d before", got, before)
	}
	m.Shutdown()
	if len(s.revokedIDs()) != before+2 {
		t.Fatal("a lease was revoked twice")
	}
}

func TestShutdown_IsBoundedWhenARevokeHangs(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			<-hang
			return
		}
		_, _ = io.WriteString(w, `{"lease_id":"l1","data":{"username":"u","password":"p"}}`)
	}))
	defer srv.Close()
	defer close(hang)
	m := newMgr(WithTimeout(5*time.Second), withShutdownBudget(200*time.Millisecond))
	for range 2 {
		if _, _, err := m.Credentials(context.Background(), Settings{Addr: srv.URL, Path: "a/b"}, goodToken); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	m.Shutdown()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Shutdown took %v with a 200ms budget", d)
	}
}

func TestRevoke_SurvivesCanceledContextAndFailure(t *testing.T) {
	s := newStandIn(t, false)
	m := newMgr()
	_, l, err := m.Credentials(context.Background(), Settings{Addr: s.URL, Path: "database/creds/readonly"}, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.Revoke(ctx)
	if len(s.revokedIDs()) != 1 {
		t.Fatal("a canceled context stopped the revoke")
	}
	s.Close()
	_, l2, _ := (&Manager{timeout: time.Second, getenv: noEnv, leases: map[*Lease]struct{}{}}).Credentials(context.Background(), Settings{Addr: "http://127.0.0.1:1", Path: "a/b"}, goodToken)
	l2.Revoke(ctx) // nil lease: no panic
	var nilLease *Lease
	nilLease.Revoke(ctx)
}

func TestCredentials_Failures(t *testing.T) {
	s := newStandIn(t, false)
	tests := []struct {
		name  string
		set   Settings
		token Secret
		want  error
	}{
		{"bad token", Settings{Addr: s.URL, Path: "secret/cassandra"}, "wrong", ErrDenied},
		{"no token", Settings{Addr: s.URL, Path: "secret/cassandra"}, "  ", ErrNoToken},
		{"missing path", Settings{Addr: s.URL, Path: "secret/absent"}, goodToken, ErrNotFound},
		{"no password", Settings{Addr: s.URL, Path: "secret/nopass"}, goodToken, ErrResponse},
		{"not json", Settings{Addr: s.URL, Path: "secret/notjson"}, goodToken, ErrResponse},
		{"oversized", Settings{Addr: s.URL, Path: "secret/huge"}, goodToken, ErrResponse},
		{"oversized without a length", Settings{Addr: s.URL, Path: "secret/hugechunked"}, goodToken, ErrResponse},
		{"server error", Settings{Addr: s.URL, Path: "secret/error"}, goodToken, ErrResponse},
		{"redirect", Settings{Addr: s.URL, Path: "secret/moved"}, goodToken, ErrRedirect},
		{"unreachable", Settings{Addr: "http://127.0.0.1:1", Path: "secret/cassandra"}, goodToken, ErrUnreachable},
		{"no address", Settings{Path: "secret/cassandra"}, goodToken, ErrInvalidRequest},
		{"plain http off the machine", Settings{Addr: "http://vault.example.com:8200", Path: "a/b"}, goodToken, ErrInvalidRequest},
		{"plain http to a private address", Settings{Addr: "http://10.0.0.5:8200", Path: "a/b"}, goodToken, ErrInvalidRequest},
		{"ftp", Settings{Addr: "ftp://127.0.0.1", Path: "a/b"}, goodToken, ErrInvalidRequest},
		{"user info", Settings{Addr: "https://u:p@vault.example.com", Path: "a/b"}, goodToken, ErrInvalidRequest},
		{"query", Settings{Addr: "https://vault.example.com?x=1", Path: "a/b"}, goodToken, ErrInvalidRequest},
		{"no host", Settings{Addr: "https://", Path: "a/b"}, goodToken, ErrInvalidRequest},
		{"empty path", Settings{Addr: s.URL, Path: " / "}, goodToken, ErrInvalidRequest},
		{"dot dot", Settings{Addr: s.URL, Path: "secret/../sys/seal"}, goodToken, ErrInvalidRequest},
		{"empty part", Settings{Addr: s.URL, Path: "secret//cassandra"}, goodToken, ErrInvalidRequest},
		{"query in path", Settings{Addr: s.URL, Path: "secret/cassandra?list=true"}, goodToken, ErrInvalidRequest},
		{"fragment in path", Settings{Addr: s.URL, Path: "secret/cassandra#x"}, goodToken, ErrInvalidRequest},
		{"control in path", Settings{Addr: s.URL, Path: "secret/cass\nandra"}, goodToken, ErrInvalidRequest},
		{"header injection in namespace", Settings{Addr: s.URL, Path: "a/b", Namespace: "x\r\nX-Evil: 1"}, goodToken, ErrInvalidRequest},
		{"header injection in token", Settings{Addr: s.URL, Path: "a/b"}, "a\r\nX-Evil: 1", ErrInvalidRequest},
		{"not a CA", Settings{Addr: s.URL, Path: "a/b", CAPEM: "not pem"}, goodToken, ErrCA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, l, err := newMgr().Credentials(context.Background(), tt.set, tt.token)
			if !errors.Is(err, tt.want) || l != nil {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			for _, secret := range []string{goodToken, tt.set.Addr, "127.0.0.1", "secret/"} {
				if secret != "" && strings.Contains(err.Error(), secret) {
					t.Fatalf("error %q carries %q", err, secret)
				}
			}
		})
	}
}

func TestCredentials_RedirectIsNotFollowed(t *testing.T) {
	target := newStandIn(t, false)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer front.Close()
	_, _, err := newMgr().Credentials(context.Background(), Settings{Addr: front.URL, Path: "secret/cassandra"}, goodToken)
	if !errors.Is(err, ErrRedirect) {
		t.Fatalf("err = %v", err)
	}
	if target.hits.Load() != 0 {
		t.Fatal("the redirect was followed and the token was sent on")
	}
}

func TestCredentials_Slow(t *testing.T) {
	s := newStandIn(t, false)
	start := time.Now()
	_, _, err := newMgr(WithTimeout(150*time.Millisecond)).Credentials(context.Background(), Settings{Addr: s.URL, Path: "secret/slow"}, goodToken)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("the call was not bounded")
	}
}

func TestCredentials_CallerCancel(t *testing.T) {
	s := newStandIn(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, _, err := newMgr().Credentials(ctx, Settings{Addr: s.URL, Path: "secret/slow"}, goodToken)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestCredentials_TLS(t *testing.T) {
	s := newStandIn(t, true)
	set := Settings{Addr: s.URL, Path: "secret/cassandra"}

	if _, _, err := newMgr().Credentials(context.Background(), set, goodToken); !errors.Is(err, ErrTLS) {
		t.Fatalf("system roots: err = %v", err)
	}
	set.CAPEM = strangerCA(t)
	if _, _, err := newMgr().Credentials(context.Background(), set, goodToken); !errors.Is(err, ErrTLS) {
		t.Fatalf("wrong CA: err = %v", err)
	}
	set.CAPEM = caPEM(s.Server)
	c, _, err := newMgr().Credentials(context.Background(), set, goodToken)
	if err != nil || c.Username != "kvuser" {
		t.Fatalf("right CA: %v %v", c.Username, err)
	}
	if s.hits.Load() != 1 {
		t.Fatalf("hits %d: a refused certificate must not get the token", s.hits.Load())
	}
}

func TestCredentials_EnvFallbacks(t *testing.T) {
	s := newStandIn(t, true)
	file := t.TempDir() + "/ca.pem"
	if err := writeFile(file, caPEM(s.Server)); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"VAULT_ADDR": s.URL, "BAO_NAMESPACE": "from-env", "VAULT_CACERT": file}
	m := NewManager(WithEnv(func(k string) string { return env[k] }))
	if _, _, err := m.Credentials(context.Background(), Settings{Path: "secret/cassandra"}, goodToken); err != nil {
		t.Fatal(err)
	}
	if got := s.namespace(); got != "from-env" {
		t.Fatalf("namespace %q", got)
	}
	env["VAULT_CACERT"] = t.TempDir() + "/missing.pem"
	if _, _, err := m.Credentials(context.Background(), Settings{Path: "secret/cassandra"}, goodToken); !errors.Is(err, ErrCA) {
		t.Fatalf("err = %v", err)
	}
}

func TestSecretsDoNotPrint(t *testing.T) {
	s := newStandIn(t, false)
	c, l, err := newMgr().Credentials(context.Background(), Settings{Addr: s.URL, Path: "database/creds/readonly"}, goodToken)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{c, &c, c.Password, Secret(goodToken), l, l.c} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
			out := fmt.Sprintf(verb, v)
			for _, leak := range []string{goodToken, "A1b-2", "v-token-ro-1", "abc123", s.URL} {
				if strings.Contains(out, leak) {
					t.Fatalf("%s of %T prints %q", verb, v, leak)
				}
			}
		}
		b, err := json.Marshal(v)
		if err != nil {
			continue
		}
		for _, leak := range []string{goodToken, "A1b-2", "v-token-ro-1"} {
			if strings.Contains(string(b), leak) {
				t.Fatalf("json of %T carries %q", v, leak)
			}
		}
	}
}

func TestValidAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"https://vault.example.com:8200":       true,
		"https://vault.example.com/prefix":     true,
		"HTTPS://Vault.example.com":            true,
		"http://127.0.0.1:8200":                true,
		"http://localhost:8200":                true,
		"http://[::1]:8200":                    true,
		"http://vault.example.com":             false,
		"http://127.0.0.1.example.com":         false,
		"vault.example.com:8200":               false,
		"file:///etc/passwd":                   false,
		"":                                     false,
		"https://vault.example.com#frag":       false,
		"https://vault.example.com/\x00":       false,
		"https://vault.example.com/a b":        false,
		"https://vault.example.com/\"x":        false,
		"https://" + strings.Repeat("a", 2000): false,
	} {
		if got := ValidAddr(addr); got != want {
			t.Errorf("ValidAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestParseSecret(t *testing.T) {
	if _, _, err := parseSecret([]byte(`{"data":{"username":"u","password":"p","data":{"username":"x","password":"y"}}}`)); err != nil {
		t.Fatal(err)
	}
	c, lease, err := parseSecret([]byte(`{"lease_id":"l1","data":{"data":{"username":"x","password":"y"}}}`))
	if err != nil || c.Username != "x" || lease != "" {
		t.Fatalf("kv2: %v %q %v", c.Username, lease, err)
	}
	for _, bad := range []string{`{}`, `{"data":null}`, `{"data":{"username":1,"password":2}}`, `{"data":{"data":"x"}}`, `[]`,
		`{"data":{"username":"u\u0000","password":"p"}}`} {
		if _, _, err := parseSecret([]byte(bad)); !errors.Is(err, ErrResponse) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }

// strangerCA is a CA certificate that signed nothing the stand-in serves.
func strangerCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "stranger"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestCredentials_SharedBundleFromTheEnvironment(t *testing.T) {
	s := newStandIn(t, true)
	file := t.TempDir() + "/bundle.pem"
	if err := writeFile(file, caPEM(s.Server)); err != nil {
		t.Fatal(err)
	}
	set := Settings{Addr: s.URL, Path: "secret/cassandra"}
	env := map[string]string{"SSL_CERT_FILE": file}
	m := NewManager(WithEnv(func(k string) string { return env[k] }))
	c, _, err := m.Credentials(context.Background(), set, goodToken)
	if err != nil || c.Username != "kvuser" {
		t.Fatalf("with the bundle: %v %v", c.Username, err)
	}
	env["SSL_CERT_FILE"] = t.TempDir() + "/missing.pem"
	if _, _, err := m.Credentials(context.Background(), set, goodToken); !errors.Is(err, ErrCA) || strings.Contains(err.Error(), "missing") {
		t.Fatalf("unusable bundle: %v", err)
	}
	if s.hits.Load() != 1 {
		t.Fatalf("hits %d: a refused bundle must not get the token", s.hits.Load())
	}
}

func TestCredentials_ProxyVariablesAreHonoured(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied.Add(1)
		http.Error(w, "no", http.StatusBadGateway)
	}))
	defer proxy.Close()
	env := map[string]string{"HTTPS_PROXY": proxy.URL}
	m := NewManager(WithEnv(func(k string) string { return env[k] }))
	_, _, err := m.Credentials(context.Background(), Settings{Addr: "https://vault.example.test:8200", Path: "secret/cassandra"}, goodToken)
	if err == nil || proxied.Load() != 1 {
		t.Fatalf("proxy hits %d, err %v", proxied.Load(), err)
	}
	if strings.Contains(err.Error(), "example.test") || strings.Contains(err.Error(), proxy.URL) {
		t.Fatalf("error names a host: %q", err)
	}
}
