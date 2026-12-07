package ipc

import (
	"sync"
	"time"
)

// AppTerminating is the push that tells the main window the app is about to
// end, so it can close its work areas (and with them the sessions and tunnels
// they own) before the process goes.
const AppTerminating = "app-terminating"

// TerminateGrace is how long the page gets between that push and the end of
// the app, as in Electron (250 ms).
const TerminateGrace = 250 * time.Millisecond

// Terminator runs the one way the app ends from the window side: the page is
// told ("app-terminating"), given a short grace, and then the app quits, or
// quits and starts again. Electron's main window prevented its first close
// only, to have the same grace; the close of the window by its own button, the
// Quit action and the Restart action all lead here, and only the first of
// them does anything: later ones are ignored until the app is gone.
//
// On macOS the close button of the main window minimises it (an app stays in
// the dock until Quit), unless Quit or Restart was asked for.
type Terminator struct {
	host     Host
	grace    time.Duration
	after    func(d time.Duration, f func())
	minimise bool

	mu      sync.Mutex
	started bool
	done    bool
}

// TerminatorOption configures NewTerminator.
type TerminatorOption func(*Terminator)

// WithTerminateGrace sets the wait between the push and the end of the app.
func WithTerminateGrace(d time.Duration) TerminatorOption {
	return func(t *Terminator) { t.grace = d }
}

// WithMinimiseOnClose makes the close button of the main window minimise it
// instead of ending the app.
func WithMinimiseOnClose() TerminatorOption {
	return func(t *Terminator) { t.minimise = true }
}

// WithTerminateTimer replaces how the wait is made. It is for tests.
func WithTerminateTimer(f func(d time.Duration, run func())) TerminatorOption {
	return func(t *Terminator) { t.after = f }
}

// NewTerminator returns a Terminator that acts through host.
func NewTerminator(host Host, opts ...TerminatorOption) *Terminator {
	t := &Terminator{host: host, grace: TerminateGrace, after: func(d time.Duration, f func()) { time.AfterFunc(d, f) }}
	for _, o := range opts {
		o(t)
	}
	return t
}

// Quit ends the app after the grace.
func (t *Terminator) Quit() { t.begin(false) }

// Restart ends the app after the grace and starts it again.
func (t *Terminator) Restart() { t.begin(true) }

// Terminating reports whether the app is on its way out.
func (t *Terminator) Terminating() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started
}

// OnClose is the window's close hook: it returns true when the close must be
// cancelled. Only the main window is held back; the window is never closed
// from here (the hook runs on the UI thread), the app is ended by the timer.
func (t *Terminator) OnClose(window string) (cancel bool) {
	if window != WindowMain {
		return false
	}
	t.mu.Lock()
	switch {
	case t.done:
		t.mu.Unlock()
		return false
	case t.started:
		t.mu.Unlock()
		return true
	case t.minimise:
		t.mu.Unlock()
		t.host.Minimise(WindowMain)
		return true
	}
	t.mu.Unlock()
	t.begin(false)
	return true
}

// QuitNow ends the app with no grace, for a quit asked before the main page
// has anything to close (the intro window's start-up failure).
func (t *Terminator) QuitNow() {
	t.mu.Lock()
	t.started, t.done = true, true
	t.mu.Unlock()
	t.host.Quit()
}

// ShouldQuit is the app's quit hook: Cmd+Q, the dock, logout, and the quit
// that finish asks for. A quit that arrives before the terminator has
// finished is refused and becomes the usual one, so the page gets its grace.
func (t *Terminator) ShouldQuit() bool {
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()
	if done {
		return true
	}
	t.begin(false)
	return false
}

func (t *Terminator) begin(restart bool) {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return
	}
	t.started = true
	t.mu.Unlock()
	_ = t.host.Push(WindowMain, AppTerminating, nil)
	t.after(t.grace, func() { t.finish(restart) })
}

func (t *Terminator) finish(restart bool) {
	t.mu.Lock()
	t.done = true
	t.mu.Unlock()
	if restart {
		// A restart that cannot start the new process still ends this one:
		// the person asked for the app to close.
		_ = t.host.Relaunch()
	}
	t.host.Quit()
}

// Terminator returns the one terminator of these deps, made on first use.
func (d *Deps) Terminator() *Terminator {
	d.termMu.Lock()
	defer d.termMu.Unlock()
	if d.term == nil {
		var opts []TerminatorOption
		if d.MinimiseOnClose {
			opts = append(opts, WithMinimiseOnClose())
		}
		d.term = NewTerminator(d.Host, opts...)
	}
	return d.term
}
