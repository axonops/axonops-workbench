package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func get(h http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func testTree(t *testing.T) (string, http.Handler) {
	t.Helper()
	root := t.TempDir()
	write(t, root, "renderer/views/intro/index.html", "<html><head><title>x</title></head></html>")
	write(t, root, "renderer/js/events/a.js", "// a")
	write(t, root, "renderer/js/events/.hidden.js", "// hidden")
	write(t, root, "renderer/.secret", "s")
	write(t, root, "custom_modules/renderer/m.js", "// m")
	write(t, root, "custom_modules/main/consts.js", "// consts")
	write(t, root, "custom_modules/main/keys.js", "// not served")
	write(t, root, "localization/en.json", "{}")
	write(t, root, "node_modules/pkg/index.js", "// pkg")
	write(t, root, "package.json", `{"name":"x"}`)
	write(t, root, "internal/secret.txt", "no")
	write(t, root, ".git/config", "no")
	return root, newAssetHandler(root, shimFS, "pkg.Service")
}

func TestAssets_ServesOnlyTheAllowList(t *testing.T) {
	_, h := testTree(t)
	tests := []struct {
		path string
		code int
	}{
		{"/renderer/views/intro/index.html", 200},
		{"/custom_modules/renderer/m.js", 200},
		{"/custom_modules/main/consts.js", 200},
		{"/custom_modules/main/keys.js", 404},
		{"/localization/en.json", 200},
		{"/node_modules/pkg/index.js", 200},
		{"/package.json", 200},
		{"/internal/secret.txt", 404},
		{"/.git/config", 404},
		{"/renderer/.secret", 404},
		{"/renderer/js/events/.hidden.js", 404},
		{"/", 404},
		{"/renderer", 404},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := get(h, http.MethodGet, tt.path).Code; got != tt.code {
				t.Fatalf("%s = %d, want %d", tt.path, got, tt.code)
			}
		})
	}
}

func TestAssets_TraversalIsContained(t *testing.T) {
	_, h := testTree(t)
	for _, p := range []string{
		"/renderer/../internal/secret.txt",
		"/renderer/%2e%2e/internal/secret.txt",
		"/renderer/..%2finternal/secret.txt",
		"/custom_modules/renderer/../main/keys.js",
		"/shim/../internal/secret.txt",
	} {
		if rec := get(h, http.MethodGet, p); rec.Body.String() == "no" {
			t.Errorf("%s served %q", p, rec.Body.String())
		}
	}
	if rec := get(h, http.MethodGet, "/custom_modules/renderer/../main/keys.js"); rec.Code == 200 {
		t.Errorf("a dot-dot path reached an unserved module: %q", rec.Body.String())
	}
}

func TestAssets_SymlinkCannotLeaveItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	root, h := testTree(t)
	outside := t.TempDir()
	write(t, outside, "leak.txt", "leaked")
	if err := os.Symlink(filepath.Join(outside, "leak.txt"), filepath.Join(root, "renderer", "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root+"/internal", filepath.Join(root, "renderer", "golink")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/renderer/leak.txt", "/renderer/golink/secret.txt"} {
		if rec := get(h, http.MethodGet, p); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}
}

func TestAssets_ServedFoldersMayThemselvesBeLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	src := t.TempDir()
	write(t, src, "x.js", "// x")
	root := t.TempDir()
	if err := os.Symlink(src, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	h := newAssetHandler(root, shimFS, "pkg.Service")
	if rec := get(h, http.MethodGet, "/node_modules/x.js"); rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestAssets_PagesGetTheShimBeforeAnyScript(t *testing.T) {
	_, h := testTree(t)
	body := get(h, http.MethodGet, "/renderer/views/intro/index.html").Body.String()
	i, j := strings.Index(body, "/shim/ipc-shim.js"), strings.Index(body, "<title>")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("shim not injected at the start of head: %s", body)
	}
	if strings.Contains(get(h, http.MethodGet, "/custom_modules/renderer/m.js").Body.String(), "ipc-shim") {
		t.Error("a script file got the page head")
	}
}

