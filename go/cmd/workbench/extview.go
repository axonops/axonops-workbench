package main

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// externalSet holds the IDs of the web windows that are open: windows that
// show a page the app does not own (see wailsWebviews).
type externalSet struct {
	mu  sync.Mutex
	ids map[uint]struct{}
}

func (s *externalSet) add(id uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = map[uint]struct{}{}
	}
	s.ids[id] = struct{}{}
}

func (s *externalSet) remove(id uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ids, id)
}

func (s *externalSet) has(id uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[id]
	return ok
}

func (s *externalSet) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ids)
}

// Wails tags each request of a window with the window's ID and name; the tags
// are set by the native side after the page's own headers, so a page cannot
// choose them.
const (
	windowIDHeader   = "x-wails-window-id"
	windowNameHeader = "x-wails-window-name"
)

// refuseExternal serves only the app's own windows. It fails closed: a request
// without their name, or from a window known to be external, gets nothing, so
// a remote page that sends its window to the app's origin gets no page, no
// runtime and no shim.
func refuseExternal(next http.Handler, ext *externalSet) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fromAppWindow(r, ext) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func fromAppWindow(r *http.Request, ext *externalSet) bool {
	if id, err := strconv.ParseUint(r.Header.Get(windowIDHeader), 10, strconv.IntSize); err == nil && ext.has(uint(id)) {
		return false
	}
	switch r.Header.Get(windowNameHeader) {
	case ipc.WindowMain, ipc.WindowIntro:
		return true
	}
	return false
}
