package chanscan

import "strings"

// commentMask reports, for every byte offset, whether it lies in a comment.
// It is a small JavaScript lexer: strings, template literals (including
// nested ${} expressions) and regular expression literals are skipped so a
// "//" inside them does not start a comment.
func commentMask(src string) []bool {
	mask := make([]bool, len(src)+1)
	lex(src, func(kind byte, from, to int) {
		if kind == 'c' {
			for i := from; i < to; i++ {
				mask[i] = true
			}
		}
	})
	return mask
}

// lex walks src and reports comments ('c'). Other tokens are consumed
// silently. Only the properties the scanner needs are tracked.
func lex(src string, tok func(kind byte, from, to int)) {
	n := len(src)
	var prev byte // last significant byte outside comments, for regex detection
	// tmplDepth holds, for each open template literal, the brace depth at
	// which its current ${} expression started.
	var tmpl []int
	depth := 0
	for i := 0; i < n; {
		c := src[i]
		switch {
		case c == '/' && i+1 < n && src[i+1] == '/':
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				j = n - i
			}
			tok('c', i, i+j)
			i += j
		case c == '/' && i+1 < n && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			end := n
			if j >= 0 {
				end = i + 2 + j + 2
			}
			tok('c', i, end)
			i = end
		case c == '\'' || c == '"':
			i = skipString(src, i, c)
			prev = c
		case c == '`':
			i = skipTemplate(src, i+1, &tmpl, &depth)
			prev = c
		case c == '/' && regexAllowed(prev):
			i = skipRegex(src, i)
			prev = '/'
		case c == '{':
			depth++
			prev = c
			i++
		case c == '}':
			if len(tmpl) > 0 && tmpl[len(tmpl)-1] == depth {
				tmpl = tmpl[:len(tmpl)-1]
				i = skipTemplate(src, i+1, &tmpl, &depth)
				prev = '`'
				continue
			}
			depth--
			prev = c
			i++
		default:
			if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				prev = c
			}
			i++
		}
	}
}

func regexAllowed(prev byte) bool {
	switch prev {
	case 0, '(', ',', '=', ':', '[', '!', '&', '|', '?', '{', '}', ';', '+', '-', '*', '%', '<', '>', '~', '^':
		return true
	}
	return false
}

func skipString(src string, i int, q byte) int {
	for i++; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case q:
			return i + 1
		case '\n':
			return i // unterminated; do not run away
		}
	}
	return len(src)
}

// skipTemplate consumes template text from i (just after the opening
// backtick, or after the } that closed a ${}). It stops after the closing
// backtick, or just after a "${" (recording the brace depth to resume at).
func skipTemplate(src string, i int, tmpl *[]int, depth *int) int {
	for ; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case '`':
			return i + 1
		case '$':
			if i+1 < len(src) && src[i+1] == '{' {
				*depth++
				*tmpl = append(*tmpl, *depth)
				return i + 2
			}
		}
	}
	return len(src)
}

func skipRegex(src string, i int) int {
	inClass := false
	for i++; i < len(src); i++ {
		switch src[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				return i + 1
			}
		case '\n':
			return i
		}
	}
	return len(src)
}

// splitArgs returns the top-level, comma separated arguments of the call
// whose "(" is at open. Strings, templates, regexes, brackets and comments
// are respected. Nothing is returned for an empty argument list.
func splitArgs(src string, open int) []string {
	var args []string
	level := 0
	start := open + 1
	var prev byte = '('
	var tmpl []int
	depth := 0
	flush := func(end int) {
		a := strings.TrimSpace(stripComments(src[start:end]))
		if a != "" {
			args = append(args, a)
		}
	}
	for i := open + 1; i < len(src); {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				return args
			}
			i += j
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				return args
			}
			i += 2 + j + 2
		case c == '\'' || c == '"':
			i = skipString(src, i, c)
			prev = c
		case c == '`':
			i = skipTemplate(src, i+1, &tmpl, &depth)
			prev = c
		case c == '/' && regexAllowed(prev):
			i = skipRegex(src, i)
			prev = '/'
		case c == '(' || c == '[' || c == '{':
			level++
			if c == '{' {
				depth++
			}
			prev = c
			i++
		case c == '}' && len(tmpl) > 0 && tmpl[len(tmpl)-1] == depth:
			tmpl = tmpl[:len(tmpl)-1]
			depth--
			i = skipTemplate(src, i+1, &tmpl, &depth)
			prev = '`'
		case c == ')' || c == ']' || c == '}':
			if c == '}' {
				depth--
			}
			if level == 0 {
				flush(i)
				return args
			}
			level--
			prev = c
			i++
		case c == ',' && level == 0:
			flush(i)
			start = i + 1
			prev = c
			i++
		default:
			if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				prev = c
			}
			i++
		}
	}
	return args
}

// stripComments removes comments from a short snippet.
func stripComments(s string) string {
	if !strings.Contains(s, "//") && !strings.Contains(s, "/*") {
		return s
	}
	mask := commentMask(s)
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if !mask[i] {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
