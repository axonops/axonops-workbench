// Package chanscan lists the IPC channels the Electron sources use, by
// reading the JavaScript. It exists so the channel inventory checked in under
// ../testdata is produced by a program rather than typed in, and so a test
// can tell when the sources and the inventory drift apart.
package chanscan

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Site is one call that names (or should name) a channel.
type Site struct {
	File string `json:"file"` // slash path relative to the repo root
	Line int    `json:"line"`
	// Side is "main" for code in the Electron main process and "renderer"
	// for code that runs in a window.
	Side string `json:"side"`
	// Window is the window a renderer site runs in: main, intro,
	// background or webview. For main-process sites it is the window the
	// message goes to, or "" when the call does not name one.
	Window string `json:"window"`
	// Verb is the method called: send, invoke, on, handle, removeAllListeners
	// and so on. "push" is a webContents.send from the main process.
	Verb string `json:"verb"`
	// Channel is the channel with every ${...} replaced by "*". It is
	// "<dynamic>" when the first argument is not a string literal, and Expr
	// then holds its text.
	Channel   string `json:"channel"`
	Expr      string `json:"expr,omitempty"`
	Args      int    `json:"args"` // arguments after the channel
	Commented bool   `json:"commented,omitempty"`
}

// Dynamic is the channel of a site whose first argument is not a literal.
const Dynamic = "<dynamic>"

var (
	ipcRe  = regexp.MustCompile(`\b(IPCRenderer|IPCMain|ipcRenderer|ipcMain)\s*\.\s*(\w+)\s*\(`)
	pushRe = regexp.MustCompile(`\.\s*webContents\s*\.\s*send\s*\(`)
)

// sourceDirs are searched under the repo root, skipping vendored code.
var sourceDirs = []string{"main", "custom_modules", "renderer/js"}

// Scan reads the sources under root (the repository root) and returns every
// site in file, line order.
func Scan(root string) ([]Site, error) {
	var out []Site
	for _, d := range sourceDirs {
		base := filepath.Join(root, filepath.FromSlash(d))
		err := filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if e.Name() == "external" || e.Name() == "node_modules" || e.Name() == "dist" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".js") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			out = append(out, scanFile(filepath.ToSlash(rel), string(src))...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

func scanFile(rel, src string) []Site {
	side, window := classify(rel)
	comment := commentMask(src)
	lineAt := newLineIndex(src)
	var out []Site
	add := func(start, openParen int, verb, win string, mainCall bool) {
		s := Site{File: rel, Line: lineAt(start), Verb: verb, Side: side, Window: window}
		if mainCall {
			s.Side, s.Window = "main", ""
		}
		if verb == "push" {
			s.Window = win
		}
		args := splitArgs(src, openParen)
		if len(args) > 0 {
			s.Channel, s.Expr = channelOf(args[0])
			s.Args = len(args) - 1
		}
		s.Commented = comment[start]
		out = append(out, s)
	}
	for _, m := range ipcRe.FindAllStringSubmatchIndex(src, -1) {
		recv, verb := src[m[2]:m[3]], src[m[4]:m[5]]
		if !knownVerb(verb) {
			continue
		}
		add(m[0], m[1]-1, verb, "", recv == "IPCMain" || recv == "ipcMain")
	}
	for _, m := range pushRe.FindAllStringIndex(src, -1) {
		add(m[0], m[1]-1, "push", pushTarget(receiverBefore(src, m[0])), false)
	}
	return out
}

func knownVerb(v string) bool {
	switch v {
	case "on", "once", "handle", "handleOnce", "send", "sendSync", "invoke", "sendToHost",
		"removeAllListeners", "removeListener", "off", "addListener":
		return true
	}
	return false
}

// classify says which side a file runs on and, for a renderer file, in which
// window. Files the main process loads are "main"; a renderer file used by
// the hidden background window or the intro window is tagged by name.
func classify(rel string) (side, window string) {
	switch {
	case strings.HasPrefix(rel, "main/"), strings.HasPrefix(rel, "custom_modules/main/"):
		return "main", ""
	case rel == "renderer/js/background_processes.js":
		return "renderer", "background"
	case rel == "renderer/js/intro.js":
		return "renderer", "intro"
	case rel == "renderer/js/axonops/agent-webview.js":
		return "renderer", "webview"
	}
	return "renderer", "main"
}

var recvRe = regexp.MustCompile(`([\w.$]+)\s*$`)

// receiverBefore returns the expression before ".webContents.send(", e.g.
// "views.intro".
func receiverBefore(src string, at int) string {
	lo := at - 60
	if lo < 0 {
		lo = 0
	}
	if m := recvRe.FindStringSubmatch(src[lo:at]); m != nil {
		return m[1]
	}
	return ""
}

func pushTarget(recv string) string {
	switch {
	case strings.HasSuffix(recv, "intro"):
		return "intro"
	case strings.HasSuffix(recv, "backgroundProcesses"):
		return "background"
	case strings.HasSuffix(recv, "main"):
		return "main"
	}
	return "main" // this.window and friends: the main window in cqlsession.js
}

// channelOf turns the first argument into a channel. A plain string literal
// is the channel; a template literal has each ${...} turned into "*"; a
// "literal" + expression concatenation keeps the literal and ends in "*".
// Anything else is dynamic.
func channelOf(arg string) (channel, expr string) {
	a := strings.TrimSpace(arg)
	if len(a) >= 2 {
		q := a[0]
		if (q == '\'' || q == '"' || q == '`') && a[len(a)-1] == q && !hasUnescaped(a[1:len(a)-1], q) {
			body := a[1 : len(a)-1]
			if q == '`' {
				return templateToPattern(body), ""
			}
			return body, ""
		}
		// 'literal' + expr
		if q == '\'' || q == '"' || q == '`' {
			if i := closingQuote(a, q); i > 0 {
				rest := strings.TrimSpace(a[i+1:])
				if strings.HasPrefix(rest, "+") {
					lit := a[1:i]
					if q == '`' {
						lit = templateToPattern(lit)
					}
					return lit + "*", a
				}
			}
		}
	}
	return Dynamic, a
}

func hasUnescaped(s string, q byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == q && q != '`' {
			return true
		}
	}
	return false
}

func closingQuote(a string, q byte) int {
	for i := 1; i < len(a); i++ {
		if a[i] == '\\' {
			i++
			continue
		}
		if a[i] == q {
			return i
		}
	}
	return -1
}

func templateToPattern(body string) string {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] == '$' && i+1 < len(body) && body[i+1] == '{' {
			depth := 1
			j := i + 2
			for ; j < len(body) && depth > 0; j++ {
				switch body[j] {
				case '{':
					depth++
				case '}':
					depth--
				}
			}
			b.WriteByte('*')
			i = j - 1
			continue
		}
		b.WriteByte(body[i])
	}
	return b.String()
}

