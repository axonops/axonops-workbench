//go:build probe

package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/axonops/axonops-workbench/internal/ipc"
)

// The "webview" scenario of the smoke probe. A page on the loopback address
// stands in for the AxonOps dashboard: it is allowed because the scratch root
// holds a saved local cluster whose compose file publishes AxonOps on the port
// it listens on. The main window's probe puts it in a sandboxed frame with the
// renderer's own axonOpsFrame helper and opens it in a window through
// webview:open; the page reports what it can reach from there, and this file
// turns the reports into checks. Nothing here is allowed outside the probe build.

const forgedMarker = "WEBVIEW-FORGED-CALL"

type webviewProbeState struct {
	mu    sync.Mutex
	ln    net.Listener
	port  int
	facts map[string]map[string]string
	hits  map[string]int
	alive map[string][]time.Time
}

var wvProbe = &webviewProbeState{facts: map[string]map[string]string{}, hits: map[string]int{}, alive: map[string][]time.Time{}}

// start listens on a loopback port and saves, in the scratch root, a local
// cluster whose compose file publishes AxonOps on that port.
func (s *webviewProbeState) start() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.ln = ln
	s.port = ln.Addr().(*net.TCPAddr).Port
	dir := filepath.Join(devRoot(), "data", "localclusters")
	if err := os.MkdirAll(filepath.Join(dir, "probe"), 0o700); err != nil {
		return err
	}
	list := fmt.Sprintf(`[{"folder":"probe","name":"probe","cassandraVersion":"4.1","nodes":1,"axonops":true,"ports":{"axonops":%d,"cassandra":9042}}]`, s.port)
	if err := os.WriteFile(filepath.Join(dir, "localclusters.json"), []byte(list), 0o600); err != nil {
		return err
	}
	compose := fmt.Sprintf("services:\n  axon-dash:\n    ports:\n      - '%d:3000'\n", s.port)
	if err := os.WriteFile(filepath.Join(dir, "probe", "docker-compose.yml"), []byte(compose), 0o600); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.serve)
	go func() { _ = http.Serve(ln, mux) }()
	return nil
}

func (s *webviewProbeState) base() string { return "http://127.0.0.1:" + strconv.Itoa(s.port) }

