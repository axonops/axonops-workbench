package cqlai

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// The CSV of COPY: encoding/csv's rules (a field in quotes may hold the
// delimiter and line breaks, a quote inside is doubled) with the delimiter,
// quote and escape characters cqlsh lets the user choose, which encoding/csv
// cannot, and a byte cap on one record, which it does not have: a quote that
// is never closed would otherwise read the whole file into one field.

var (
	errCSVRecordTooLong = errors.New("record too long")
	errCSVMalformed     = errors.New("malformed row")
)

type csvReader struct {
	br        *bufio.Reader
	comma     rune
	quote     rune
	escape    rune
	maxRecord int
	line      int // line of the file the next record starts on, from 1
	size      int // bytes of the record being read
	err       error
	// lastQuoted is whether the first field of the last record was in quotes.
	lastQuoted bool
}

func newCSVReader(r io.Reader, comma, quote, escape rune, maxRecord int) *csvReader {
	return &csvReader{br: bufio.NewReaderSize(r, 64<<10), comma: comma, quote: quote, escape: escape, maxRecord: maxRecord, line: 1}
}

func (r *csvReader) readRune() (rune, error) {
	c, n, err := r.br.ReadRune()
	if err != nil {
		return 0, err
	}
	if c == utf8.RuneError && n == 1 {
		return 0, errCSVMalformed
	}
	if r.size += n; r.size > r.maxRecord {
		return 0, errCSVRecordTooLong
	}
	return c, nil
}

// next reads one record, and the line it started on. It returns io.EOF at the
// end of the file. After errCSVMalformed the reader has moved on to the next
// line, so the caller may go on; any other error ends the file.
func (r *csvReader) next() (fields []string, line int, err error) {
	if r.err != nil {
		return nil, r.line, r.err
	}
	for {
		r.size = 0
		line = r.line
		fields, err = r.record()
		if err == nil && len(fields) == 1 && fields[0] == "" && !r.lastQuoted {
			continue // a blank line
		}
		break
	}
	if err != nil && err != errCSVMalformed {
		r.err = err
	}
	return fields, line, err
}

// record reads the fields of one record. An empty quoted field is a value, a
// blank line is not (lastQuoted tells them apart).
func (r *csvReader) record() ([]string, error) {
	var fields []string
	r.lastQuoted = false
	for {
		f, quoted, end, err := r.field(len(fields) == 0)
		if err != nil {
			if err == errCSVMalformed {
				r.skipLine()
			}
			return nil, err
		}
		fields = append(fields, f)
		if len(fields) == 1 {
			r.lastQuoted = quoted
		}
		if end {
			return fields, nil
		}
	}
}

// skipLine goes on to the start of the next line, so one bad row costs one row.
func (r *csvReader) skipLine() {
	for {
		c, _, err := r.br.ReadRune()
		if err != nil {
			return
		}
		if c == '\n' {
			r.line++
			return
		}
	}
}

// field reads one field; end is set when it ended the record.
func (r *csvReader) field(first bool) (s string, quoted, end bool, err error) {
	c, err := r.readRune()
	if err != nil {
		if err == io.EOF {
			if first {
				return "", false, true, io.EOF
			}
			return "", false, true, nil // a delimiter ended the file
		}
		return "", false, false, err
	}
	if c == r.quote {
		return r.quotedField()
	}
	var b strings.Builder
	for {
		switch {
		case c == r.comma:
			return b.String(), false, false, nil
		case c == '\n':
			r.line++
			return strings.TrimSuffix(b.String(), "\r"), false, true, nil
		}
		b.WriteRune(c)
		c, err = r.readRune()
		if err == io.EOF {
			return strings.TrimSuffix(b.String(), "\r"), false, true, nil
		}
		if err != nil {
			return "", false, false, err
		}
	}
}

func (r *csvReader) quotedField() (string, bool, bool, error) {
	var b strings.Builder
	for {
		c, err := r.readRune()
		if err == io.EOF {
			return "", true, false, errCSVMalformed // never closed
		}
		if err != nil {
			return "", true, false, err
		}
		switch {
		case c == r.escape && c != r.quote:
			n, err := r.readRune()
			if err != nil {
				if err == io.EOF {
					return "", true, false, errCSVMalformed
				}
				return "", true, false, err
			}
			if n == r.quote || n == r.escape {
				b.WriteRune(n)
			} else {
				b.WriteRune(c)
				b.WriteRune(n)
				if n == '\n' {
					r.line++
				}
			}
		case c == r.quote:
			n, err := r.readRune()
			if err == io.EOF {
				return b.String(), true, true, nil
			}
			if err != nil {
				return "", true, false, err
			}
			switch {
			case n == r.quote:
				b.WriteRune(r.quote)
			case n == r.comma:
				return b.String(), true, false, nil
			case n == '\n':
				r.line++
				return b.String(), true, true, nil
			case n == '\r':
				if m, perr := r.br.Peek(1); perr == nil && m[0] == '\n' {
					_, _ = r.br.ReadByte()
					r.line++
					return b.String(), true, true, nil
				}
				return "", true, false, errCSVMalformed
			default:
				return "", true, false, errCSVMalformed
			}
		default:
			if c == '\n' {
				r.line++
			}
			b.WriteRune(c)
		}
	}
}

// csvWriter writes records with the same rules. A field is quoted when it holds
// the delimiter, the quote, a line break, or starts or ends with a space.
type csvWriter struct {
	buf   bytes.Buffer
	comma rune
	quote rune
}

func (w *csvWriter) record(fields []string) {
	for i, f := range fields {
		if i > 0 {
			w.buf.WriteRune(w.comma)
		}
		if w.needsQuote(f) {
			w.buf.WriteRune(w.quote)
			for _, c := range f {
				if c == w.quote {
					w.buf.WriteRune(w.quote)
				}
				w.buf.WriteRune(c)
			}
			w.buf.WriteRune(w.quote)
		} else {
			w.buf.WriteString(f)
		}
	}
	w.buf.WriteByte('\n')
}

func (w *csvWriter) needsQuote(f string) bool {
	if f == "" {
		return false
	}
	if strings.ContainsAny(f, "\r\n") || strings.ContainsRune(f, w.comma) || strings.ContainsRune(f, w.quote) {
		return true
	}
	return f[0] == ' ' || f[len(f)-1] == ' ' || f[0] == '\t'
}
