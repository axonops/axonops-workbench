package httpclient

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/internal/httpclient/httpclienttest"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func get(c *http.Client, url string) error {
	res, err := c.Get(url)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

func TestCustomBundleFromSSLCertFile(t *testing.T) {
	ca := httpclienttest.MustCA(t)
	srv := ca.Server()
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "bundle.pem")
	if err := os.WriteFile(file, ca.PEM, 0o600); err != nil {
		t.Fatal(err)
	}

	plain, err := NewClient(Options{Getenv: env(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if err := get(plain, srv.URL); err == nil {
		t.Fatal("a certificate from an unknown CA was accepted")
	}

	c, err := NewClient(Options{Getenv: env(map[string]string{"SSL_CERT_FILE": file})})
	if err != nil {
		t.Fatal(err)
	}
	if err := get(c, srv.URL); err != nil {
		t.Fatalf("with the bundle: %v", err)
	}
}

func TestCustomBundleFromSSLCertDir(t *testing.T) {
	ca := httpclienttest.MustCA(t)
	srv := ca.Server()
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "junk.txt"), []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), ca.PEM, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(Options{Getenv: env(map[string]string{"SSL_CERT_DIR": dir})})
	if err != nil {
		t.Fatal(err)
	}
	if err := get(c, srv.URL); err != nil {
		t.Fatalf("with the directory: %v", err)
	}
}

func TestRootPEMReplacesOtherRoots(t *testing.T) {
	ca, other := httpclienttest.MustCA(t), httpclienttest.MustCA(t)
	srv := ca.Server()
	t.Cleanup(srv.Close)
	c, err := NewClient(Options{Getenv: env(nil), RootPEM: ca.PEM})
	if err != nil {
		t.Fatal(err)
	}
	if err := get(c, srv.URL); err != nil {
		t.Fatalf("own root: %v", err)
	}
	c, _ = NewClient(Options{Getenv: env(nil), RootPEM: other.PEM})
	if err := get(c, srv.URL); err == nil {
		t.Fatal("a server signed by another CA was accepted")
	}
}

func TestUnusableBundlesAreRefusedWithoutDetail(t *testing.T) {
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.pem")
	_ = os.WriteFile(junk, []byte("-----BEGIN CERTIFICATE-----\nnope\n-----END CERTIFICATE-----\n"), 0o600)
	big := filepath.Join(dir, "big.pem")
	_ = os.WriteFile(big, []byte(strings.Repeat("A", maxBundleBytes+10)), 0o600)
	empty := t.TempDir()
	cases := map[string]Options{
		"file missing":      {Getenv: env(map[string]string{"SSL_CERT_FILE": filepath.Join(dir, "absent.pem")})},
		"file not PEM":      {Getenv: env(map[string]string{"SSL_CERT_FILE": junk})},
		"file too big":      {Getenv: env(map[string]string{"SSL_CERT_FILE": big})},
		"dir without certs": {Getenv: env(map[string]string{"SSL_CERT_DIR": empty})},
		"dir missing":       {Getenv: env(map[string]string{"SSL_CERT_DIR": filepath.Join(dir, "absent")})},
		"root PEM not PEM":  {Getenv: env(nil), RootPEM: []byte("junk")},
	}
	for name, o := range cases {
		_, err := NewTransport(o)
		if !errors.Is(err, ErrCABundle) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "absent") {
			t.Errorf("%s: error leaks a path: %q", name, err)
		}
	}
}

func TestProxyVariables(t *testing.T) {
	var hits atomic.Int32
	var seen atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		seen.Store(r.URL.String())
		_, _ = w.Write([]byte("via proxy"))
	}))
	defer proxy.Close()

	cases := []struct {
		name string
		env  map[string]string
		want int32
	}{
		{"HTTP_PROXY", map[string]string{"HTTP_PROXY": proxy.URL}, 1},
		{"lower case", map[string]string{"http_proxy": proxy.URL}, 1},
		{"NO_PROXY names the host", map[string]string{"HTTP_PROXY": proxy.URL, "NO_PROXY": "svc.example.test"}, 0},
		{"NO_PROXY suffix", map[string]string{"HTTP_PROXY": proxy.URL, "no_proxy": ".example.test"}, 0},
		{"NO_PROXY other host", map[string]string{"HTTP_PROXY": proxy.URL, "NO_PROXY": "other.test"}, 1},
		{"no proxy set", nil, 0},
	}
	for _, c := range cases {
		hits.Store(0)
		cl, err := NewClient(Options{Getenv: env(c.env), Timeout: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_ = get(cl, "http://svc.example.test/path") // unresolvable unless the proxy answers
		if hits.Load() != c.want {
			t.Errorf("%s: proxy hit %d times, want %d", c.name, hits.Load(), c.want)
		}
	}
	if got, _ := seen.Load().(string); got != "http://svc.example.test/path" {
		t.Errorf("proxy saw %q", got)
	}
}

func TestHTTPSGoesThroughConnect(t *testing.T) {
	var method, host atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method.Store(r.Method)
		host.Store(r.Host)
		http.Error(w, "no", http.StatusBadGateway)
	}))
	defer proxy.Close()
	c, err := NewClient(Options{Getenv: env(map[string]string{"HTTPS_PROXY": proxy.URL}), Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := get(c, "https://svc.example.test/"); err == nil {
		t.Fatal("expected the proxy's refusal to fail the request")
	}
	if method.Load() != "CONNECT" || host.Load() != "svc.example.test:443" {
		t.Fatalf("proxy saw %v %v", method.Load(), host.Load())
	}
}

func TestTransportIsSafeByDefault(t *testing.T) {
	tr, err := NewTransport(Options{Getenv: env(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatalf("unsafe TLS settings: %+v", tr.TLSClientConfig)
	}
	if !tr.DisableKeepAlives {
		t.Fatal("keep-alives are on by default")
	}
}

// A client that cannot be made must not stop the application: the one
// NewClientOrFailing returns fails every request with the error instead.
func TestUnusableBundleFailsRequestsNotStartup(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	missing := filepath.Join(t.TempDir(), "missing.pem")

	c, err := NewClientOrFailing(Options{Getenv: env(map[string]string{"SSL_CERT_FILE": missing})})
	if !errors.Is(err, ErrCABundle) {
		t.Fatalf("err = %v, want ErrCABundle", err)
	}
	if c == nil {
		t.Fatal("no client")
	}
	if err := get(c, srv.URL); !errors.Is(err, ErrCABundle) {
		t.Fatalf("request err = %v, want ErrCABundle", err)
	}
	if hits.Load() != 0 {
		t.Fatal("the request reached the server")
	}

	ok, err := NewClientOrFailing(Options{Getenv: env(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if err := get(ok, srv.URL); err != nil || hits.Load() != 1 {
		t.Fatalf("usable client: err = %v, hits = %d", err, hits.Load())
	}
}