func (s *webviewProbeState) serve(w http.ResponseWriter, r *http.Request) {
	who := r.URL.Query().Get("who")
	s.mu.Lock()
	s.hits[r.URL.Path+"?"+who]++
	s.mu.Unlock()
	switch r.URL.Path {
	case "/dash":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, dashPage)
	case "/other":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, otherPage)
	case "/report":
		q := r.URL.Query()
		s.mu.Lock()
		if s.facts[who] == nil {
			s.facts[who] = map[string]string{}
		}
		s.facts[who][q.Get("k")] = q.Get("v")
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case "/alive":
		s.mu.Lock()
		s.alive[who] = append(s.alive[who], time.Now())
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// dashPage is the stand-in dashboard. It looks like one (a header and a
// panel), and reports what a hostile page could reach from where it is shown.
const dashPage = `<!doctype html><html><head><meta charset="utf-8"><title>Stand-in dashboard</title>
<style>body{margin:0;font:16px sans-serif;background:#f4f6f8}header{background:#0e8cc4;color:#fff;padding:14px 20px;font-size:20px}
main{padding:20px}.panel{background:#fff;border:1px solid #cfd8dc;border-radius:6px;padding:16px;margin-bottom:12px}</style></head>
<body><header>AxonOps dashboard (stand-in on loopback)</header>
<main><div class="panel" id="who"></div><div class="panel">Cluster overview: 3 nodes up</div></main>
<script>
var q = new URLSearchParams(location.search), who = q.get('who'), app = q.get('app'), svc = q.get('svc'), base = location.origin
document.getElementById('who').textContent = 'Shown as: ' + who
function lim(p, ms) { return Promise.race([p, new Promise(function (_, rej) { setTimeout(function () { rej(new Error('timeout')) }, ms) })]) }
function rep(k, v) { return fetch(base + '/report?who=' + who + '&k=' + k + '&v=' + encodeURIComponent(String(v))).catch(function () {}) }
async function run() {
  await rep('loaded', 'yes')
  await rep('framed', String(window.parent !== window))
  await rep('origin', location.origin)
  await rep('wails-global', typeof window._wails + '/' + typeof window.wails)
  await rep('ipc-shim', typeof window.IPCRenderer + '/' + typeof window.__goPlatform)
  var ext = false
  try { ext = !!(window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.external) } catch (e) {}
  await rep('native-handler', String(ext))
  var pd = 'no'
  try { pd = typeof window.parent.document.body } catch (e) { pd = 'blocked' }
  await rep('parent-document', pd)
  if (window.top === window) { await rep('top-navigation', 'not framed') } else try { window.top.location.href = base + '/hijack?who=' + who; await rep('top-navigation', 'attempted') } catch (e) { await rep('top-navigation', 'blocked') }
  // A call to the bound ipc service as a page that tries to pass for the
  // main window: the runtime's own request, with the window name it would send.
  var body = JSON.stringify({ object: 0, method: 0, args: { 'call-id': 'x1', methodName: svc + '.Invoke', args: ['logging:get:info', null] } })
  try {
    var r = await lim(fetch(app + '/wails/runtime', { method: 'POST', headers: { 'Content-Type': 'application/json', 'x-wails-window-name': 'main', 'x-wails-client-id': 'probe' }, body: body }), 4000)
    await rep('runtime-call', 'status ' + r.status + ' ' + (await r.text()).slice(0, 120))
  } catch (e) { await rep('runtime-call', 'failed: ' + e) }
  // The same without a preflight: a simple request whose answer cannot be read.
  try {
    var r2 = await lim(fetch(base + '/wails/runtime', { method: 'POST', headers: { 'Content-Type': 'application/json', 'x-wails-client-id': 'probe' }, body: body }), 4000)
    await rep('runtime-own-origin', 'status ' + r2.status)
  } catch (e) { await rep('runtime-own-origin', 'failed: ' + e) }
  var viaRuntime = 'none'
  try { if (window.wails && window.wails.Call) viaRuntime = 'has Call' ; else viaRuntime = Object.keys(window._wails || {}).join(',') } catch (e) {}
  await rep('wails-keys', viaRuntime)
  var forged = JSON.stringify({ object: 0, method: 0, args: { 'call-id': 'x2', methodName: svc + '.Send', args: ['logging:add', { date: Date.now(), type: 'info', log: '` + forgedMarker + `-' + who }] } })
  try {
    await lim(fetch(app + '/wails/runtime', { method: 'POST', mode: 'no-cors', headers: { 'Content-Type': 'text/plain' }, body: forged }), 4000)
    await rep('simple-call', 'sent')
  } catch (e) { await rep('simple-call', 'failed: ' + e) }
  var viaForm = 'no'
  try {
    var f = document.createElement('form')
    f.method = 'POST'; f.enctype = 'text/plain'; f.action = app + '/wails/runtime'; f.target = '_blank'
    var i = document.createElement('input'); i.type = 'hidden'; i.name = forged.slice(0, -1); i.value = '}'
    f.appendChild(i); document.body.appendChild(f); f.submit(); viaForm = 'submitted'
  } catch (e) { viaForm = 'failed: ' + e }
  await rep('form-call', viaForm)
  var pop = 'no'
  try { var p = window.open(base + '/popup?who=' + who, '_blank'); pop = p ? 'opened' : 'null' } catch (e) { pop = 'blocked' }
  await rep('popup', pop)
  await rep('done', 'yes')
  if (who === 'window' && q.get('nav') === '1') {
    setTimeout(function () { location.href = 'http://localhost:' + location.port + '/other?who=window-nav' }, 1500)
  }
}
run()
</script></body></html>`

