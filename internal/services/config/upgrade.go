package config

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Upgrade adds the settings that defaults has and the config file lacks, so a
// file made by an earlier release gets the keys a newer release introduced.
// Every value, comment, blank line and the order of what is already there
// stay as they are: a missing key is added after the last key of its section
// with its default, and a missing section is added at the end. Nothing is
// removed (Electron's merge rebuilt the file from the new layout and dropped
// keys it no longer knew; keeping them costs nothing and loses nothing on a
// downgrade). The file is written only when something was added, through a
// temporary file in the same folder and a rename, with mode 0600. It returns
// the number of keys added. A file that does not parse is left untouched and
// the error says so. defaults must come from Go code and must parse.
func (s *Store) Upgrade(ctx context.Context, defaults []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	def, err := Parse(string(defaults))
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := upgradeFile(s.path, def)
	switch {
	case err != nil:
		s.logf(ctx, "error", "Error in process configuration. Details: "+err.Error())
	case n > 0:
		s.logf(ctx, "process", fmt.Sprintf("Add %d new default settings to the app's configuration file 'app-config.cfg'", n))
	}
	return n, err
}

func upgradeFile(path string, def *File) (int, error) {
	fh, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("read config: %w", bare(err))
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxFileBytes+1))
	fh.Close()
	if err != nil {
		return 0, fmt.Errorf("read config: %w", bare(err))
	}
	if len(data) > maxFileBytes {
		return 0, fmt.Errorf("%w: file is too large", ErrParse)
	}
	if !utf8.Valid(data) {
		return 0, fmt.Errorf("%w: file is not text", ErrParse)
	}
	text, n, err := addMissing(string(data), def)
	if err != nil || n == 0 {
		return 0, err
	}
	if err := writeText(path, text, defaultFileMod); err != nil {
		return 0, err
	}
	return n, nil
}

// physLine is a line with its terminator, for rewriting the text in place.
type physLine struct{ body, eol string }

func physicalLines(s string) []physLine {
	var out []physLine
	start := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\r':
			end := i + w
			if end < len(s) && s[end] == '\n' {
				end++
			}
			out = append(out, physLine{s[start:i], s[i:end]})
			i, start = end, end
			continue
		case '\n', '\u0085', ' ', ' ':
			out = append(out, physLine{s[start:i], s[i : i+w]})
			start = i + w
		}
		i += w
	}
	if start < len(s) {
		out = append(out, physLine{s[start:], ""})
	}
	return out
}

// addMissing returns text with the keys of def that its own parse lacks. A
// text that does not parse is an error.
func addMissing(text string, def *File) (string, int, error) {
	have, err := Parse(text)
	if err != nil {
		return "", 0, err
	}
	// What to add, by section in the defaults' order.
	type add struct {
		sec  string
		keys []string
	}
	var adds []add
	total := 0
	for _, ds := range def.sections {
		a := add{sec: ds.name}
		for _, k := range ds.keys {
			if _, ok := have.Raw(ds.name, k); !ok {
				a.keys = append(a.keys, k)
			}
		}
		if len(a.keys) > 0 {
			adds = append(adds, a)
			total += len(a.keys)
		}
	}
	if total == 0 {
		return text, 0, nil
	}

	lines := physicalLines(text)
	eol := "\n"
	for _, l := range lines {
		if l.eol != "" {
			eol = l.eol
			break
		}
	}
	// The effective copy of a section is its last (a later one replaces an
	// earlier one): remember where its header and its last key are.
	type span struct{ header, last int }
	spans := map[string]*span{}
	var cur *span
	for i, l := range lines {
		trimmed := strings.TrimLeftFunc(l.body, isJSSpace)
		if l.body == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if name, ok := sectionHeader(trimmed); ok {
			cur = &span{header: i, last: i}
			spans[name] = cur
			continue
		}
		if cur != nil {
			cur.last = i
		}
	}

	after := map[int][]string{} // line index -> lines to put after it
	var tail []string
	for _, a := range adds {
		var added []string
		for _, k := range a.keys {
			v, _ := def.Raw(a.sec, k)
			added = append(added, k+"="+v)
		}
		if sp, ok := spans[a.sec]; ok {
			after[sp.last] = append(after[sp.last], added...)
			continue
		}
		tail = append(tail, "["+a.sec+"]")
		tail = append(tail, added...)
		tail = append(tail, "")
	}

	var b strings.Builder
	for i, l := range lines {
		b.WriteString(l.body)
		extra := after[i]
		if l.eol == "" && (len(extra) > 0 || (i == len(lines)-1 && len(tail) > 0)) {
			b.WriteString(eol)
		} else {
			b.WriteString(l.eol)
		}
		for _, e := range extra {
			b.WriteString(e + eol)
		}
	}
	if len(tail) > 0 {
		// One blank line before a new section, unless the text ends in one or is empty.
		if n := len(lines); n > 0 && strings.TrimFunc(lines[n-1].body, isJSSpace) != "" {
			b.WriteString(eol)
		}
		for _, t := range tail {
			b.WriteString(t + eol)
		}
	}
	return b.String(), total, nil
}
