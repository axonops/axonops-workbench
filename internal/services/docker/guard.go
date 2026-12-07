package docker

import (
	"os"
	"path/filepath"
	"strings"
)

// guard decides which folders and files must not be run from: anything inside
// a folder of the files service. The webview can write in those, through the
// files service, so running a program from there would run code the webview
// wrote.
type guard struct {
	goos  string
	roots []string // clean, as given and with links resolved
}

// rootGuard builds the guard from the roots as they are now (roots can be
// added later).
func (m *Manager) rootGuard() guard {
	return newGuard(m.goos, m.files.RootDirs())
}

func newGuard(goos string, roots []string) guard {
	g := guard{goos: goos}
	for _, r := range roots {
		if r == "" {
			continue
		}
		r = filepath.Clean(r)
		g.roots = append(g.roots, r)
		if real, ok := realPath(r); ok && real != r {
			g.roots = append(g.roots, real)
		}
	}
	return g
}

// denies reports whether p, once its links are resolved, is a root or inside
// one. A path that cannot be resolved is denied.
func (g guard) denies(p string) bool {
	real, ok := realPath(p)
	if !ok {
		return true
	}
	for _, r := range g.roots {
		if within(g.goos, r, real) || within(g.goos, r, filepath.Clean(p)) {
			return true
		}
	}
	return false
}

// InsideRoots reports whether dir, once its links are resolved, is inside one
// of the root folders (or cannot be resolved at all). goos selects case-insensitive
// comparison (Windows and macOS). The shell uses it to refuse such a folder
// in the settings of the containers tool; the manager checks again when it
// looks for the tool.
func InsideRoots(goos string, roots []string, dir string) bool {
	return newGuard(goos, roots).denies(dir)
}

// realPath resolves links. When the path does not exist yet, its deepest
// existing parent is resolved and the rest appended, so a root that is
// created on first write still counts.
func realPath(p string) (string, bool) {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func foldCase(goos, s string) string {
	if goos == "windows" || goos == "darwin" {
		return strings.ToLower(s)
	}
	return s
}

// within reports whether p is root or below it, on a separator boundary.
func within(goos, root, p string) bool {
	r, d := foldCase(goos, filepath.Clean(root)), foldCase(goos, filepath.Clean(p))
	if d == r {
		return true
	}
	if !strings.HasSuffix(r, string(os.PathSeparator)) {
		r += string(os.PathSeparator)
	}
	return strings.HasPrefix(d, r)
}
