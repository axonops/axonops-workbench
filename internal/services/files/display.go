package files

import (
	"runtime"
	"strings"
	"unicode"
)

const maxDisplayRunes = 120

// DisplayPath returns text for showing a folder the user picked, without
// handing the page the real path: "~" followed by what lies below the home
// folder, or an ellipsis and the folder's own name when it is elsewhere. It is
// for display only and is never accepted back. Characters a page could turn
// into markup, controls and bidirectional overrides are replaced, so the text
// can go into an attribute as it is. goos selects the separator and the case
// rule, so the Windows form can be tested anywhere.
func DisplayPath(goos, home, dir string) string {
	win := goos == "windows"
	fold := win || goos == "darwin"
	sep := "/"
	if win {
		sep = `\`
	}
	split := func(p string) []string {
		if win {
			p = strings.ReplaceAll(p, `\`, "/")
		}
		var out []string
		for _, c := range strings.Split(p, "/") {
			if c != "" {
				out = append(out, c)
			}
		}
		return out
	}
	d, h := split(dir), split(home)
	var out string
	switch {
	case len(h) > 0 && len(d) >= len(h) && prefixEq(d, h, fold):
		out = "~"
		if rest := d[len(h):]; len(rest) > 0 {
			out += sep + strings.Join(rest, sep)
		}
	case len(d) == 0:
		out = "…"
	default:
		out = "…" + sep + d[len(d)-1]
	}
	return cleanDisplay(out)
}

func prefixEq(d, h []string, fold bool) bool {
	for i := range h {
		if d[i] != h[i] && !(fold && strings.EqualFold(d[i], h[i])) {
			return false
		}
	}
	return true
}

// cleanDisplay keeps the text short and free of what a page could turn into
// markup.
func cleanDisplay(s string) string {
	s = strings.ToValidUTF8(s, "_")
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n++; n > maxDisplayRunes {
			b.WriteString("…")
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || strings.ContainsRune("<>\"'&`", r) {
			r = '_'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WithDisplayHome sets the folder DisplayPath shows as "~" in the display
// text of folder grants. Without it every folder is shown by its name alone.
func WithDisplayHome(home string) Option { return func(m *Manager) { m.home = home } }

func (m *Manager) display(dir string) string { return DisplayPath(runtime.GOOS, m.home, dir) }

// DisplayDir is the display text of a root's folder, for Go code that tells
// the page where a workspace is without telling it the path.
func (m *Manager) DisplayDir(name string) (string, bool) {
	dir, ok := m.RootDir(name)
	if !ok {
		return "", false
	}
	return m.display(dir), true
}
