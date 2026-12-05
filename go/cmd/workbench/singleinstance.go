package main

import (
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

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
func (s *secondInstance) launched(application.SecondInstanceData) { s.raise() }

// reopened is the macOS Dock click (or a second open of the app from Finder)
// on the running app. Closing the main window only minimises it there (see
// ipc.Deps.MinimiseOnClose), and a minimised window does not count as visible,
// so the click has to restore it: the same as a second launch, as Electron's
// `activate` handler did.
func (s *secondInstance) reopened() { s.raise() }

func (s *secondInstance) raise() {
	s.mu.Lock()
	f := s.find
	s.mu.Unlock()
	secondlaunch.Raise(f, ipc.WindowMain, ipc.WindowIntro)
}

// watchReopen restores the window when the Dock icon is clicked. The event
// only exists on macOS.
func watchReopen(app *application.App, s *secondInstance, goos string) {
	if goos != "darwin" {
		return
	}
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { s.reopened() })
}
