package main

import (
	"context"
	_ "embed"
	"errors"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/axonops/axonops-workbench/internal/ipc"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
)

const (
	mainPage  = "/renderer/views/index.html"
	introPage = "/renderer/views/intro.html"
)

// windowIcon is the icon the Electron build gave its windows (renderer/assets/
// images/axonops-icon-256x256.png; a test keeps the two copies equal). Wails
// uses it for the taskbar and window switcher on Linux; Windows and macOS take
// theirs from the executable and the bundle.
//
//go:embed icon/axonops-icon-256x256.png
var windowIcon []byte

// Electron's minimum size and background colour (main/main.js).
const (
	minWindowWidth  = 1266
	minWindowHeight = 768
)

// windowBackground is #17181a, painted before the first page does.
var windowBackground = application.NewRGBA(0x17, 0x18, 0x1a, 0xff)

// The intro window is transparent in Electron (transparent, rgba(255,255,255,0)),
// which Wails offers only with a compositor on Linux; it keeps Wails' default
// background here rather than the dark colour of the main window.
//
// mainWindowOptions and introWindowOptions are the two windows the Electron
// app showed at start-up. The web inspector follows devToolsEnabled, never
// the Wails default. The main window is shown maximised by the lifecycle
// handshake (ipc.Lifecycle), as in Electron.
func mainWindowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name:             ipc.WindowMain,
		Title:            "AxonOps Workbench",
		Width:            1280,
		Height:           800,
		MinWidth:         minWindowWidth,
		MinHeight:        minWindowHeight,
		InitialPosition:  application.WindowCentered,
		BackgroundColour: windowBackground,
		Linux:            application.LinuxWindow{Icon: windowIcon},
		URL:              mainPage,
		Hidden:           true,
		DevToolsEnabled:  devToolsEnabled,
	}
}

// startKeychainTimeout bounds the keychain read made before the main window
// exists.
const startKeychainTimeout = 10 * time.Second

// mainWindowOptionsAtStart is mainWindowOptions with the content protection
// saved in Settings (the keychain slot, "true" when on). The renderer sends
// the setting only when Settings is saved, so without this it was off after
// every start. A missing slot or an error means off; an error other than a
// missing slot is passed to logf. On Linux the setting is hidden and Wails
// cannot apply it, so the keychain is not read there.
func mainWindowOptionsAtStart(ctx context.Context, goos string, kc interface {
	Get(ctx context.Context, slot, id string) (string, error)
}, logf func(string)) application.WebviewWindowOptions {
	o := mainWindowOptions()
	if goos == "linux" {
		return o
	}
	v, err := kc.Get(ctx, keychain.SlotContentProtection, "")
	if err != nil && !errors.Is(err, keychain.ErrNotFound) {
		logf("Content protection could not be read from the keychain; the window starts unprotected. Details: " + err.Error())
	}
	o.ContentProtectionEnabled = err == nil && v == "true"
	return o
}

func introWindowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name:            ipc.WindowIntro,
		Title:           "AxonOps Workbench",
		Width:           700,
		Height:          425,
		InitialPosition: application.WindowCentered,
		Linux:           application.LinuxWindow{Icon: windowIcon},
		URL:             introPage,
		Frameless:       true,
		AlwaysOnTop:     true,
		DisableResize:   true,
		DevToolsEnabled: devToolsEnabled,
	}
}

// newWindows creates the two windows the Electron app showed at start-up: the
// main window (made with mainOpts), hidden until the renderer reports it is
// initialized, and the small frameless intro window shown meanwhile (it is
// closed by the lifecycle handshake). The hidden background-processes window
// of Electron has no counterpart: its work is done by Go services.
func newWindows(app *application.App, term *ipc.Terminator, mainOpts application.WebviewWindowOptions) {
	mainWin := app.Window.NewWithOptions(mainOpts)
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
