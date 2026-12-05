package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/services/vault"
)

// shimFS holds the two scripts injected into every renderer page. They are
// the only code of the compatibility layer that runs in the webview.
//
//go:embed shim/*.js
var shimFS embed.FS

// bundlesFS holds the esbuild bundles of the pages (make bundle writes them to
// bundles/). A page with a bundle runs it in place of its own script tags and
// does not get the node-compat shim; a page without one, or a build made
// before the bundles were, keeps the transitional loader.
//
//go:embed all:bundles
var bundlesFS embed.FS

// bundledPages maps a page to its bundle and to the script tag the bundle
// replaces. The Electron build keeps using the tag.
var bundledPages = map[string]struct{ bundle, tag string }{
	"renderer/views/intro.html": {"intro.js", `<script src="../js/intro.js"></script>`},
	"renderer/views/index.html": {"main.js", `<script src="../js/init.js"></script>`},
}

// Virtual layout. The renderer finds its files by walking up from its page
// (Path.join(__dirname, '..', 'js', ...)), so the handler serves the source
// tree under the same names it has on disk.
//
//	/renderer/...              the windows' pages, scripts and styles
//	/custom_modules/renderer/  renderer modules
//	/custom_modules/main/consts.js ... listed in sharedModules
//	/localization/...          the language files
//	/node_modules/...          packages, read only
//	/package.json              the app's name and version
//	/wails/...                 the Wails runtime
//	/shim/...                  the two injected scripts
//	/bundles/<page>.js         the page's bundle, when the build has one
var (
	servedDirs = []string{"renderer", "custom_modules/renderer", "localization", "node_modules"}

	// sharedModules are files of the main process's tree that the renderer
	// also loads. Anything else under custom_modules/main stays unserved.
	sharedModules = []string{"custom_modules/main/consts.js"}

	servedFiles = []string{"package.json"}

	// listable are the folders of application code and resources the renderer
	// lists to find the files to load (libs.js loads every custom module,
	// init.js every events file, localization.js every language). Nothing else
	// can be listed.
	listable = []string{"custom_modules/renderer", "renderer/js/events", "localization"}
)

// pageHead is put right after <head> of every page, before any page script.
const pageHead = `<script src="/shim/ipc-shim.js"></script><script src="/shim/node-compat.js"></script>` + pageHeadExtra

// bundledHead is the head of a page that runs from its bundle: no loader.
const bundledHead = `<script src="/shim/ipc-shim.js"></script>` + pageHeadExtra

// newAssetHandler serves the renderer from root (the source tree). Every
// response, errors included, carries the security headers.
func newAssetHandler(root string, shimSrc fs.FS, fqn string) http.Handler {
	return newAssetHandlerFor(root, shimSrc, fqn, nil)
}

// newAssetHandlerFor is newAssetHandler with the frame sources of the pages.
func newAssetHandlerFor(root string, shimSrc fs.FS, fqn string, frames *frameSources) http.Handler {
	bundles, err := fs.Sub(bundlesFS, "bundles")
	if err != nil {
		bundles = nil
	}
	return newAssetHandlerFrames(root, shimSrc, fqn, bundles, frames)
}

// newAssetHandlerWith is newAssetHandler with the bundles given (nil: none).
func newAssetHandlerWith(root string, shimSrc fs.FS, fqn string, bundles fs.FS) http.Handler {
	return newAssetHandlerFrames(root, shimSrc, fqn, bundles, nil)
}

// newAssetHandlerFrames is newAssetHandlerWith for an app that lets its pages
// frame the origins in frames.
func newAssetHandlerFrames(root string, shimSrc fs.FS, fqn string, bundles fs.FS, frames *frameSources) http.Handler {
	return withFrameSources(assetHandler(root, shimSrc, fqn, bundles), frames)
}