func newLineIndex(src string) func(int) int {
	var starts []int
	starts = append(starts, 0)
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return func(pos int) int {
		return sort.Search(len(starts), func(i int) bool { return starts[i] > pos })
	}
}

// Inventory is the checked-in summary of the scan.
type Inventory struct {
	// Verbs counts the IPCRenderer methods the renderer calls (commented-out
	// code excluded): this is the surface the shim must provide.
	Verbs map[string]int `json:"rendererVerbs"`
	// MaxSendArgs is the largest number of arguments after the channel in a
	// live send or invoke call: 1 means every payload is a single value.
	MaxSendArgs int `json:"maxSendArgs"`
	// Channels lists each distinct channel with the sites that use it.
	Channels []Channel `json:"channels"`
	// Dynamic lists the sites whose channel is not a literal.
	Dynamic []Site `json:"dynamicSites"`
}

// Channel is one distinct channel and where it is used.
type Channel struct {
	Name  string `json:"name"`
	Sites []Site `json:"sites"`
}

// BuildInventory scans root and groups the sites by channel.
func BuildInventory(root string) (Inventory, error) {
	sites, err := Scan(root)
	if err != nil {
		return Inventory{}, err
	}
	inv := Inventory{Verbs: map[string]int{}}
	byName := map[string][]Site{}
	for _, s := range sites {
		if s.Side == "renderer" && !s.Commented && s.Window != "" {
			inv.Verbs[s.Verb]++
			if (s.Verb == "send" || s.Verb == "invoke") && s.Args > inv.MaxSendArgs {
				inv.MaxSendArgs = s.Args
			}
		}
		if s.Channel == Dynamic {
			inv.Dynamic = append(inv.Dynamic, s)
			continue
		}
		if s.Channel == "" {
			continue // removeAllListeners() with no channel
		}
		byName[s.Channel] = append(byName[s.Channel], s)
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		inv.Channels = append(inv.Channels, Channel{Name: n, Sites: byName[n]})
	}
	return inv, nil
}
