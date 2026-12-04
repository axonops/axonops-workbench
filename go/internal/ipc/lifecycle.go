package ipc

import "sync"

// Lifecycle is the start-up handshake of the Electron app. The intro window
// reports "loaded" once the licence notice has been acknowledged, the main
// window reports "initialized" once its scripts have run; when both have
// been heard the intro window is closed, the main window is shown and
// maximised, and the main window is told ("windows-shown") to load the
// workspaces. Electron polled for this every 125 ms; here the second report
// triggers it.
type Lifecycle struct {
	host Host

	mu          sync.Mutex
	loaded      bool
	initialized bool
	shown       bool
}

// NewLifecycle returns a handshake that acts through host.
func NewLifecycle(host Host) *Lifecycle { return &Lifecycle{host: host} }

// Loaded records the intro window's report.
func (l *Lifecycle) Loaded() { l.update(func() { l.loaded = true }) }

// Initialized records the main window's report.
func (l *Lifecycle) Initialized() { l.update(func() { l.initialized = true }) }

// Shown reports whether the main window has been shown.
func (l *Lifecycle) Shown() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.shown
}

func (l *Lifecycle) update(set func()) {
	l.mu.Lock()
	set()
	ready := l.loaded && l.initialized && !l.shown
	if ready {
		l.shown = true
	}
	l.mu.Unlock()
	if !ready {
		return
	}
	l.host.Close(WindowIntro)
	l.host.Show(WindowMain)
	l.host.Maximise(WindowMain)
	_ = l.host.Push(WindowMain, "windows-shown", nil)
}
