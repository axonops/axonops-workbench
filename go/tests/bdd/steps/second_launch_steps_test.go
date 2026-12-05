//go:build bdd

package bdd_test

import (
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/secondlaunch"
)

// slWindow is a window of the running app that records what the second-launch
// handler does to it.
type slWindow struct {
	visible, minimised bool
	calls              []string
}

func (s *slWindow) IsVisible() bool   { return s.visible }
func (s *slWindow) IsMinimised() bool { return s.minimised }
func (s *slWindow) UnMinimise()       { s.calls = append(s.calls, "restored"); s.minimised = false }
func (s *slWindow) Focus()            { s.calls = append(s.calls, "focused") }

type secondLaunchState struct {
	windows map[string]*slWindow
	outcome secondlaunch.Outcome
}

func (w *world) slWindow(name string) *slWindow {
	if w.sl.windows == nil {
		w.sl.windows = map[string]*slWindow{}
	}
	if w.sl.windows[name] == nil {
		w.sl.windows[name] = &slWindow{}
	}
	return w.sl.windows[name]
}

func (w *world) theWindowIs(name, state string) error {
	win := w.slWindow(name)
	switch state {
	case "shown":
		win.visible = true
	case "minimised":
		win.visible, win.minimised = true, true
	case "hidden":
		win.visible = false
	default:
		return fmt.Errorf("unknown window state %q", state)
	}
	return nil
}

func (w *world) theAppIsStartedAgain() error {
	w.sl.outcome = secondlaunch.Raise(func(name string) (secondlaunch.Window, bool) {
		win, ok := w.sl.windows[name]
		if !ok {
			return nil, false
		}
		return win, true
	}, "main", "intro")
	return nil
}

func (w *world) theWindowWas(name, calls string) error {
	got := "nothing"
	if win, ok := w.sl.windows[name]; ok && len(win.calls) > 0 {
		got = strings.Join(win.calls, " then ")
	}
	if got != calls {
		return fmt.Errorf("the %s window was %s, want %s", name, got, calls)
	}
	return nil
}

func registerSecondLaunch(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the (main|intro) window is (shown|minimised|hidden)$`, w.theWindowIs)
	sc.Step(`^the app is started again$`, w.theAppIsStartedAgain)
	sc.Step(`^the app is started again (\d+) times$`, func(n int) error {
		for i := 0; i < n; i++ {
			if err := w.theAppIsStartedAgain(); err != nil {
				return err
			}
		}
		return nil
	})
	sc.Step(`^the (main|intro) window was (nothing|focused|restored then focused(?: then focused)*)$`, w.theWindowWas)
	sc.Step(`^the second launch brought the "([^"]*)" forward$`, func(want string) error {
		if string(w.sl.outcome) != want {
			return fmt.Errorf("outcome %q, want %q", w.sl.outcome, want)
		}
		return nil
	})
}
