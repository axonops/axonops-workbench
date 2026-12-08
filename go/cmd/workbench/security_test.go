package main

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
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
			case "'self'", "'none'", "'unsafe-inline'", "data:", "blob:", "wails:", "http://wails.localhost", "https://wails.localhost":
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
	// script-src runs no inline text and no eval: the page's scripts are
	// files of its own origin, or inline elements that carry the page's nonce
	// (see withNonce). Styles keep 'unsafe-inline' (documented in security.go).
	for _, banned := range []string{"'unsafe-inline'", "'unsafe-eval'", "'unsafe-hashes'", "'strict-dynamic'"} {
		if strings.Contains(directives["script-src"], banned) {
			t.Errorf("script-src has %s: %q", banned, directives["script-src"])
		}
	}
	if !strings.Contains(directives["style-src"], "'unsafe-inline'") {
		t.Error("style-src lost 'unsafe-inline': the renderer's style attributes and Monaco's style elements need it")
	}
	if directives["object-src"] != "'none'" {
		t.Errorf("object-src = %q", directives["object-src"])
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

// The policy before frame-src existed. The frame-src of a page is added to it
// and nothing else may change; a change to the base policy has to be made on
// purpose, here as well.
const policyWithoutFrameSrc = "default-src 'self'; " +
	"script-src 'self' wails: http://wails.localhost https://wails.localhost; " +
	"style-src 'self' 'unsafe-inline' wails: http://wails.localhost https://wails.localhost; " +
	"img-src 'self' data: blob: wails: http://wails.localhost https://wails.localhost; " +
	"font-src 'self' data: wails: http://wails.localhost https://wails.localhost; " +
	"media-src 'self' blob: data:; " +
	"worker-src 'self' blob:; " +
	"connect-src 'self' wails: http://wails.localhost https://wails.localhost; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

func TestPolicyForPage_OnlyAddsFrameSrc(t *testing.T) {
	if contentSecurityPolicy != policyWithoutFrameSrc {
		t.Fatalf("the base policy changed:\n%s", contentSecurityPolicy)
	}
	if got := policyForPage(nil); got != policyWithoutFrameSrc {
		t.Fatalf("no origins must leave the policy as it was: %s", got)
	}
	got := policyForPage([]string{"https://dash.axonops.cloud", "http://localhost:3000"})
	base, frame, found := strings.Cut(got, "; frame-src ")
	if !found || base != policyWithoutFrameSrc {
		t.Fatalf("the rest of the policy differs:\n%s", got)
	}
	if frame != "'self' https://dash.axonops.cloud http://localhost:3000" {
		t.Fatalf("frame-src = %q", frame)
	}
}

func TestPolicyForPage_DropsAnythingThatIsNotOneOrigin(t *testing.T) {
	bad := []string{
		"*", "https://*", "https://*.axonops.cloud", "http://localhost:*", "https:", "http://", "https://host/path",
		"https://host; script-src *", "https://host script-src", "https://user@host", "ftp://host", "wails://localhost",
		"https://HOST", "https://ho st", "https://host:", "https://host:123456", "'none'", "'self'", "data:", "",
	}
	if got := policyForPage(bad); got != policyWithoutFrameSrc {
		t.Fatalf("an invalid origin got into the policy: %s", got)
	}
	got := policyForPage(append(bad, "https://ok.example.org:8443"))
	if !strings.HasSuffix(got, "; frame-src 'self' https://ok.example.org:8443") {
		t.Fatalf("got %s", got)
	}
}

func TestWithFrameSources_OnlyPagesGetFrameSrc(t *testing.T) {
	var frames frameSources
	h := withFrameSources(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}), &frames)
	policy := func(path string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return withoutNonce(rec.Header().Get("Content-Security-Policy"))
	}
	if got := policy("/renderer/views/index.html"); got != policyWithoutFrameSrc {
		t.Errorf("before the sources are set: %s", got)
	}
	frames.set(func(context.Context) []string { return []string{"http://localhost:4000"} })
	if got := policy("/renderer/views/index.html"); !strings.HasSuffix(got, "; frame-src 'self' http://localhost:4000") {
		t.Errorf("page: %s", got)
	}
	if got := policy("/renderer/views/INDEX.HTML"); !strings.HasSuffix(got, "; frame-src 'self' http://localhost:4000") {
		t.Errorf("upper case page: %s", got)
	}
	for _, p := range []string{"/renderer/js/init.js", "/bundles/main.js", "/package.json", "/shim/ipc-shim.js", "/"} {
		if got := policy(p); got != policyWithoutFrameSrc {
			t.Errorf("%s: %s", p, got)
		}
	}
	// A source read per page: a change shows at the next page.
	frames.set(func(context.Context) []string { return nil })
	if got := policy("/renderer/views/index.html"); got != policyWithoutFrameSrc {
		t.Errorf("after the sources are gone: %s", got)
	}
	var none *frameSources
	if got := none.origins(context.Background()); got != nil {
		t.Errorf("nil sources: %v", got)
	}
}

