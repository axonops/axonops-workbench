package main

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// wailsWebviews opens the windows of the webview:open channel (the AI
// assistant, and the AxonOps pages the page's frames cannot show). Such a
// window is made with no HTML, JavaScript or CSS of the app and takes no
// part in the IPC: the registry refuses every channel to a window whose name
// starts with ipc.WebviewWindowPrefix, and the shim is not injected because the
// asset handler is not what serves the page.
type wailsWebviews struct {
	app *application.App
	ext *externalSet
	seq atomic.Uint64
}

var _ ipc.WebviewWindows = (*wailsWebviews)(nil)

// webviewTitle is the app's own title, not the page's. A page on plain http
// that is not on this machine is marked, as the window has no address bar.
func webviewTitle(address string) string {
	const title = "AxonOps Workbench"
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" {
		return title
	}
	if h := strings.ToLower(u.Hostname()); h == "localhost" || h == "127.0.0.1" {
		return title
	}
	return title + " (not secure)"
}

// webviewWindowOptions are the options of a remote page's window.
func webviewWindowOptions(name, address string) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name:            name,
		Title:           webviewTitle(address),
		Width:           1100,
		Height:          760,
		URL:             address,
		DevToolsEnabled: devToolsEnabled,
	}
}

func (h *wailsWebviews) OpenWebview(_ context.Context, address string, onClosed func()) error {
	origin, ok := remoteOrigin(address)
	if !ok {
		return errors.New("not a web address")
	}
	name := ipc.WebviewWindowPrefix + strconv.FormatUint(h.seq.Add(1), 10)
	win := h.app.Window.NewWithOptions(webviewWindowOptions(name, address))
	guardRemote(win, origin)
	id := win.ID()
	h.ext.add(id)
	var once sync.Once
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		once.Do(func() {
			h.ext.remove(id)
			onClosed()
		})
	})
	return nil
}

// remoteOrigin is the scheme, host and port of an address in the form the
// page's location gives them (the default port left out).
func remoteOrigin(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), true
}

// guardRemote keeps a remote window on the origin it was opened on. Wails
// gives Go no hook that can refuse a navigation or read the address, so, as
// for the app's own windows (see guardNavigation), this is a repair after the
// page committed: a script sends the window to a blank page when its origin is
// not the one allowed. The page has run its own scripts by then.
func guardRemote(w application.Window, origin string) {
	js := remoteBounceJS(origin)
	// Wails queues a script until the page's own runtime reports it is ready,
	// and a remote page does not load that runtime, so the script would wait
	// for ever. The window is told it is ready the first time a page commits.
	var ready sync.Once
	for _, ev := range loadedEvents {
		w.RegisterHook(ev, func(*application.WindowEvent) {
			if ww, ok := w.(*application.WebviewWindow); ok {
				ready.Do(func() { ww.HandleMessage("wails:runtime:ready") })
			}
			w.ExecJS(js)
		})
	}
}

func remoteBounceJS(origin string) string {
	return "(function(){if(location.href==='about:blank')return;" +
		"if(location.protocol+'//'+location.host!==" + jsString(origin) + ")location.replace('about:blank')})()"
}
