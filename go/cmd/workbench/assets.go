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
)

// shimFS holds the two scripts injected into every renderer page. They are
// the only code of the compatibility layer that runs in the webview.
//
//go:embed shim/*.js
var shimFS embed.FS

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

// newAssetHandler serves the renderer from root (the source tree). Every
// response, errors included, carries the security headers.
func newAssetHandler(root string, shimSrc fs.FS, fqn string) http.Handler {
	return withSecurityHeaders(assetHandler(root, shimSrc, fqn))
}

func assetHandler(root string, shimSrc fs.FS, fqn string) http.Handler {
	if root == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "the renderer is not embedded in this build; run a -tags dev build", http.StatusServiceUnavailable)
		})
	}
	runtimeJS := application.BundledAssetFileServer(shimSrc)
	disk := os.DirFS(root)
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
			serveListing(w, r, root, strings.TrimPrefix(p, "/__ls/"))
		case strings.HasPrefix(p, "/shim/"):
			serveShim(w, r, shimSrc, strings.TrimPrefix(p, "/"), fqn)
		case allowed(p):
			serveSource(w, r, root, disk, strings.TrimPrefix(p, "/"))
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
func serveListing(w http.ResponseWriter, r *http.Request, root, rel string) {
	ok := false
	for _, d := range listable {
		ok = ok || rel == d
	}
	if !ok || !insideRoot(root, rel) {
		http.NotFound(w, r)
		return
	}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel)))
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
	).Replace(string(b)))
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func serveSource(w http.ResponseWriter, r *http.Request, root string, disk fs.FS, rel string) {
	// A link inside the tree must not lead out of it.
	if !insideRoot(root, rel) {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(disk, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", contentType(rel))
	if strings.HasSuffix(rel, ".html") && strings.HasPrefix(rel, "renderer/views/") {
		b = injectHead(b)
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

func injectHead(page []byte) []byte {
	s := string(page)
	if i := strings.Index(strings.ToLower(s), "<head>"); i >= 0 {
		i += len("<head>")
		return []byte(s[:i] + pageHead + s[i:])
	}
	return []byte(pageHead + s)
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