// assetSrc is where the renderer files are read from: a folder on disk in a
// dev build (root set; links are resolved and must not lead out of the served
// folders) or the tree embedded in the binary (root empty; an embedded tree
// has no links).
type assetSrc struct {
	fsys fs.FS
	root string
}

// dirSrc reads from a folder of the source tree.
func dirSrc(root string) assetSrc { return assetSrc{fsys: os.DirFS(root), root: root} }

// embedSrc reads from a tree embedded in the binary.
func embedSrc(fsys fs.FS) assetSrc { return assetSrc{fsys: fsys} }

func (s assetSrc) inside(rel string) bool {
	if s.root == "" {
		return true
	}
	return insideRoot(s.root, rel)
}

// newAssetHandlerSrc is newAssetHandlerFor over an assetSrc, with the bundles
// embedded in the binary.
func newAssetHandlerSrc(src assetSrc, shimSrc fs.FS, fqn string, frames *frameSources) http.Handler {
	bundles, err := fs.Sub(bundlesFS, "bundles")
	if err != nil {
		bundles = nil
	}
	return withFrameSources(assetHandlerSrc(src, shimSrc, fqn, bundles), frames)
}

func assetHandler(root string, shimSrc fs.FS, fqn string, bundles fs.FS) http.Handler {
	if root == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "the renderer is not embedded in this build; run a -tags dev build", http.StatusServiceUnavailable)
		})
	}
	return assetHandlerSrc(dirSrc(root), shimSrc, fqn, bundles)
}

func assetHandlerSrc(src assetSrc, shimSrc fs.FS, fqn string, bundles fs.FS) http.Handler {
	runtimeJS := application.BundledAssetFileServer(shimSrc)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := path.Clean("/" + r.URL.Path)
		switch {
		case strings.HasPrefix(p, "/wails/"):
			runtimeJS.ServeHTTP(w, r)
		case strings.HasPrefix(p, "/__ls/"):
			serveListing(w, r, src, strings.TrimPrefix(p, "/__ls/"))
		case strings.HasPrefix(p, "/shim/"):
			serveShim(w, r, shimSrc, strings.TrimPrefix(p, "/"), fqn)
		case strings.HasPrefix(p, "/bundles/"):
			serveBundle(w, r, bundles, strings.TrimPrefix(p, "/bundles/"))
		case allowed(p):
			serveSource(w, r, src, strings.TrimPrefix(p, "/"), bundles)
		default:
			http.NotFound(w, r)
		}
	})
}

// allowed says whether the virtual path may be read from the source tree.
func allowed(p string) bool {
	rel := strings.TrimPrefix(p, "/")
	for _, f := range servedFiles {
		if rel == f {
			return true
		}
	}
	for _, f := range sharedModules {
		if rel == f {
			return true
		}
	}
	for _, d := range servedDirs {
		if strings.HasPrefix(rel, d+"/") {
			return !hasDotSegment(rel)
		}
	}
	return false
}

func hasDotSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// serveListing answers with the names of the files in one of the listable
// folders, as a JSON array.
func serveListing(w http.ResponseWriter, r *http.Request, src assetSrc, rel string) {
	ok := false
	for _, d := range listable {
		ok = ok || rel == d
	}
	if !ok || !src.inside(rel) {
		http.NotFound(w, r)
		return
	}
	entries, err := fs.ReadDir(src.fsys, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(names)
}

func serveShim(w http.ResponseWriter, r *http.Request, shimSrc fs.FS, name, fqn string) {
	b, err := fs.ReadFile(shimSrc, name)
	if extra, ok := extraShims[name]; ok {
		b, err = []byte(extra), nil
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// The one value the scripts need from Go: the bound service's name.
	b = []byte(strings.NewReplacer(
		"__IPC_SERVICE__", fqn,
		"__GOOS__", runtime.GOOS,
		"__GOARCH__", runtime.GOARCH,
		"__PROBE__", strconv.FormatBool(probeBuild),
		"__PAGE_ENV__", pageEnv(os.Getenv),
	).Replace(string(b)))
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

// serveBundle answers one of the page bundles: a file name only, ending in .js.
func serveBundle(w http.ResponseWriter, r *http.Request, bundles fs.FS, name string) {
	if bundles == nil || name == "" || strings.ContainsAny(name, "/\\") || path.Ext(name) != ".js" || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(bundles, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func serveSource(w http.ResponseWriter, r *http.Request, src assetSrc, rel string, bundles fs.FS) {
	// A link inside the tree must not lead out of it.
	if !src.inside(rel) {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(src.fsys, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", contentType(rel))
	if strings.HasSuffix(rel, ".html") && strings.HasPrefix(rel, "renderer/views/") {
		if page, ok := bundledPage(rel, b, bundles, nonceFrom(r.Context())); ok {
			b = page
		} else {
			b = injectHead(b)
		}
	}
	_, _ = w.Write(b)
}

// insideRoot reports whether the file stays inside the served folder it is
// under, links resolved. The served folders themselves (renderer,
// node_modules, ...) may be links set up by whoever lays out the tree, so a
// link inside one of them cannot lead out of it.
func insideRoot(root, rel string) bool {
	top := rel
	if i := strings.IndexByte(rel, '/'); i >= 0 {
		top = rel[:i]
		if top == "custom_modules" { // custom_modules/renderer, custom_modules/main/consts.js
			if j := strings.IndexByte(rel[i+1:], '/'); j >= 0 {
				top = rel[:i+1+j]
			}
		}
	}
	realTop, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(top)))
	if err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	if real == realTop {
		return true
	}
	r, err := filepath.Rel(realTop, real)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// bundledPage turns a page that has a bundle into one that runs it: the
// page's script tag becomes the bundle's and only the IPC shim is injected.
// It reports false, and the page is served as before, when the build has no
// bundle for it or the page no longer has the tag.
func bundledPage(rel string, page []byte, bundles fs.FS, nonce string) ([]byte, bool) {
	bp, ok := bundledPages[rel]
	if !ok || bundles == nil {
		return nil, false
	}
	if _, err := fs.Stat(bundles, bp.bundle); err != nil {
		return nil, false
	}
	s := string(page)
	if strings.Count(s, bp.tag) != 1 {
		return nil, false
	}
	s = strings.Replace(s, bp.tag, `<script src="/bundles/`+bp.bundle+`"></script>`, 1)
	head := bundledHead
	if nonce != "" {
		// The bundle evaluates the page's script files as inline elements that
		// carry this nonce (renderer/bundle/runtime.js reads it from here).
		head = `<meta name="csp-nonce" content="` + nonce + `">` + head
	}
	return []byte(withHead(s, head)), true
}

func injectHead(page []byte) []byte {
	return []byte(withHead(string(page), pageHead))
}

func withHead(s, head string) string {
	if i := strings.Index(strings.ToLower(s), "<head>"); i >= 0 {
		i += len("<head>")
		return s[:i] + head + s[i:]
	}
	return head + s
}

func contentType(rel string) string {
	switch path.Ext(rel) {
	case ".js", ".mjs", ".cjs":
		return "text/javascript; charset=utf-8"
	case ".json":
		return "application/json"
	}
	if t := mime.TypeByExtension(path.Ext(rel)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// pageEnv is the part of the environment the page may read as process.env: the
// Vault or OpenBao address that the connection dialog suggests, as a JSON
// object. A value that is not an address the Vault client would use is left
// out, so nothing else of the environment, and nothing odd, reaches the page.
func pageEnv(get func(string) string) string {
	env := map[string]string{}
	for _, name := range []string{"BAO_ADDR", "VAULT_ADDR"} {
		if v := strings.TrimSpace(get(name)); v != "" && vault.ValidAddr(v) {
			env[name] = v
		}
	}
	b, err := json.Marshal(env)
	if err != nil {
		return "{}"
	}
	return string(b)
}
