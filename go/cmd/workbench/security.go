package main

import (
	"net/http"
	"net/url"
	"strings"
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

// withSecurityHeaders puts the policy and the content-type guard on every
// response of next, errors and the no-renderer page included.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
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