func TestGuardRuntime_OnlyTheAppsOwnCallsGetThrough(t *testing.T) {
	reached := 0
	h := guardRuntime(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reached++ }))
	do := func(method, target string, hdr map[string]string) int {
		req := httptest.NewRequest(method, target, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	own := map[string]string{"X-Wails-Client-Id": "abc", "Content-Type": "application/json", "Origin": "wails://localhost"}
	if c := do(http.MethodPost, "/wails/runtime", own); c != 200 || reached != 1 {
		t.Fatalf("the app's own call: %d reached=%d", c, reached)
	}
	reached = 0
	// The runtime is also called without an Origin header by some engines.
	if c := do(http.MethodPost, "/wails/runtime", map[string]string{"X-Wails-Client-Id": "abc"}); c != 200 {
		t.Fatalf("no Origin header: %d", c)
	}
	refused := []struct {
		name   string
		method string
		path   string
		hdr    map[string]string
	}{
		{"a form post", http.MethodPost, "/wails/runtime", map[string]string{"Content-Type": "text/plain", "Origin": "http://127.0.0.1:3000"}},
		{"a no-cors fetch", http.MethodPost, "/wails/runtime", map[string]string{"Content-Type": "text/plain"}},
		{"a sandboxed page", http.MethodPost, "/wails/runtime", map[string]string{"Origin": "null"}},
		{"a get with query", http.MethodGet, "/wails/runtime?object=0&method=0", nil},
		{"a get with the header", http.MethodGet, "/wails/runtime?object=0&method=0", map[string]string{"X-Wails-Client-Id": "abc"}},
		{"a foreign origin with the header", http.MethodPost, "/wails/runtime", map[string]string{"X-Wails-Client-Id": "abc", "Origin": "https://dash.axonops.cloud"}},
		{"a lookalike origin", http.MethodPost, "/wails/runtime", map[string]string{"X-Wails-Client-Id": "abc", "Origin": "wails://localhost.evil.test"}},
		{"a cross-site fetch", http.MethodPost, "/wails/runtime", map[string]string{"X-Wails-Client-Id": "abc", "Sec-Fetch-Site": "cross-site"}},
		{"an empty client id", http.MethodPost, "/wails/runtime", map[string]string{"X-Wails-Client-Id": " "}},
		{"a doubled slash", http.MethodPost, "//wails//runtime", nil},
		{"a dot segment", http.MethodPost, "/wails/x/../runtime", nil},
		{"a sub path", http.MethodPost, "/wails/runtime/", nil},
		{"the stream transport", http.MethodPost, "/wails/stream/abc", nil},
		{"the stream socket", http.MethodGet, "/wails/stream", nil},
	}
	for _, tt := range refused {
		reached = 0
		if c := do(tt.method, tt.path, tt.hdr); c != http.StatusForbidden || reached != 0 {
			t.Errorf("%s: code %d reached=%d", tt.name, c, reached)
		}
	}
	// What is not a runtime call is not touched: the runtime script and the pages.
	for _, p := range []string{"/wails/runtime.js", "/renderer/views/index.html", "/wails/runtimex", "/shim/ipc-shim.js"} {
		reached = 0
		if c := do(http.MethodGet, p, nil); c != 200 || reached != 1 {
			t.Errorf("%s: code %d reached=%d", p, c, reached)
		}
	}
}

var nonceRe = regexp.MustCompile(` 'nonce-[^']+'`)

// withoutNonce is a page's policy as it is before the response's nonce.
func withoutNonce(policy string) string { return nonceRe.ReplaceAllString(policy, "") }

func TestWithNonce(t *testing.T) {
	got := withNonce(contentSecurityPolicy, "abc123")
	if !strings.Contains(got, "script-src 'self' 'nonce-abc123' wails:") {
		t.Fatalf("nonce not in script-src: %s", got)
	}
	if strings.Count(got, "nonce-") != 1 {
		t.Fatalf("nonce in more than script-src: %s", got)
	}
	if withNonce(contentSecurityPolicy, "") != contentSecurityPolicy {
		t.Error("an empty nonce changed the policy")
	}
	a, b := newNonce(), newNonce()
	if len(a) < 16 || a == b {
		t.Errorf("nonces %q %q are short or repeated", a, b)
	}
}

func TestHeaders_HTMLPagesGetTheirOwnNonce(t *testing.T) {
	h := withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(nonceFrom(r.Context())))
	}))
	get := func(path string) (string, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Header().Get("Content-Security-Policy"), rec.Body.String()
	}
	csp1, n1 := get("/renderer/views/index.html")
	csp2, n2 := get("/renderer/views/index.html")
	if n1 == "" || n1 == n2 {
		t.Fatalf("nonces %q %q", n1, n2)
	}
	if !strings.Contains(csp1, "'nonce-"+n1+"'") || !strings.Contains(csp2, "'nonce-"+n2+"'") || strings.Contains(csp2, n1) {
		t.Errorf("header does not carry the response's own nonce:\n%s\n%s", csp1, csp2)
	}
	cspJS, nJS := get("/renderer/js/init.js")
	if nJS != "" || strings.Contains(cspJS, "nonce-") {
		t.Errorf("a script file got a nonce: %q %q", cspJS, nJS)
	}
}