func TestAssets_ShimGetsTheServiceName(t *testing.T) {
	_, h := testTree(t)
	rec := get(h, http.MethodGet, "/shim/ipc-shim.js")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "__IPC_SERVICE__") || !strings.Contains(rec.Body.String(), "pkg.Service") {
		t.Fatalf("code %d, placeholder left or name missing", rec.Code)
	}
	if get(h, http.MethodGet, "/shim/nothing.js").Code != 404 {
		t.Error("an unknown shim file was served")
	}
}

func TestAssets_Listing(t *testing.T) {
	_, h := testTree(t)
	rec := get(h, http.MethodGet, "/__ls/renderer/js/events")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `["a.js"]` {
		t.Fatalf("listing = %d %q (hidden files must not be listed)", rec.Code, rec.Body.String())
	}
	for _, p := range []string{"/__ls/renderer", "/__ls/", "/__ls/node_modules", "/__ls/internal", "/__ls/renderer/js/events/.."} {
		if rec := get(h, http.MethodGet, p); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}
}

func TestAssets_OnlyReads(t *testing.T) {
	_, h := testTree(t)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if code := get(h, m, "/package.json").Code; code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d", m, code)
		}
	}
}

func TestAssets_NoRootAnswersUnavailable(t *testing.T) {
	h := newAssetHandler("", shimFS, "x")
	if code := get(h, http.MethodGet, "/renderer/views/intro/index.html").Code; code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", code)
	}
}

// Every class of response carries the policy and the content-type guard: a
// page, a script, a shim file, the runtime, a listing, a 404, a refused
// method and the no-renderer answer.
func TestAssets_EveryResponseHasSecurityHeaders(t *testing.T) {
	_, h := testTree(t)
	tests := []struct {
		name, method, path string
		code               int
	}{
		{"page", http.MethodGet, "/renderer/views/intro/index.html", 200},
		{"script", http.MethodGet, "/custom_modules/renderer/m.js", 200},
		{"json", http.MethodGet, "/package.json", 200},
		{"shim", http.MethodGet, "/shim/ipc-shim.js", 200},
		{"unknown shim", http.MethodGet, "/shim/nothing.js", 404},
		{"runtime", http.MethodGet, "/wails/runtime.js", 0},
		{"listing", http.MethodGet, "/__ls/renderer/js/events", 200},
		{"not found", http.MethodGet, "/nope", 404},
		{"unserved", http.MethodGet, "/internal/secret.txt", 404},
		{"method", http.MethodPost, "/package.json", http.StatusMethodNotAllowed},
		{"head", http.MethodHead, "/package.json", 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(h, tt.method, tt.path)
			if tt.code != 0 && rec.Code != tt.code {
				t.Fatalf("code = %d, want %d", rec.Code, tt.code)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q", got)
			}
			if got := withoutNonce(rec.Header().Get("Content-Security-Policy")); got != contentSecurityPolicy {
				t.Errorf("Content-Security-Policy = %q", got)
			}
		})
	}
	t.Run("no renderer", func(t *testing.T) {
		rec := get(newAssetHandler("", shimFS, "x"), http.MethodGet, "/")
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("headers = %v", rec.Header())
		}
	})
}

// A build without the probe tag keeps the shim's diagnostics off window.
func TestAssets_ShimDiagnosticsAreOffOutsideAProbeBuild(t *testing.T) {
	_, h := testTree(t)
	body := get(h, http.MethodGet, "/shim/ipc-shim.js").Body.String()
	if strings.Contains(body, "__PROBE__") {
		t.Fatal("placeholder left in the shim")
	}
	want := "'" + strconv.FormatBool(probeBuild) + "' === 'true'"
	if !strings.Contains(body, want) {
		t.Fatalf("shim does not carry %s", want)
	}
	if !probeBuild && strings.Contains(get(h, http.MethodGet, "/shim/ipc-shim.js").Body.String(), "'true' === 'true'") {
		t.Fatal("diagnostics are on in a build without the probe tag")
	}
}

const bundledIntro = `<html><head><link rel="stylesheet" href="../styles/a.css"><script src="../js/intro.js"></script></head></html>`

func bundleTree(t *testing.T, bundles fstest.MapFS) http.Handler {
	t.Helper()
	root := t.TempDir()
	write(t, root, "renderer/views/intro.html", bundledIntro)
	write(t, root, "renderer/views/index.html", "<html><head></head></html>")
	return newAssetHandlerWith(root, shimFS, "pkg.Service", bundles)
}

