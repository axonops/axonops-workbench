package main

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// pushEvent is the one Wails event that carries main-to-renderer messages.
// The shim turns it back into the channel the page listens on.
const pushEvent = "ipc:push"

// wailsHost gives the channel handlers the windows of the app.
type wailsHost struct {
	app *application.App

	menuSeq  atomic.Uint64
	menuMu   sync.Mutex
	menu     *application.ContextMenu
	menuName string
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

// watchTheme pushes the operating system's light or dark setting to the main
// window whenever it changes (Wails reports it on Linux through the desktop
// portal, on macOS and Windows through the system notifications). Where the
// platform cannot report a change, the page keeps the value it asked for at
// start.
func watchTheme(app *application.App, h *wailsHost) {
	app.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) {
		ipc.PushTheme(h)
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

func (h *wailsHost) Minimise(window string) {
	if w, ok := h.window(window); ok {
		w.Minimise()
	}
}

func (h *wailsHost) Hide(window string) {
	if w, ok := h.window(window); ok {
		w.Hide()
	}
}

func (h *wailsHost) Relaunch() error { return relaunchSelf() }

// SetContentProtection is passed to the window; on Linux Wails has no
// implementation behind it, so it is accepted and does nothing there.
func (h *wailsHost) SetContentProtection(window string, on bool) {
	if w, ok := h.window(window); ok {
		w.SetContentProtection(on)
	}
}

// ShowMessageBox shows the box over the window. The native dialog may block
// the thread that shows it until it is answered, so it is shown from a
// goroutine of its own.
func (h *wailsHost) ShowMessageBox(window string, box ipc.MessageBox, onClose func(button int)) error {
	w, ok := h.window(window)
	if !ok {
		return errors.New("window not found: " + window)
	}
	var dlg *application.MessageDialog
	switch box.Kind {
	case "error":
		dlg = h.app.Dialog.Error()
	case "warning":
		dlg = h.app.Dialog.Warning()
	case "question":
		dlg = h.app.Dialog.Question()
	default:
		dlg = h.app.Dialog.Info()
	}
	dlg.SetTitle(box.Title).SetMessage(box.Message).AttachToWindow(w)
	for i, label := range box.Buttons {
		dlg.AddButton(label).OnClick(func() { onClose(i) })
	}
	go dlg.Show()
	return nil
}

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

// ShowContextMenu pops a native menu up in a window. Only one menu is kept: the
// previous one is released when the next is shown. The click handlers run on
// the UI thread, so onSelect only pushes.
func (h *wailsHost) ShowContextMenu(window string, items []ipc.MenuItem, x, y int, onSelect func(ipc.MenuItem)) error {
	w, ok := h.window(window)
	if !ok {
		return errors.New("window not found: " + window)
	}
	name := "ctx-" + strconv.FormatUint(h.menuSeq.Add(1), 10)
	// Not NewContextMenu or Update: either builds the native menu before the
	// items are there, as a menu bar, and the popup then fails. The native
	// popup menu is made when the menu is opened.
	menu := h.app.ContextMenu.New()
	fillMenu(menu.Menu, items, onSelect)
	h.app.ContextMenu.Add(name, menu)

	h.menuMu.Lock()
	prev, prevName := h.menu, h.menuName
	h.menu, h.menuName = menu, name
	h.menuMu.Unlock()
	if prev != nil {
		h.app.ContextMenu.Remove(prevName)
		prev.Menu.Destroy()
	}
	w.OpenContextMenu(&application.ContextMenuData{Id: name, X: x, Y: y})
	return nil
}

// editRoles are the menu roles whose items run the webview's own editing
// command (Wails 3.1: webview_window_linux_editing.go; the native responder
// chain on macOS).
var editRoles = map[string]application.Role{
	"cut":       application.Cut,
	"copy":      application.Copy,
	"paste":     application.Paste,
	"selectAll": application.SelectAll,
}

func fillMenu(m *application.Menu, items []ipc.MenuItem, onSelect func(ipc.MenuItem)) {
	for _, it := range items {
		switch {
		case it.Separator:
			m.AddSeparator()
		case len(it.Submenu) > 0:
			sub := m.AddSubmenu(it.Label)
			fillMenu(sub, it.Submenu, onSelect)
		case it.Role != "":
			if r, ok := editRoles[it.Role]; ok {
				// No shortcut on the item: GTK would register it on the window
				// for as long as the menu lives and take Ctrl+C and Ctrl+V from
				// the page.
				item := application.NewRole(r)
				item.RemoveAccelerator()
				m.Append(application.NewMenuFromItems(item))
			}
		default:
			it := it
			mi := m.Add(it.Label)
			mi.SetEnabled(!it.Disabled)
			mi.OnClick(func(*application.Context) { onSelect(it) })
		}
	}
}