func TestAssets_BundledPageCarriesTheHeadersNonce(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "renderer", "views"), 0o755); err != nil {
		t.Fatal(err)
	}
	page := "<html><head></head><body>" + bundledPages["renderer/views/intro.html"].tag + "</body></html>"
	if err := os.WriteFile(filepath.Join(root, "renderer", "views", "intro.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newAssetHandlerWith(root, shimFS, "pkg.Service", fstest.MapFS{"intro.js": {Data: []byte("x")}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/renderer/views/intro.html", nil))
	m := regexp.MustCompile(`<meta name="csp-nonce" content="([^"]+)">`).FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("no nonce meta in %s", rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "'nonce-"+m[1]+"'") {
		t.Errorf("the page's nonce %q is not in the header %q", m[1], rec.Header().Get("Content-Security-Policy"))
	}
}

// The policy refuses inline event handler attributes, so none may be written
// in the renderer's pages or in the markup its code makes. Click actions are
// data-click-* attributes (renderer/js/events/inline-actions.js).
func TestRenderer_HasNoInlineEventHandlerAttributes(t *testing.T) {
	re := regexp.MustCompile(`(?i)[\s"'\x60]on(click|dblclick|change|input|submit|load|error|focus|blur|mouse[a-z]+|key[a-z]+|drag[a-z]*|drop|contextmenu)\s*=`)
	root := filepath.Join("..", "..", "..")
	for _, dir := range []string{"renderer/views", "renderer/js", "custom_modules/renderer"} {
		_ = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "external" {
					return filepath.SkipDir
				}
				return nil
			}
			if ext := filepath.Ext(p); ext != ".js" && ext != ".html" {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			for i, line := range strings.Split(string(b), "\n") {
				if re.MatchString(line) {
					t.Errorf("%s:%d: inline event handler attribute: %s", p, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
	}
}
