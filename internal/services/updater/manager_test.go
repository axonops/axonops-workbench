package updater

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, h http.HandlerFunc) (*Manager, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return New(WithEndpoint(srv.URL), WithLimits(Limits{MinInterval: time.Nanosecond})), &hits
}

func serveRelease(tag string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `","html_url":"https://evil.test/x","body":"notes","assets":[]}`))
	}
}

func TestCheck_NewerRelease(t *testing.T) {
	m, _ := serve(t, serveRelease("v1.2.0"))
	got, err := m.Check(context.Background(), "1.1.9")
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Available: true, Version: "1.2.0", URL: "https://github.com/axonops/axonops-workbench/releases/tag/v1.2.0", Notes: "notes", Assets: []Asset{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestCheck_NotNewer(t *testing.T) {
	for _, tc := range []struct{ tag, cur string }{
		{"v1.2.0", "1.2.0"},
		{"1.2.0", "1.2.1"},
		{"v1.2.0-rc.1", "1.2.0"},
		{"v1.2.0+b2", "1.2.0+b1"},
	} {
		m, _ := serve(t, serveRelease(tc.tag))
		got, err := m.Check(context.Background(), tc.cur)
		if err != nil || !reflect.DeepEqual(got, Result{}) {
			t.Errorf("tag %s current %s: got %+v, %v", tc.tag, tc.cur, got, err)
		}
	}
}

func TestCheck_PrereleaseCurrentSeesFinal(t *testing.T) {
	m, _ := serve(t, serveRelease("v1.2.0"))
	got, err := m.Check(context.Background(), "1.2.0-beta.2")
	if err != nil || !got.Available {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestCheck_UsesFixedPathAndHeaders(t *testing.T) {
	var gotUA, gotAccept, gotMethod, gotCookie string
	m, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotUA, gotAccept, gotMethod, gotCookie = r.Header.Get("User-Agent"), r.Header.Get("Accept"), r.Method, r.Header.Get("Cookie")
		serveRelease("v9.0.0")(w, r)
	})
	if _, err := m.Check(context.Background(), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotUA != userAgent || !strings.Contains(gotAccept, "json") || gotCookie != "" {
		t.Fatalf("request: %s %q %q %q", gotMethod, gotUA, gotAccept, gotCookie)
	}
}

func TestCheck_InvalidCurrentVersion(t *testing.T) {
	m, hits := serve(t, serveRelease("v1.2.0"))
	for _, v := range []string{"", "1.2", "1.2.3.4", "latest", "01.2.3", "1.2.3 ", "v", "1.2.3-", "1.2.3-01", "../../etc", "1.2.3\n", "99999999999999999999.0.0", strings.Repeat("1", 100) + ".0.0"} {
		if _, err := m.Check(context.Background(), v); !errors.Is(err, ErrInvalidVersion) {
			t.Errorf("%q: err = %v", v, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("an invalid version reached the network")
	}
}

func TestCheck_BadAnswers(t *testing.T) {
	for name, body := range map[string]string{
		"not json":    `<html>`,
		"no tag":      `{}`,
		"bad tag":     `{"tag_name":"latest"}`,
		"tag as path": `{"tag_name":"v1.2.3/../../x"}`,
		"tag number":  `{"tag_name":12}`,
	} {
		m, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrBadResponse) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestCheck_StatusMapping(t *testing.T) {
	for code, want := range map[int]error{
		http.StatusNotFound:            ErrUnavailable,
		http.StatusInternalServerError: ErrUnavailable,
		http.StatusForbidden:           ErrRateLimited,
		http.StatusTooManyRequests:     ErrRateLimited,
	} {
		m, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "secret-detail", code) })
		if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, want) {
			t.Errorf("status %d: err = %v, want %v", code, err, want)
		}
	}
}

func TestCheck_SizeCap(t *testing.T) {
	big := `{"tag_name":"v2.0.0","body":"` + strings.Repeat("x", 4096) + `"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Chunked: no Content-Length to reject early.
		f := w.(http.Flusher)
		_, _ = w.Write([]byte(big[:100]))
		f.Flush()
		_, _ = w.Write([]byte(big[100:]))
	}))
	defer srv.Close()
	m := New(WithEndpoint(srv.URL), WithLimits(Limits{MaxBytes: 1024}))
	if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(big)) }))
	defer srv2.Close()
	m = New(WithEndpoint(srv2.URL), WithLimits(Limits{MaxBytes: 1024}))
	if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("content-length: err = %v", err)
	}
}

func TestCheck_Timeout(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)
	m := New(WithEndpoint(srv.URL), WithLimits(Limits{Timeout: 50 * time.Millisecond}))
	_, err := m.Check(context.Background(), "1.0.0")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestCheck_CancelledBeforeStart(t *testing.T) {
	m, hits := serve(t, serveRelease("v2.0.0"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Check(ctx, "1.0.0"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("contacted the service")
	}
}

func TestCheck_Redirects(t *testing.T) {
	other := httptest.NewServer(serveRelease("v9.9.9"))
	defer other.Close()
	var otherHits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		serveRelease("v9.9.9")(w, r)
	}))
	defer elsewhere.Close()

	// Off host: refused, and the other host is never contacted.
	m, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.URL, http.StatusFound) })
	if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrRedirect) {
		t.Fatalf("off-host: err = %v", err)
	}
	if otherHits.Load() != 0 {
		t.Fatal("followed a redirect to another host")
	}

	// Same host: followed.
	var m2 *Manager
	m2, _ = serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/moved", http.StatusMovedPermanently)
			return
		}
		serveRelease("v9.9.9")(w, r)
	})
	if got, err := m2.Check(context.Background(), "1.0.0"); err != nil || !got.Available {
		t.Fatalf("same host: %+v, %v", got, err)
	}

	// A loop is cut off.
	m3, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/again", http.StatusFound) })
	if _, err := m3.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrRedirect) {
		t.Fatalf("loop: err = %v", err)
	}
}

func TestCheck_RateLimit(t *testing.T) {
	now := time.Unix(1000, 0)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		serveRelease("v2.0.0")(w, r)
	}))
	defer srv.Close()
	m := New(WithEndpoint(srv.URL), WithClock(func() time.Time { return now }), WithLimits(Limits{MinInterval: time.Minute}))

	first, err := m.Check(context.Background(), "1.0.0")
	if err != nil || !first.Available {
		t.Fatalf("first: %+v, %v", first, err)
	}
	// Same version inside the interval: answered from the last result.
	again, err := m.Check(context.Background(), "1.0.0")
	if err != nil || !reflect.DeepEqual(again, first) || hits.Load() != 1 {
		t.Fatalf("again: %+v, %v, hits %d", again, err, hits.Load())
	}
	// Another version inside the interval: refused.
	if _, err := m.Check(context.Background(), "1.0.1"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("other version: err = %v", err)
	}
	if hits.Load() != 1 {
		t.Fatal("rate limit let a request through")
	}
	now = now.Add(2 * time.Minute)
	if _, err := m.Check(context.Background(), "1.0.1"); err != nil || hits.Load() != 2 {
		t.Fatalf("after the interval: %v, hits %d", err, hits.Load())
	}
}

func TestCheck_FailureIsNotRetriedInsideTheInterval(t *testing.T) {
	now := time.Unix(1000, 0)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	m := New(WithEndpoint(srv.URL), WithClock(func() time.Time { return now }), WithLimits(Limits{MinInterval: time.Minute}))
	if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrRateLimited) || hits.Load() != 1 {
		t.Fatalf("err = %v, hits %d", err, hits.Load())
	}
}

func TestCheck_ConcurrentCallsMakeOneRequest(t *testing.T) {
	gate := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-gate
		serveRelease("v2.0.0")(w, r)
	}))
	defer srv.Close()
	m := New(WithEndpoint(srv.URL))
	done := make(chan error, 1)
	go func() { _, err := m.Check(context.Background(), "1.0.0"); done <- err }()
	for hits.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Check(context.Background(), "1.0.0"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second call: %v", err)
	}
	close(gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestErrors_CarryNoHostOrContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "token=hunter2", 500) }))
	host := strings.TrimPrefix(srv.URL, "http://")
	m := New(WithEndpoint(srv.URL), WithLimits(Limits{MinInterval: time.Nanosecond}))
	svc := NewService(m)
	_, err := svc.Check(context.Background(), "1.0.0")
	if err == nil || strings.Contains(err.Error(), host) || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("err = %v", err)
	}
	srv.Close() // connection refused: the dial error names the address
	time.Sleep(2 * time.Millisecond)
	_, err = svc.Check(context.Background(), "1.0.0")
	if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "dial") {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultEndpointIsFixedHTTPS(t *testing.T) {
	m := New()
	if m.endpoint != "https://api.github.com/repos/axonops/axonops-workbench/releases/latest" {
		t.Fatalf("endpoint = %q", m.endpoint)
	}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeFor[*Service]()
	var names []string
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name)
	}
	if !reflect.DeepEqual(names, []string{"Check"}) {
		t.Fatalf("methods = %v", names)
	}
	st := typ.Elem()
	for i := 0; i < st.NumField(); i++ {
		if st.Field(i).Anonymous {
			t.Fatalf("field %s would widen the bound surface", st.Field(i).Name)
		}
	}
}

func TestSemverOrder(t *testing.T) {
	order := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "2.0.0"}
	for i := range order {
		for j := range order {
			a, _ := parseVersion(order[i])
			b, _ := parseVersion(order[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compare(a, b); got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
}

func TestCheck_CustomBundleAndProxyFromTheEnvironment(t *testing.T) {
	srv := httptest.NewTLSServer(serveRelease("v1.2.0"))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "bundle.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(file, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	m := New(WithEndpoint(srv.URL))
	if _, err := m.Check(context.Background(), "1.1.9"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an unknown CA: %v", err)
	}

	t.Setenv("SSL_CERT_FILE", file)
	m = New(WithEndpoint(srv.URL))
	got, err := m.Check(context.Background(), "1.1.9")
	if err != nil || !got.Available {
		t.Fatalf("with the bundle: %+v %v", got, err)
	}

	t.Setenv("SSL_CERT_FILE", filepath.Join(t.TempDir(), "absent.pem"))
	m = New(WithEndpoint(srv.URL))
	if _, err := m.Check(context.Background(), "1.1.9"); !errors.Is(err, ErrCABundle) || strings.Contains(err.Error(), "absent") {
		t.Fatalf("an unusable bundle: %v", err)
	}

	t.Setenv("SSL_CERT_FILE", "")
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "no", http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTP_PROXY", proxy.URL)
	m = New(WithEndpoint("http://updates.example.test/latest"))
	if _, err := m.Check(context.Background(), "1.1.9"); !errors.Is(err, ErrUnavailable) || hits.Load() != 1 {
		t.Fatalf("proxy hits %d, err %v", hits.Load(), err)
	}
}
