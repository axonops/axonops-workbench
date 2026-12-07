package config

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// isJSSpace matches the JavaScript `\s` class, which is wider than
// unicode.IsSpace (it includes the BOM).
func isJSSpace(r rune) bool { return r == 0xFEFF || unicode.IsSpace(r) }

// splitLines splits on CRLF, LF, CR, NEL, LS and PS, as configparser does.
func splitLines(s string) []string {
	var lines []string
	start, afterCR := 0, false
	for i, r := range s {
		if afterCR {
			afterCR = false
			if r == '\n' {
				start = i + 1
				continue
			}
		}
		switch r {
		case '\r':
			afterCR = true
			fallthrough
		case '\n', '\u0085', '\u2028', '\u2029':
			lines = append(lines, s[start:i])
			start = i + utf8.RuneLen(r)
		}
	}
	return append(lines, s[start:])
}

// Parse reads INI text with the same rules as the Node `configparser` lib:
//   - a line is blank only if it is exactly empty (whitespace-only lines are errors)
//   - lines starting (after whitespace) with ';' or '#' are comments; no inline comments
//   - `[name]` must end the line; later duplicate sections replace earlier ones
//   - the first '=' or ':' splits key and value; the value keeps trailing whitespace
//   - values are never unquoted
//
// Errors carry the line number and the kind of defect, never the line itself:
// the text may hold values that must not reach logs or the webview.
func Parse(text string) (*File, error) {
	f := &File{}
	var cur *section
	for n, line := range splitLines(text) {
		if line == "" {
			continue
		}
		trimmed := strings.TrimLeftFunc(line, isJSSpace)
		if strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if sec, ok := sectionHeader(trimmed); ok {
			if old := f.find(sec); old != nil {
				old.keys, old.items = nil, map[string]string{}
				cur = old
			} else {
				cur = &section{name: sec, items: map[string]string{}}
				f.sections = append(f.sections, cur)
			}
			continue
		}
		if cur == nil {
			return nil, fmt.Errorf("%w: line %d: entry outside any section", ErrParse, n+1)
		}
		i := strings.IndexAny(trimmed, "=:")
		if i < 0 {
			return nil, fmt.Errorf("%w: line %d: missing key/value separator", ErrParse, n+1)
		}
		key := strings.TrimRightFunc(trimmed[:i], isJSSpace)
		cur.set(key, strings.TrimLeftFunc(trimmed[i+1:], isJSSpace))
	}
	return f, nil
}

func sectionHeader(s string) (string, bool) {
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") || len(s) < 3 {
		return "", false
	}
	body := s[1 : len(s)-1]
	if strings.Contains(body, "]") {
		return "", false
	}
	return body, true
}
