package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

func TestExternalSet_AddHasRemove(t *testing.T) {
	var s externalSet
	if s.has(1) || s.len() != 0 {
		t.Fatal("not empty")
	}
	s.add(1)
	s.add(9)
	s.add(9)
	if !s.has(1) || !s.has(9) || s.has(2) || s.len() != 2 {
		t.Fatalf("len %d", s.len())
	}
	s.remove(1)
	s.remove(9)
	if s.has(1) || s.len() != 0 {
		t.Fatalf("len %d", s.len())
	}
}

func TestRefuseExternal_AnswersNothingToAWebWindow(t *testing.T) {
	ext := &externalSet{}
	ext.add(7)
	served := 0
	h := refuseExternal(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served++
		w.WriteHeader(http.StatusOK)
	}), ext)
	for name, hdr := range map[string]map[string]string{
		"by name":                  {windowNameHeader: ipc.WebviewWindowPrefix + "3", windowIDHeader: "7"},
		"by id only":               {windowIDHeader: "7"},
		"by name only":             {windowNameHeader: ipc.WebviewWindowPrefix + "1"},
		"web id, app name":         {windowIDHeader: "7", windowNameHeader: ipc.WindowMain},
		"no tags":                  nil,
		"unknown window":           {windowIDHeader: "3", windowNameHeader: "other"},
		"unparsable id, no name":   {windowIDHeader: "junk"},
		"app name in another case": {windowNameHeader: "MAIN"},
	} {
		for _, path := range []string{"/", "/renderer/views/index.html", "/shim/ipc-shim.js", "/wails/runtime.js", "/wails/runtime", "/wails/transport.js", "/package.json"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			for k, v := range hdr {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s: %d", name, path, rec.Code)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s %s: no nosniff", name, path)
			}
		}
	}
	if served != 0 {
		t.Fatalf("a web window was served %d times", served)
	}
}

func TestRefuseExternal_ServesTheAppsOwnWindows(t *testing.T) {
	ext := &externalSet{}
	ext.add(7)
	served := 0
	h := refuseExternal(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }), ext)
	for _, hdr := range []map[string]string{
		{windowIDHeader: "1", windowNameHeader: ipc.WindowMain},
		{windowIDHeader: "2", windowNameHeader: ipc.WindowIntro},
		{windowNameHeader: ipc.WindowMain},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if served != 3 {
		t.Fatalf("served %d of 3", served)
	}
}
