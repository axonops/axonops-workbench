package transform

import (
	"context"
	"strings"
)

// Difference types, as the renderer reads them.
const (
	DiffChange = "CHANGE"
	DiffAdd    = "ADD"
)

// Difference is one entry of the result of DetectDifferences. Number is the
// 0-based line index.
type Difference struct {
	Number  int    `json:"number"`
	Content string `json:"content"`
	Type    string `json:"type"`
}

// isJSSpace reports whether r is white space or a line terminator for
// JavaScript's \s and String.prototype.trim. It is not unicode.IsSpace
// (U+0085 is Go-only, U+FEFF is JS-only).
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

func stripJSSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if isJSSpace(r) {
			return -1
		}
		return r
	}, s)
}

func trimJSSpace(s string) string { return strings.TrimFunc(s, isJSSpace) }

// DetectDifferences compares two texts line by line, position by position, as
// the Electron window did for the cqlsh metadata check:
//
//   - lines are split on "\n" only;
//   - line i of oldText differs from line i of newText when they differ after
//     all white space is removed from both; the entry is a CHANGE with the
//     white-space-free old line as content. Old lines past the end of newText
//     produce nothing;
//   - when newText has more lines, each extra line is an ADD with the line's
//     trimmed text;
//   - the result lists all CHANGEs, then all ADDs, and is never nil.
//
// The Electron code asked diffSentences for the first part of the diff of two
// white-space-free lines. Such a line is a single token, so that part is an
// addition or removal exactly when the lines differ.
func (m *Manager) DetectDifferences(ctx context.Context, oldText, newText string) ([]Difference, error) {
	if len(oldText) > m.limits.MaxTextBytes || len(newText) > m.limits.MaxTextBytes {
		return nil, ErrTooLarge
	}
	if strings.Count(oldText, "\n") >= m.limits.MaxLines || strings.Count(newText, "\n") >= m.limits.MaxLines {
		return nil, ErrTooLarge
	}
	return run(ctx, m, func(ctx context.Context) ([]Difference, error) {
		oldLines := strings.Split(oldText, "\n")
		newLines := strings.Split(newText, "\n")
		out := []Difference{}
		for i := 0; i < len(oldLines) && i < len(newLines); i++ {
			if i&0x3ff == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			o := stripJSSpace(oldLines[i])
			if o != stripJSSpace(newLines[i]) {
				out = append(out, Difference{Number: i, Content: trimJSSpace(o), Type: DiffChange})
			}
		}
		for i := len(oldLines); i < len(newLines); i++ {
			if i&0x3ff == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			out = append(out, Difference{Number: i, Content: trimJSSpace(newLines[i]), Type: DiffAdd})
		}
		return out, nil
	})
}
