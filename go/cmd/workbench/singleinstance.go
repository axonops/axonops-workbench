package main

import (
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/secondlaunch"
)

// secondInstance answers a second launch of the app. The callback has to be
// given to application.New, which makes the app, so it finds the windows
// through a lookup set right after. A launch that arrives before that finds
// no window and does nothing.
type secondInstance struct {
	mu   sync.Mutex
	find secondlaunch.Finder
}

func (s *secondInstance) set(app *application.App) {
	s.setFinder(func(name string) (secondlaunch.Window, bool) {
		w, ok := app.Window.GetByName(name)
		if !ok || w == nil {
			return nil, false
		}
		return w, true
	})
}

func (s *secondInstance) setFinder(f secondlaunch.Finder) {
	s.mu.Lock()
	s.find = f
	s.mu.Unlock()
}

// launched is the single-instance callback. What the second process sent
// (arguments, working folder) is not used: see package secondlaunch.
func (s *secondInstance) launched(application.SecondInstanceData) {
	s.mu.Lock()
	f := s.find
	s.mu.Unlock()
	secondlaunch.Raise(f, ipc.WindowMain, ipc.WindowIntro)
}
