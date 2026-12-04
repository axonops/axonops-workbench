package main

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// pushEvent is the one Wails event that carries main-to-renderer messages.
// The shim turns it back into the channel the page listens on.
const pushEvent = "ipc:push"

// wailsHost gives the channel handlers the windows of the app.
type wailsHost struct {
	app *application.App
}

var _ ipc.Host = (*wailsHost)(nil)

// forgedPushes counts ipc:push events a page emitted. Wails sends such an
// event to every window and gives Go no way to cancel it, so the shim drops
// it; this only makes the attempt visible.
var forgedPushes atomic.Int64

// watchForgedPushes counts and reports the ipc:push events pages emit. The
// host's own pushes go to one window directly and never reach this listener.
func watchForgedPushes(app *application.App, report func(sender string)) {
	app.Event.On(pushEvent, func(e *application.CustomEvent) {
		forgedPushes.Add(1)
		if report != nil {
			report(e.Sender)
		}
	})
}

func (h *wailsHost) window(name string) (application.Window, bool) {
	return h.app.Window.GetByName(name)
}

// Push delivers to one window only; the event never reaches Go listeners or
// other windows. The shim ignores any ipc:push that has a sender, so a page
// cannot pass for Go by emitting the same event name (see watchForgedPushes).
func (h *wailsHost) Push(window, channel string, payload any) error {
	w, ok := h.window(window)
	if !ok {
		return errors.New("window not found: " + window)
	}
	w.DispatchWailsEvent(&application.CustomEvent{
		Name: pushEvent,
		Data: map[string]any{"channel": channel, "payload": payload},
	})
	return nil
}

func (h *wailsHost) Show(window string) {
	if w, ok := h.window(window); ok {
		w.Show()
	}
}

func (h *wailsHost) Maximise(window string) {
	if w, ok := h.window(window); ok {
		w.Maximise()
	}
}

func (h *wailsHost) Close(window string) {
	if w, ok := h.window(window); ok {
		w.Close()
	}
}

func (h *wailsHost) ToggleFullscreen(window string) {
	if w, ok := h.window(window); ok {
		w.ToggleFullscreen()
	}
}

func (h *wailsHost) IsFocused(window string) bool {
	w, ok := h.window(window)
	return ok && w.IsFocused()
}

func (h *wailsHost) Quit() { h.app.Quit() }

func (h *wailsHost) IsDarkMode() bool { return h.app.Env.IsDarkMode() }

// callingWindow names the window a bound call came from; Wails puts it in the
// context of every call that comes from a window.
func callingWindow(ctx context.Context) string {
	if w, ok := ctx.Value(application.WindowKey).(application.Window); ok {
		return w.Name()
	}
	return ""
}

// serviceName is the name the shim calls the bound service by: the package
// path, type and the method are the ones Wails derives itself.
func serviceName() string {
	t := reflect.TypeFor[ipc.Service]()
	return t.PkgPath() + "." + t.Name()
}
