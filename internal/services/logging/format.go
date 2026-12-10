package logging

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// formatTimestamp reproduces the Electron formatter, quirks included: the
// date part is UTC while the time part is in loc, and milliseconds are not
// zero-padded. dayFirst selects `DD-MM-YYYY` (log lines) over `YYYY-MM-DD`
// (session file names).
func formatTimestamp(t time.Time, loc *time.Location, dayFirst bool) string {
	u := t.UTC()
	l := t.In(loc)
	var date string
	if dayFirst {
		date = fmt.Sprintf("%02d-%02d-%d", u.Day(), int(u.Month()), u.Year())
	} else {
		date = fmt.Sprintf("%d-%02d-%02d", u.Year(), int(u.Month()), u.Day())
	}
	return fmt.Sprintf("%s %02d:%02d:%02d.%d", date, l.Hour(), l.Minute(), l.Second(), l.Nanosecond()/int(time.Millisecond))
}

var (
	illegalRe         = regexp.MustCompile(`[/?<>\\:*|"]`)
	controlRe         = regexp.MustCompile("[\u0000-\u001f\u0080-\u009f]")
	reservedRe        = regexp.MustCompile(`^\.+$`)
	windowsReservedRe = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)
	windowsTrailingRe = regexp.MustCompile(`[. ]+$`)
)

const maxNameBytes = 255

// truncateName cuts s to at most n bytes without splitting a rune.
func truncateName(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// sanitizeFilename follows the sanitize-filename npm package: strip
// characters illegal on any common filesystem, then truncate to 255 bytes.
func sanitizeFilename(name string) string {
	s := illegalRe.ReplaceAllString(name, "")
	s = controlRe.ReplaceAllString(s, "")
	s = reservedRe.ReplaceAllString(s, "")
	s = windowsReservedRe.ReplaceAllString(s, "")
	s = windowsTrailingRe.ReplaceAllString(s, "")
	return truncateName(s, maxNameBytes)
}

var spaceRuns = regexp.MustCompile(`\s+`)

// sessionFileName builds "<stamp>-<id>[-n].log". The stem is shortened, never
// the suffix, so the name keeps its .log extension at the 255-byte limit.
func sessionFileName(date time.Time, loc *time.Location, id string, attempt int) string {
	const ext = ".log"
	suffix := ""
	if attempt > 0 {
		suffix = fmt.Sprintf("-%d", attempt)
	}
	stamp := spaceRuns.ReplaceAllString(formatTimestamp(date, loc, false), "_")
	stem := sanitizeFilename(fmt.Sprintf("%s-%s", stamp, id))
	return truncateName(stem, maxNameBytes-len(ext)-len(suffix)) + suffix + ext
}

// sanitizeMessage keeps one entry on one line: CR, LF, other control
// characters and Unicode line separators are written as escapes, and the
// result is cut to maxLogBytes.
func sanitizeMessage(s string) string {
	var b strings.Builder
	b.Grow(min(len(s), maxLogBytes))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == utf8.RuneError:
			b.WriteString(`\ufffd`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.IsControl(r) || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		if b.Len() > maxLogBytes {
			break
		}
	}
	out := b.String()
	if len(out) <= maxLogBytes {
		return out
	}
	const marker = "...[truncated]"
	return truncateName(out, maxLogBytes-len(marker)) + marker
}

// bare drops the file path that *PathError and *LinkError carry, keeping the
// errno so errors.Is(err, fs.ErrNotExist) still works.
func bare(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

func formatLine(e Entry, loc *time.Location, eol string) string {
	typ := strings.ToUpper(e.Type)
	if typ == "" {
		typ = "INFO"
	}
	return fmt.Sprintf("[%s %s] %s%s", formatTimestamp(e.Date, loc, true), typ, e.Log, eol)
}
