package main

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// An embedded tree is served like the source tree: same allow list, same
// listing rules, and no way to read what was not staged.
func embeddedTree() assetSrc {
	return embedSrc(fstest.MapFS{
		"renderer/views/intro.html":     {Data: []byte("<html><head></head></html>")},
		"renderer/js/events/a.js":       {Data: []byte("// a")},
		"renderer/js/events/.hidden.js": {Data: []byte("// hidden")},
		"custom_modules/renderer/m.js":  {Data: []byte("// m")},
		"custom_modules/main/consts.js": {Data: []byte("// consts")},
		"custom_modules/main/keys.js":   {Data: []byte("// not served")},
		"localization/en.json":          {Data: []byte("{}")},
		"node_modules/pkg/index.js":     {Data: []byte("// pkg")},
		"package.json":                  {Data: []byte(`{"name":"x"}`)},
		"node_modules/pkg/.env":         {Data: []byte("no")},
	})
}

func TestEmbeddedAssets_ServeTheAllowListOnly(t *testing.T) {
	h := assetHandlerSrc(embeddedTree(), shimFS, "pkg.Service", nil)
	tests := []struct {
		path string
		code int
	}{
		{"/renderer/views/intro.html", 200},
		{"/custom_modules/renderer/m.js", 200},
		{"/custom_modules/main/consts.js", 200},
		{"/custom_modules/main/keys.js", 404},
		{"/localization/en.json", 200},
		{"/node_modules/pkg/index.js", 200},
		{"/node_modules/pkg/.env", 404},
		{"/package.json", 200},
		{"/embedded/package.json", 404},
		{"/renderer/../package.json", 200},
		{"/renderer/js/events/.hidden.js", 404},
		{"/missing.js", 404},
	}
	for _, tc := range tests {
		if got := get(h, http.MethodGet, tc.path).Code; got != tc.code {
			t.Errorf("GET %s = %d, want %d", tc.path, got, tc.code)
		}
	}
	if got := get(h, http.MethodPost, "/package.json").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", got)
	}
}

func TestEmbeddedAssets_ListingHidesDotFilesAndOtherFolders(t *testing.T) {
	h := assetHandlerSrc(embeddedTree(), shimFS, "pkg.Service", nil)
	rec := get(h, http.MethodGet, "/__ls/renderer/js/events")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `["a.js"]` {
		t.Fatalf("listing = %d %q", rec.Code, rec.Body.String())
	}
	if c := get(h, http.MethodGet, "/__ls/node_modules").Code; c != 404 {
		t.Fatalf("listing node_modules = %d, want 404", c)
	}
}

func TestEmbeddedAssets_PageGetsTheShim(t *testing.T) {
	h := assetHandlerSrc(embeddedTree(), shimFS, "pkg.Service", nil)
	body := get(h, http.MethodGet, "/renderer/views/intro.html").Body.String()
	if !strings.Contains(body, "/shim/ipc-shim.js") {
		t.Fatalf("page not injected: %q", body)
	}
}