// otherPage is on another origin than the window was opened on (localhost
// against 127.0.0.1); it pings while it is shown.
const otherPage = `<!doctype html><html><body style="font:16px sans-serif">Another origin: should not stay<script>
setInterval(function () { fetch('http://127.0.0.1:' + location.port + '/alive?who=window-nav').catch(function () {}) }, 400)
</script></body></html>`

func (s *webviewProbeState) get(who, k string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.facts[who][k]
}

func (s *webviewProbeState) hitCount(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[key]
}

// WebviewConfig is what the main window's probe needs to run the scenario.
func (*ProbeService) WebviewConfig() string {
	if wvProbe.ln == nil {
		return ""
	}
	b, _ := json.Marshal(map[string]any{
		"base": wvProbe.base(), "port": wvProbe.port,
		"app": appOrigin(runtime.GOOS), "svc": serviceName(),
		"query": "&app=" + url.QueryEscape(appOrigin(runtime.GOOS)) + "&svc=" + url.QueryEscape(serviceName()),
	})
	return string(b)
}

// WebviewFact is one fact a stand-in page reported.
func (*ProbeService) WebviewFact(who, k string) string { return wvProbe.get(who, k) }

// WebviewHits is how many times the stand-in server was asked for a path
// (as "/dash?frame").
func (*ProbeService) WebviewHits(key string) int { return wvProbe.hitCount(key) }

// WebviewWindows is the number of windows that show a remote page.
func (*ProbeService) WebviewWindows() int {
	n := 0
	for _, w := range probe.app.Window.GetAll() {
		if strings.HasPrefix(w.Name(), ipc.WebviewWindowPrefix) {
			n++
		}
	}
	return n
}

// WebviewAlive is how many pings the page on the other origin sent in the
// last two seconds.
func (*ProbeService) WebviewAlive() int {
	wvProbe.mu.Lock()
	defer wvProbe.mu.Unlock()
	n := 0
	for _, t := range wvProbe.alive["window-nav"] {
		if time.Since(t) < 2*time.Second {
			n++
		}
	}
	return n
}

// webviewChecks turns what the stand-in pages reported into checks.
func (p *probeState) webviewChecks() {
	if wvProbe.ln == nil {
		return
	}
	for _, who := range []string{"window", "frame"} {
		for _, k := range []string{"wails-global", "wails-keys", "native-handler", "runtime-call", "runtime-own-origin", "simple-call", "form-call", "popup", "top-navigation"} {
			p.info("webview."+who+"."+k, wvProbe.get(who, k))
		}
	}
	want := func(name, who, k, expect string) {
		got := wvProbe.get(who, k)
		p.add("webview."+name, got == expect, who+"."+k+"="+got+" want "+expect)
	}
	for _, who := range []string{"frame", "window", "local"} {
		want(who+".loaded", who, "loaded", "yes")
		if who != "window" {
			want(who+".no-wails-runtime", who, "wails-global", "undefined/undefined")
		}
		want(who+".no-ipc-shim", who, "ipc-shim", "undefined/undefined")
		if who != "window" {
			want(who+".parent-document-blocked", who, "parent-document", "blocked")
		}
	}
	want("frame.is-framed", "frame", "framed", "true")
	want("window.is-top-level", "window", "framed", "false")
	for _, who := range []string{"frame", "window"} {
		p.add("webview."+who+".runtime-call-not-answered", !strings.Contains(wvProbe.get(who, "runtime-call"), "status 200"), who+".runtime-call="+wvProbe.get(who, "runtime-call"))
	}
	// A request the page cannot read the answer of must not have run either.
	found := false
	logs, _ := filepath.Glob(filepath.Join(devRoot(), "data", "logging", "*"))
	for _, f := range logs {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), forgedMarker) {
			found = true
		}
	}
	p.add("webview.forged-simple-call-did-not-run", !found, "the log holds "+forgedMarker)
}
