// Package secondlaunch decides what the running app does when the user starts
// it a second time. The second process exits on its own; the first brings its
// window forward, as the Electron app's second-instance handler did: restore
// the main window if it is minimised, then focus it.
//
// Nothing the second process sends is used. Its arguments, working folder and
// environment could come from any local process, so the first instance does
// not read them and never opens a window, a file or a connection because of
// them. The package does not import Wails: the windows are supplied through
// Window, so the rules are tested here and vetted for every GOOS.
package secondlaunch

// Window is what raising needs of a window; Wails' application.Window has all
// of it.
type Window interface {
	IsVisible() bool
	IsMinimised() bool
	UnMinimise()
	Focus()
}

// Finder looks a window up by name.
type Finder func(name string) (Window, bool)

// Outcome says what Raise did.
type Outcome string

const (
	// Nothing: no window is shown yet.
	Nothing Outcome = "nothing"
	// MainRestored: the main window was minimised, brought back and focused.
	MainRestored Outcome = "main-restored"
	// MainFocused: the main window was shown and is now focused.
	MainFocused Outcome = "main-focused"
	// IntroFocused: the app is still starting; the intro window was focused.
	IntroFocused Outcome = "intro-focused"
)

// Raise brings the app's window forward. A main window that is minimised is
// restored first; one that is shown is focused (a maximised or full-screen
// window keeps its state). A main window that is still hidden is left hidden:
// it is shown by the start-up handshake once the page is ready, and showing it
// earlier would put an empty window on screen. During that time the intro
// window is focused instead. When neither is on screen nothing happens.
func Raise(find Finder, main, intro string) Outcome {
	if find == nil {
		return Nothing
	}
	if w, ok := find(main); ok && w != nil {
		minimised := w.IsMinimised()
		if minimised || w.IsVisible() {
			if minimised {
				w.UnMinimise()
			}
			w.Focus()
			if minimised {
				return MainRestored
			}
			return MainFocused
		}
	}
	if w, ok := find(intro); ok && w != nil && w.IsVisible() {
		w.Focus()
		return IntroFocused
	}
	return Nothing
}
