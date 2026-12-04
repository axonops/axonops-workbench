package main

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync/atomic"
)

// contentSecurityPolicy is sent with every response of the asset handler.
//
//   - Scripts come only from the app's own origin: no remote script, whatever
//     a page or injected markup asks for.
//   - 'unsafe-inline' stays for two things. The script-tag files of the main
//     window (init.js, utils, libs, events, the vendor scripts) share globals,
//     so the bundle (renderer/bundle/runtime.js) evaluates each in the global
//     scope from an inline <script> element, where the old loader did the
//     same through jQuery's $.ajax(dataType: 'script'); and
//     renderer/views/index.html has onclick="..." attributes. The first can
//     become per-file hashes or real modules, the second needs delegated
//     listeners (#1108, slice 9). Only then can it go.
//   - 'unsafe-eval' stays for what the bundled main window still evaluates as
//     text. A run of the main window without it (query and connection flows,
//     Monaco loaded) recorded one violation, from the ionicons loader
//     (renderer/js/external/ionicons, an eval); the page's own code adds
//     eval() in custom_modules/renderer/shortcuts.js and in
//     renderer/js/events/connections/events-connection-dialogs.js, and the
//     store and js-yaml packages have eval and new Function fallbacks. Monaco
//     did not need it. The node-compat shim (new Function per module) is no
//     longer a reason: the main window does not load it when its bundle is
//     embedded.
//   - Styles allow inline: the renderer sets style attributes and Monaco
//     injects <style> elements.
//   - Images and fonts may be data: or blob: URLs, which the renderer makes
//     for previews and icons. Workers may be blob: for Monaco.
//   - Nothing may be sent to another origin: connect-src names the app's
//     origins only, and forms and framing are limited to the app itself.
//
// "wails:" and the wails.localhost hosts are the origins the webview gives
// the app on Linux and macOS, and on Windows.
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline' 'unsafe-eval' wails: http://wails.localhost https://wails.localhost; " +
	"style-src 'self' 'unsafe-inline' wails: http://wails.localhost https://wails.localhost; " +
	"img-src 'self' data: blob: wails: http://wails.localhost https://wails.localhost; " +
	"font-src 'self' data: wails: http://wails.localhost https://wails.localhost; " +
	"media-src 'self' blob: data:; " +
	"worker-src 'self' blob:; " +
	"connect-src 'self' wails: http://wails.localhost https://wails.localhost; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

// frameSources are the origins a page of the app may frame (the AxonOps tab
// and the local cluster view, see ipc/webview.go). They are read when a page
// is served, not when the app starts, because a connection or a local cluster
// can be saved while the app runs; the frames of a page that is already open
// keep the origins it was served with, and for any other the window opened by
// webview:open is the way.
type frameSources struct {
	f atomic.Pointer[func(context.Context) []string]
}

func (s *frameSources) set(f func(context.Context) []string) { s.f.Store(&f) }

func (s *frameSources) origins(ctx context.Context) []string {
	if s == nil {
		return nil
	}
	if f := s.f.Load(); f != nil {
		return (*f)(ctx)
	}
	return nil
}

// frameOriginRe is one origin as the policy lists it: a scheme, a plain host
// and an optional port. Anything else (a wildcard, a path, a separator that
// would start another directive) is left out.
var frameOriginRe = regexp.MustCompile(`^https?://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

// policyForPage is the policy of an HTML page: the base policy with a
// frame-src that names the page's own origin and the exact origins allowed to
// be framed. Without any, frames fall back to default-src 'self' as before.
// Nothing else in the policy differs.
func policyForPage(origins []string) string {
	var ok []string
	for _, o := range origins {
		if frameOriginRe.MatchString(o) {
			ok = append(ok, o)
		}
	}
	if len(ok) == 0 {
		return contentSecurityPolicy
	}
	return contentSecurityPolicy + "; frame-src 'self' " + strings.Join(ok, " ")
}

// withSecurityHeaders puts the policy and the content-type guard on every
// response of next, errors and the no-renderer page included.
func withSecurityHeaders(next http.Handler) http.Handler {
	return withFrameSources(next, nil)
}

// withFrameSources is withSecurityHeaders with the frame-src of the HTML
// pages made from frames (nil: none).
func withFrameSources(next http.Handler, frames *frameSources) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		policy := contentSecurityPolicy
		if strings.HasSuffix(strings.ToLower(r.URL.Path), ".html") {
			policy = policyForPage(frames.origins(r.Context()))
		}
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// runtimePath is where the page calls the bound service, emits events and
// uses the rest of the Wails runtime.
const runtimePath = "/wails/runtime"

// guardRuntime refuses a call to the Wails runtime that did not come from the
// app's own page. The runtime answers any request it is sent, with the window
// the request came from taken from the webview, not from the sender: a page
// shown in a frame of the main window (the AxonOps tab, the local cluster
// view) is another origin that can still send a request that needs no
// preflight (a form post, or a fetch in no-cors mode with a text body), and Go
// would run it as the main window. The app's own runtime always sends a POST
// with an x-wails-client-id header, which no such request can carry; the Origin
// and Sec-Fetch-Site headers are checked as well when the engine sends them.
func guardRuntime(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isRuntimeCall(r.URL.Path) && !fromAppPage(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isRuntimeCall says whether a path is one the runtime takes calls on: the
// call endpoint and the stream transport, under any spelling that cleans to
// them. The scripts under /wails/ (runtime.js) are read like any other file.
func isRuntimeCall(p string) bool {
	p = path.Clean("/" + p)
	return p == runtimePath || strings.HasPrefix(p, runtimePath+"/") || p == "/wails/stream" || strings.HasPrefix(p, "/wails/stream/")
}

func fromAppPage(r *http.Request) bool {
	if r.Method != http.MethodPost || strings.TrimSpace(r.Header.Get("X-Wails-Client-Id")) == "" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && !isAppURL(o) {
		return false
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "cross-site", "same-site":
		return false
	}
	return true
}

// appOrigins are the origins the webview serves the app from: wails://localhost
// on Linux, wails://wails on macOS (older runtimes used localhost too) and
// http(s)://wails.localhost on Windows and Android.
var appOrigins = []string{
	"wails://localhost",
	"wails://wails",
	"http://wails.localhost",
	"https://wails.localhost",
}

// appOrigin is the origin the pages are loaded from on goos, used to bring a
// window back to its page.
func appOrigin(goos string) string {
	if goos == "windows" {
		return "http://wails.localhost"
	}
	return "wails://localhost"
}

// isAppURL says whether a URL is on one of the app's origins. The test is on
// the parsed scheme and host, so "wails://localhost.evil.test" and
// "http://wails.localhost@evil.test" are not the app.
func isAppURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return false
	}
	origin := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	for _, o := range appOrigins {
		if origin == o {
			return true
		}
	}
	return false
}

// bounceJS is run in a window after a page committed. A page that is not the
// app is replaced by the window's own page. It runs inside the foreign page,
// so it is a repair after the fact, not a block: see guardNavigation.
func bounceJS(goos, page string) string {
	var sb strings.Builder
	sb.WriteString("(function(){var o=")
	sb.WriteString(jsString(appOrigin(goos)))
	sb.WriteString(";var ok=[")
	for i, a := range appOrigins {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(jsString(a))
	}
	sb.WriteString("];if(ok.indexOf(location.protocol+'//'+location.host)<0){location.replace(o+")
	sb.WriteString(jsString(page))
	sb.WriteString(")}})()")
	return sb.String()
}

// jsString quotes a plain ASCII string for a JavaScript source.
func jsString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}
