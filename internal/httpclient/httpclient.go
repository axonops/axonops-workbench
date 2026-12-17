// Package httpclient builds the outbound HTTPS clients of the application.
// Every client is made here, so every one honours the same settings:
//
//   - HTTPS_PROXY, HTTP_PROXY and NO_PROXY (and their lower-case forms), read
//     when the client is made;
//   - a custom CA bundle from SSL_CERT_FILE and SSL_CERT_DIR, added to the
//     system roots, on every platform (Go reads them by itself on Unix only);
//   - TLS 1.2 or later, and certificate verification always on.
//
// The Electron build had no application setting for a CA bundle or a proxy: it
// used Chromium's own, which reads the operating system. The environment is
// the only source here, and the system roots stay trusted.
//
// Errors are fixed sentinels. They never carry a host, a path or the text of a
// lower-level error.
package httpclient

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// ErrCABundle is returned when SSL_CERT_FILE or SSL_CERT_DIR is set and no
// certificate can be read from it.
var ErrCABundle = errors.New("httpclient: CA bundle unusable")

const (
	maxBundleBytes = 4 << 20
	maxDirFiles    = 512
)

// Options adjusts a client. The zero value reads the process environment and
// trusts the system roots plus any bundle the environment names.
type Options struct {
	// Getenv replaces os.Getenv, for tests.
	Getenv func(string) string
	// RootPEM, when not empty, replaces every other root: only these
	// certificates are trusted. It is how a per-connection CA is applied.
	RootPEM []byte
	// Timeout is the client's overall timeout; zero is none.
	Timeout time.Duration
	// CheckRedirect is the client's redirect policy; nil follows the default.
	CheckRedirect func(req *http.Request, via []*http.Request) error
	// KeepAlives keeps idle connections; the default closes each one.
	KeepAlives bool
}

// NewTransport returns a transport made as the package comment describes.
func NewTransport(o Options) (*http.Transport, error) {
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	switch {
	case len(o.RootPEM) > 0:
		pool := x509.NewCertPool()
		if len(o.RootPEM) > maxBundleBytes || !pool.AppendCertsFromPEM(o.RootPEM) {
			return nil, ErrCABundle
		}
		cfg.RootCAs = pool
	default:
		pool, err := bundlePool(getenv("SSL_CERT_FILE"), getenv("SSL_CERT_DIR"))
		if err != nil {
			return nil, err
		}
		cfg.RootCAs = pool // nil leaves the platform's own verification
	}
	proxy := (&httpproxy.Config{
		HTTPProxy:  firstSet(getenv("HTTP_PROXY"), getenv("http_proxy")),
		HTTPSProxy: firstSet(getenv("HTTPS_PROXY"), getenv("https_proxy")),
		NoProxy:    firstSet(getenv("NO_PROXY"), getenv("no_proxy")),
	}).ProxyFunc()
	return &http.Transport{
		Proxy: func(r *http.Request) (*url.URL, error) {
			return proxy(r.URL)
		},
		TLSClientConfig:     cfg,
		DisableKeepAlives:   !o.KeepAlives,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
	}, nil
}

// NewClient returns a client over NewTransport.
func NewClient(o Options) (*http.Client, error) {
	t, err := NewTransport(o)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: t, Timeout: o.Timeout, CheckRedirect: o.CheckRedirect}, nil
}

// NewClientOrFailing is NewClient for a client made once at start-up: when the
// client cannot be made it returns the error and a client whose every request
// fails with that error before reaching the network, so a bad CA bundle fails
// the requests that need the client instead of stopping the application.
func NewClientOrFailing(o Options) (*http.Client, error) {
	c, err := NewClient(o)
	if err != nil {
		return &http.Client{Transport: failingTransport{err: err}}, err
	}
	return c, nil
}

type failingTransport struct{ err error }

func (t failingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	return nil, t.err
}

func firstSet(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// bundlePool returns the system roots plus the certificates of file and of the
// files in the colon (semicolon on Windows) separated dirs. It returns nil
// when neither is set, so the platform verifier stays in charge.
func bundlePool(file, dirs string) (*x509.CertPool, error) {
	file, dirs = strings.TrimSpace(file), strings.TrimSpace(dirs)
	if file == "" && dirs == "" {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	added := false
	if file != "" {
		pem, err := readBundle(file)
		if err != nil || !pool.AppendCertsFromPEM(pem) {
			return nil, ErrCABundle
		}
		added = true
	}
	for _, dir := range filepath.SplitList(dirs) {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for i, e := range entries {
			if i >= maxDirFiles {
				break
			}
			if e.IsDir() {
				continue
			}
			if pem, err := readBundle(filepath.Join(dir, e.Name())); err == nil && pool.AppendCertsFromPEM(pem) {
				added = true
			}
		}
	}
	if !added {
		return nil, ErrCABundle
	}
	return pool, nil
}

func readBundle(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the machine owner's own setting, as every TLS client reads it
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxBundleBytes+1))
	if err != nil || len(b) > maxBundleBytes {
		return nil, ErrCABundle
	}
	return b, nil
}
