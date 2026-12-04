package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContentSecurityPolicy_Directives(t *testing.T) {
	directives := map[string]string{}
	for _, d := range strings.Split(contentSecurityPolicy, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(d), " ")
		directives[name] = value
	}
	// No remote origin in any source list: every source is a keyword, a data
	// or blob scheme, wails:, or one of the wails.localhost origins.
	for name, v := range directives {
		for _, src := range strings.Fields(v) {
			switch src {
			case "'self'", "'none'", "'unsafe-eval'", "'unsafe-inline'", "data:", "blob:", "wails:", "http://wails.localhost", "https://wails.localhost":
			default:
				t.Errorf("%s allows %q", name, src)
			}
		}
	}
	for _, need := range []string{"default-src", "script-src", "connect-src", "object-src", "form-action", "frame-ancestors", "base-uri"} {
		if _, ok := directives[need]; !ok {
			t.Errorf("no %s directive", need)
		}
	}
	if !strings.Contains(directives["script-src"], "'self'") || !strings.Contains(directives["script-src"], "wails:") {
		t.Errorf("script-src = %q: the app's own origins are missing", directives["script-src"])
	}
	// 'unsafe-inline' is recorded in security.go with its reason (jQuery's
	// script loading and onclick attributes); the sources stay local.
	if !strings.Contains(directives["script-src"], "'unsafe-inline'") {
		t.Error("script-src lost 'unsafe-inline': the renderer's loadScript needs it until #1108; update security.go with the policy")
	}
	if directives["object-src"] != "'none'" {
		t.Errorf("object-src = %q", directives["object-src"])
	}
	// The one loosening of script-src is recorded with its reason in security.go.
	if !strings.Contains(directives["script-src"], "'unsafe-eval'") {
		t.Error("script-src lost 'unsafe-eval': node-compat.js needs it until #1108; update security.go with the policy")
	}
}

func TestWithSecurityHeaders_SetsThemBeforeTheHandlerRuns(t *testing.T) {
	h := withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Error("not set when the handler runs")
		}
		http.Error(w, "no", http.StatusTeapot)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTeapot || rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("code %d headers %v", rec.Code, rec.Header())
	}
}

func TestIsAppURL(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"wails://localhost/renderer/views/index.html", true},
		{"wails://localhost", true},
		{"WAILS://LOCALHOST/x", true},
		{"wails://wails/", true},
		{"http://wails.localhost/renderer/views/index.html", true},
		{"https://wails.localhost/", true},
		{"https://example.com/", false},
		{"http://localhost:3000/", false},
		{"http://wails.localhost.evil.test/", false},
		{"wails://localhost.evil.test/", false},
		{"http://wails.localhost@evil.test/", false},
		{"http://evil.test/wails://localhost/", false},
		{"http://wails.localhost:8080/", false},
		{"file:///etc/passwd", false},
		{"javascript:alert(1)", false},
		{"data:text/html,x", false},
		{"about:blank", false},
		{"", false},
		{"://bad", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			if got := isAppURL(tt.url); got != tt.want {
				t.Fatalf("isAppURL(%q) = %v", tt.url, got)
			}
		})
	}
}

func TestAppOrigin(t *testing.T) {
	for goos, want := range map[string]string{"linux": "wails://localhost", "darwin": "wails://localhost", "windows": "http://wails.localhost"} {
		if got := appOrigin(goos); got != want {
			t.Errorf("appOrigin(%s) = %q", goos, got)
		}
		if !isAppURL(appOrigin(goos) + mainPage) {
			t.Errorf("the origin for %s is not an app URL", goos)
		}
	}
}

func TestBounceJS(t *testing.T) {
	js := bounceJS("linux", mainPage)
	for _, want := range []string{"var o='wails://localhost'", "location.replace(o+'" + mainPage + "')", "'http://wails.localhost'", "location.protocol+'//'+location.host"} {
		if !strings.Contains(js, want) {
			t.Errorf("script lacks %q: %s", want, js)
		}
	}
	// A quote or backslash in a page name cannot end the string.
	if got := jsString(`a'b\c`); got != `'a\'b\\c'` {
		t.Errorf("jsString = %s", got)
	}
}

func TestSanitizeLog(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain text", "plain text"},
		{"two\nlines", "two lines"},
		{"carriage\rreturn", "carriage return"},
		{"esc\x1b[31mred", "esc [31mred"},
		{"nul\x00byte", "nul byte"},
		{"sep  x", "sep  x"},
		{"tab\there", "tab here"},
		{"ünïcode ✓", "ünïcode ✓"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := sanitizeLog(tt.in); got != tt.want {
			t.Errorf("sanitizeLog(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if got := sanitizeLog(strings.Repeat("a", 5000)); len(got) > 504 || !strings.HasSuffix(got, "...") {
		t.Errorf("long text not capped: %d bytes", len(got))
	}
}

func TestDevToolsProblem(t *testing.T) {
	tests := []struct {
		dev, debug, problem bool
	}{
		{true, true, false},
		{true, false, false},
		{false, false, false},
		{false, true, true},
	}
	for _, tt := range tests {
		if got := devToolsProblem(tt.dev, tt.debug) != nil; got != tt.problem {
			t.Errorf("devToolsProblem(dev=%v, debug=%v) problem = %v", tt.dev, tt.debug, got)
		}
	}
}

func TestWindowOptions_DevToolsFollowTheBuild(t *testing.T) {
	for name, o := range map[string]bool{"main": mainWindowOptions().DevToolsEnabled, "intro": introWindowOptions().DevToolsEnabled} {
		if o != devToolsEnabled {
			t.Errorf("%s window DevToolsEnabled = %v, want %v", name, o, devToolsEnabled)
		}
	}
	if mainWindowOptions().Name == introWindowOptions().Name {
		t.Error("the windows share a name")
	}
}
