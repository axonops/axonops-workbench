package main

import (
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

const (
	mainPage  = "/renderer/views/index.html"
	introPage = "/renderer/views/intro.html"
)

// mainWindowOptions and introWindowOptions are the two windows the Electron
// app showed at start-up. The web inspector follows devToolsEnabled, never
// the Wails default.
func mainWindowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name:            ipc.WindowMain,
		Title:           "AxonOps Workbench",
		Width:           1280,
		Height:          800,
		URL:             mainPage,
		Hidden:          true,
		DevToolsEnabled: devToolsEnabled,
	}
}

func introWindowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name:            ipc.WindowIntro,
		Title:           "AxonOps Workbench",
		Width:           700,
		Height:          425,
		URL:             introPage,
		Frameless:       true,
		AlwaysOnTop:     true,
		DisableResize:   true,
		DevToolsEnabled: devToolsEnabled,
	}
}

// newWindows creates the two windows the Electron app showed at start-up: the
// main window, hidden until the renderer reports it is initialized, and the
// small frameless intro window shown meanwhile (it is closed by the
// lifecycle handshake). The hidden background-processes window of Electron
// has no counterpart: its work is done by Go services.
func newWindows(app *application.App, term *ipc.Terminator) {
	mainWin := app.Window.NewWithOptions(mainWindowOptions())
	guardNavigation(mainWin, mainPage)
	holdClose(mainWin, term)
	guardNavigation(app.Window.NewWithOptions(introWindowOptions()), introPage)
}

// holdClose cancels the first close of the main window so the page can close
// its work areas before the app ends (see ipc.Terminator). The hook only
// answers; the app is ended by the terminator's timer.
func holdClose(w application.Window, term *ipc.Terminator) {
	w.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if term.OnClose(w.Name()) {
			e.Cancel()
		}
	})
}

// loadedEvents are the events each platform raises when the top frame has
// committed a page.
var loadedEvents = []events.WindowEventType{
	events.Linux.WindowLoadCommitted,
	events.Windows.WebViewNavigationCompleted,
	events.Mac.WebViewDidCommitNavigation,
}

// guardNavigation keeps the window's top frame on the app's origin. The page
// side (shim/ipc-shim.js) cancels links, forms, window.open and navigations to
// another origin. Wails offers no hook that can refuse a navigation or tell
// Go the address, so this is the second layer: after a page commits, a script
// is run in it that sends the window back to its own page if the origin is
// not the app's. That is a repair, not a block: the foreign page has run its
// own scripts by then. The Content-Security-Policy (form-action,
// frame-ancestors, connect-src) limits what the app's own pages can send out.
func guardNavigation(w application.Window, page string) {
	js := bounceJS(runtime.GOOS, page)
	for _, ev := range loadedEvents {
		w.RegisterHook(ev, func(*application.WindowEvent) { w.ExecJS(js) })
	}
}
