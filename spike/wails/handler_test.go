package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler_Routing(t *testing.T) {
	dir := t.TempDir()
	must := func(p, body string) {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	must("vendor/lib.js", "VENDOR")
	must("renderer/views/index.html", "<html><head><title>x</title></head></html>")
	must("renderer/views/nohead.html", "<p>hi</p>")
	must("renderer/js/a.js", "RJS")
	h := newHandler(fstest.MapFS{"probe.html": {Data: []byte("PROBE")}}, dir)

	tests := []struct {
		name, path, wantBody string
		wantCode             int
		prefix               bool
	}{
		{"embedded page", "/probe.html", "PROBE", 200, false},
		{"vendor from disk", "/vendor/lib.js", "VENDOR", 200, false},
		{"renderer asset", "/renderer/js/a.js", "RJS", 200, false},
		{"renderer html gets hook after head", "/renderer/views/index.html", `<head><script src="/spike-hook.js"></script><title>`, 200, true},
		{"renderer html without head gets hook first", "/renderer/views/nohead.html", `<script src="/spike-hook.js"></script><p>`, 200, true},
		{"missing renderer html", "/renderer/views/none.html", "", 404, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != tt.wantCode {
				t.Fatalf("code %d, want %d", rec.Code, tt.wantCode)
			}
			body := rec.Body.String()
			if tt.prefix && !strings.Contains(body, tt.wantBody) || !tt.prefix && tt.wantBody != "" && body != tt.wantBody {
				t.Fatalf("body %q, want %q", body, tt.wantBody)
			}
		})
	}
}
