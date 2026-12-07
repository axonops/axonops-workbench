package main

import (
	"errors"
	"strings"
	"unicode"
)

// devToolsProblem is non-nil for a build that must not have the web
// inspector but would. Wails turns the inspector on in debug mode, and every
// build without -tags production is in debug mode, whatever the window
// options say; only a dev build may run like that.
func devToolsProblem(dev, wailsDebug bool) error {
	if !dev && wailsDebug {
		return errors.New("this build has the Wails debug mode on, which opens the web inspector: build with -tags production")
	}
	return nil
}

// sanitizeLog makes text from a page safe for a log line: control characters
// (line breaks included, which would forge a second line) become spaces and
// the length is capped.
func sanitizeLog(s string) string {
	const max = 500
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == max {
			b.WriteString("...")
			break
		}
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