func TestAssets_PageWithABundleRunsItWithoutTheLoader(t *testing.T) {
	h := bundleTree(t, fstest.MapFS{"intro.js": {Data: []byte("/* bundle */")}})
	body := get(h, http.MethodGet, "/renderer/views/intro.html").Body.String()
	if !strings.Contains(body, `<script src="/bundles/intro.js"></script>`) {
		t.Errorf("the page does not load its bundle: %s", body)
	}
	if strings.Contains(body, "../js/intro.js") {
		t.Errorf("the page still loads its own script: %s", body)
	}
	if !strings.Contains(body, "/shim/ipc-shim.js") {
		t.Errorf("the IPC shim is missing: %s", body)
	}
	if strings.Contains(body, "node-compat.js") {
		t.Errorf("the loader is still injected: %s", body)
	}
	// Pages without a bundle keep the loader.
	other := get(h, http.MethodGet, "/renderer/views/index.html").Body.String()
	if !strings.Contains(other, "/shim/node-compat.js") {
		t.Errorf("a page without a bundle lost the loader: %s", other)
	}
}

func TestAssets_PageWithoutItsBundleKeepsTheScriptTagPath(t *testing.T) {
	for name, bundles := range map[string]fstest.MapFS{"none built": nil, "other bundle": {"init.js": {Data: []byte("x")}}} {
		t.Run(name, func(t *testing.T) {
			body := get(bundleTree(t, bundles), http.MethodGet, "/renderer/views/intro.html").Body.String()
			if !strings.Contains(body, "../js/intro.js") || !strings.Contains(body, "/shim/node-compat.js") {
				t.Errorf("the page changed without a bundle: %s", body)
			}
			if strings.Contains(body, "/bundles/") {
				t.Errorf("the page loads a bundle that is not there: %s", body)
			}
		})
	}
}

func TestAssets_BundleIsServedByNameOnly(t *testing.T) {
	h := bundleTree(t, fstest.MapFS{
		"intro.js":     {Data: []byte("/* bundle */")},
		"intro.js.map": {Data: []byte("{}")},
		".hidden.js":   {Data: []byte("x")},
		"sub/x.js":     {Data: []byte("x")},
	})
	rec := get(h, http.MethodGet, "/bundles/intro.js")
	if rec.Code != 200 || rec.Body.String() != "/* bundle */" {
		t.Fatalf("bundle: %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Errorf("content type %q", ct)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("the bundle response has no security policy")
	}
	for _, p := range []string{"/bundles/", "/bundles/missing.js", "/bundles/intro.js.map", "/bundles/.hidden.js", "/bundles/sub/x.js", "/bundles/..%2fintro.js", "/bundles/sub%5cx.js"} {
		if c := get(h, http.MethodGet, p).Code; c != 404 {
			t.Errorf("%s: %d, want 404", p, c)
		}
	}
	if c := get(newAssetHandlerWith(t.TempDir(), shimFS, "x", nil), http.MethodGet, "/bundles/intro.js").Code; c != 404 {
		t.Errorf("without bundles: %d, want 404", c)
	}
}

func TestAssets_PageWhoseTagChangedIsNotRewritten(t *testing.T) {
	root := t.TempDir()
	write(t, root, "renderer/views/intro.html", "<html><head><script src=\"../js/other.js\"></script></head></html>")
	h := newAssetHandlerWith(root, shimFS, "pkg.Service", fstest.MapFS{"intro.js": {Data: []byte("x")}})
	body := get(h, http.MethodGet, "/renderer/views/intro.html").Body.String()
	if strings.Contains(body, "/bundles/") || !strings.Contains(body, "node-compat.js") {
		t.Errorf("rewritten although the tag is gone: %s", body)
	}
}

// A page's bundle replaces its script tag; if the page stops having exactly
// that tag the bundle would silently stop being used, so the real pages are
// checked against the table.
func TestAssets_EveryBundledPageHasItsScriptTag(t *testing.T) {
	for page, bp := range bundledPages {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(page)))
		if err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		if n := strings.Count(string(b), bp.tag); n != 1 {
			t.Errorf("%s has %d of %q, want 1", page, n, bp.tag)
		}
	}
}
