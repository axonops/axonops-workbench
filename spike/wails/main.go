// Command spike is a throwaway Wails v3 shell used to judge the framework
// against AxonOps Workbench's needs. See FINDINGS.md.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/spike/wails/internal/cql"
	"github.com/axonops/axonops-workbench/spike/wails/internal/probe"
)

// Only committed files are embedded so a clean checkout builds; the large
// vendored libraries and the renderer copy are served from disk instead.
//
//go:embed frontend/probe.html frontend/idle.html frontend/spike-hook.js
var embedded embed.FS

type config struct {
	assetsDir string
	page      string
	results   string
	timeout   time.Duration
	hold      time.Duration
	cqlHost   string
	cqlPort   int
	cqlUser   string
	cqlKS     string
	protect   bool
}

func main() {
	var c config
	flag.StringVar(&c.assetsDir, "assets-dir", "frontend/dist", "directory produced by scripts/prepare-frontend.sh")
	flag.StringVar(&c.page, "page", "/probe.html", "initial page path")
	flag.StringVar(&c.results, "results", "", "write probe results JSON here and quit when reported")
	flag.DurationVar(&c.timeout, "timeout", 0, "quit with failure after this long (0 disables)")
	flag.DurationVar(&c.hold, "hold", 0, "keep running this long after the report, for memory sampling")
	flag.StringVar(&c.cqlHost, "cql-host", "", "Cassandra host for the end-to-end query check (password via SPIKE_CQL_PASSWORD)")
	flag.IntVar(&c.cqlPort, "cql-port", 9042, "Cassandra port")
	flag.StringVar(&c.cqlUser, "cql-user", "", "Cassandra username")
	flag.StringVar(&c.cqlKS, "cql-keyspace", "", "Cassandra keyspace")
	flag.BoolVar(&c.protect, "content-protection", false, "create the window with ContentProtectionEnabled")
	flag.Parse()
	os.Exit(run(c))
}

func run(c config) int {
	root, err := fs.Sub(embedded, "frontend")
	if err != nil {
		log.Print(err)
		return 2
	}
	bridge := &Bridge{
		cfg: c,
		cql: cql.NewService(cql.OpenGocql),
		rec: probe.NewRecorder(c.results),
	}

	app := application.New(application.Options{
		Name:     "AxonOps Workbench Spike",
		Services: []application.Service{application.NewService(bridge)},
		Assets: application.AssetOptions{
			Handler: newHandler(root, c.assetsDir),
		},
	})
	bridge.quit = app.Quit

	bridge.win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "AxonOps Workbench Spike",
		Width:  1200,
		Height: 800,
		URL:    c.page,

		ContentProtectionEnabled: c.protect,
	})

	if c.timeout > 0 {
		time.AfterFunc(c.timeout, func() {
			bridge.markTimeout()
			app.Quit()
		})
	}
	if err := app.Run(); err != nil {
		log.Print(err)
		return 2
	}
	bridge.cql.Close()
	if c.results != "" && !bridge.reported() {
		fmt.Fprintln(os.Stderr, "no report received from page")
		return 1
	}
	return bridge.exitCode()
}

// newHandler serves embedded spike pages, then vendored libraries and the
// renderer copy from disk, then the Wails runtime/default assets.
func newHandler(embeddedRoot fs.FS, assetsDir string) http.Handler {
	disk := os.DirFS(assetsDir)
	// The bundled server also serves /wails/runtime.js but insists on an
	// index.html in its FS, so it only gets /wails/ requests.
	wailsRuntime := application.BundledAssetFileServer(embeddedRoot)
	spikePages := http.FileServerFS(embeddedRoot)
	files := http.FileServerFS(disk)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/vendor/"):
			files.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/renderer/"):
			if strings.HasSuffix(p, ".html") {
				serveRendererHTML(w, r, disk)
				return
			}
			files.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/wails/"):
			wailsRuntime.ServeHTTP(w, r)
		default:
			spikePages.ServeHTTP(w, r)
		}
	})
}

// serveRendererHTML injects the error-capturing hook as the first script so
// failures in the renderer's own scripts (Node-only APIs) are observed.
func serveRendererHTML(w http.ResponseWriter, r *http.Request, disk fs.FS) {
	b, err := fs.ReadFile(disk, strings.TrimPrefix(r.URL.Path, "/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	html := string(b)
	const hook = `<script src="/spike-hook.js"></script>`
	if i := strings.Index(strings.ToLower(html), "<head>"); i >= 0 {
		i += len("<head>")
		html = html[:i] + hook + html[i:]
	} else {
		html = hook + html
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(html))
}

// Bridge is the Go surface exposed to the webview.
type Bridge struct {
	cfg  config
	cql  *cql.Service
	rec  *probe.Recorder
	quit func()
	win  application.Window

	state
}

// Env describes the runtime to the page.
type Env struct {
	GOOS    string `json:"goos"`
	GOARCH  string `json:"goarch"`
	CQLHost string `json:"cqlHost"`
	CQLPort int    `json:"cqlPort"`
	CQLUser string `json:"cqlUser"`
	CQLKS   string `json:"cqlKeyspace"`
	HasPass bool   `json:"cqlHasPassword"`
}

// Env returns static runtime facts and the CQL target, if one was configured.
func (b *Bridge) Env() Env {
	return Env{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		CQLHost: b.cfg.cqlHost, CQLPort: b.cfg.cqlPort,
		CQLUser: b.cfg.cqlUser, CQLKS: b.cfg.cqlKS,
		HasPass: os.Getenv("SPIKE_CQL_PASSWORD") != "",
	}
}

// CQLConnect opens a session. When the configured target is used, the
// password comes from the environment, never from the page.
func (b *Bridge) CQLConnect(ctx context.Context, p cql.ConnectParams) error {
	if b.cfg.cqlHost != "" && len(p.Hosts) == 1 && p.Hosts[0] == b.cfg.cqlHost && p.Password == "" {
		p.Password = os.Getenv("SPIKE_CQL_PASSWORD")
	}
	return b.cql.Connect(ctx, p)
}

// CQLQuery runs a statement on the open session.
func (b *Bridge) CQLQuery(ctx context.Context, stmt string) (*cql.Result, error) {
	return b.cql.Query(ctx, stmt)
}

// SetContentProtection is the Wails counterpart of Electron's
// BrowserWindow.setContentProtection (no-op on Linux in v3.1.0).
func (b *Bridge) SetContentProtection(on bool) {
	if b.win != nil {
		b.win.SetContentProtection(on)
	}
}

// CQLClose closes the open session.
func (b *Bridge) CQLClose() { b.cql.Close() }

// Report stores the page's results and ends the run after the hold period.
func (b *Bridge) Report(raw string) (probe.Summary, error) {
	sum, err := b.rec.Save(raw)
	if err != nil {
		return sum, err
	}
	b.setReported(sum)
	if b.cfg.results != "" && b.quit != nil {
		time.AfterFunc(b.cfg.hold+200*time.Millisecond, b.quit)
	}
	return sum, nil
}
