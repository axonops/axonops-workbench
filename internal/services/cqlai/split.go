package cqlai

import (
	"errors"
	"strings"
)

// The statement splitter of a CQL file. cqlai's own is not public, so this one
// follows the rules cqlsh applies to a file it SOURCEs: a statement ends at a
// semicolon that is not inside a string ('...'), a quoted name ("..."), a $$
// body or a comment (-- , // and /* */); BEGIN ... APPLY BATCH is one
// statement whatever semicolons it holds; and the shell commands cqlsh reads
// to the end of the line (TRACING, CONSISTENCY, DESCRIBE and the like) end at
// the line break as well.

var (
	// ErrTooManyStatements means a file holds more statements than allowed.
	ErrTooManyStatements = errors.New("cqlai: too many statements in the file")
	// ErrStatementTooLong means one statement is over the size cap.
	ErrStatementTooLong = errors.New("cqlai: statement too long")
)

// Statement is one statement of a file, comments removed.
type Statement struct {
	// Text is the statement without its closing semicolon.
	Text string
	// Line is the line of the file the statement starts on, from 1.
	Line int
	// Incomplete is set for what is left at the end of the file when it does
	// not end its last statement: no semicolon, or an open string, comment or
	// $$ body.
	Incomplete bool
}

// SplitLimits caps what a file may hold. Zero fields take the defaults.
type SplitLimits struct {
	MaxStatements     int
	MaxStatementBytes int
}

// DefaultSplitLimits are the caps used when a field of SplitLimits is zero.
var DefaultSplitLimits = SplitLimits{MaxStatements: 100000, MaxStatementBytes: 256 * 1024}

// lineShell are the shell commands that end at the line break or a semicolon.
var lineShell = map[string]bool{
	"TRACING": true, "CONSISTENCY": true, "SERIAL": true, "PAGING": true, "CAPTURE": true,
	"SHOW": true, "LOGIN": true, "CLEAR": true, "CLS": true, "EXPAND": true, "HELP": true,
	"SOURCE": true, "DESCRIBE": true, "DESC": true, "?": true,
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// SplitStatements splits the text of a CQL file into its statements.
func SplitStatements(src string, lim SplitLimits) ([]Statement, error) {
	if lim.MaxStatements <= 0 {
		lim.MaxStatements = DefaultSplitLimits.MaxStatements
	}
	if lim.MaxStatementBytes <= 0 {
		lim.MaxStatementBytes = DefaultSplitLimits.MaxStatementBytes
	}
	sp := &splitter{src: src, lim: lim, line: 1}
	if err := sp.run(); err != nil {
		return nil, err
	}
	return sp.out, nil
}

type splitter struct {
	src  string
	lim  SplitLimits
	out  []Statement
	cur  strings.Builder
	line int

	// started is set once the statement has a character that is not a space;
	// startLine is the line of that character.
	started   bool
	startLine int

	first    string // upper-case first word of the statement
	lastWord string
	inBatch  bool
	batchEnd bool
	nlEnds   bool // a shell command that the line break ends too
}

func (s *splitter) reset() {
	s.cur.Reset()
	s.started, s.first, s.lastWord, s.inBatch, s.batchEnd, s.nlEnds = false, "", "", false, false, false
}

func (s *splitter) flush(incomplete bool) error {
	text := strings.TrimSpace(s.cur.String())
	if text != "" {
		if len(text) > s.lim.MaxStatementBytes {
			return ErrStatementTooLong
		}
		if len(s.out) >= s.lim.MaxStatements {
			return ErrTooManyStatements
		}
		s.out = append(s.out, Statement{Text: text, Line: s.startLine, Incomplete: incomplete})
	}
	s.reset()
	return nil
}

func (s *splitter) add(t string) error {
	s.cur.WriteString(t)
	if s.cur.Len() > s.lim.MaxStatementBytes+1024 {
		return ErrStatementTooLong
	}
	return nil
}

func (s *splitter) begin() {
	if !s.started {
		s.started, s.startLine = true, s.line
	}
}

func (s *splitter) run() error {
	src := s.src
	n := len(src)
	i := 0
	for i < n {
		c := src[i]
		switch {
		case c == '\n':
			s.line++
			i++
			if s.nlEnds && s.started {
				if err := s.flush(false); err != nil {
					return err
				}
			} else if s.started {
				s.cur.WriteByte('\n')
			}
		case c == ' ' || c == '\t' || c == '\r' || c == '\f' || c == '\v':
			i++
			if s.started {
				s.cur.WriteByte(c)
			}
		case c == '-' && i+1 < n && src[i+1] == '-', c == '/' && i+1 < n && src[i+1] == '/':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				s.line += strings.Count(src[i:], "\n")
				if !s.started {
					s.begin()
					s.cur.WriteString("/*")
				}
				return s.flush(true)
			}
			body := src[i : i+2+end+2]
			s.line += strings.Count(body, "\n")
			i += len(body)
			if s.started {
				s.cur.WriteByte(' ')
			}
		case c == ';':
			i++
			if s.inBatch && !s.batchEnd {
				if err := s.add(";"); err != nil {
					return err
				}
				continue
			}
			if err := s.flush(false); err != nil {
				return err
			}
		case c == '\'' || c == '"':
			s.begin()
			j := i + 1
			closed := false
			for j < n {
				if src[j] == c {
					if j+1 < n && src[j+1] == c {
						j += 2
						continue
					}
					closed = true
					j++
					break
				}
				j++
			}
			s.line += strings.Count(src[i:j], "\n")
			if err := s.add(src[i:j]); err != nil {
				return err
			}
			i = j
			if !closed {
				return s.flush(true)
			}
			s.lastWord = ""
		case c == '$' && i+1 < n && src[i+1] == '$':
			s.begin()
			end := strings.Index(src[i+2:], "$$")
			j := n
			if end >= 0 {
				j = i + 2 + end + 2
			}
			s.line += strings.Count(src[i:j], "\n")
			if err := s.add(src[i:j]); err != nil {
				return err
			}
			i = j
			if end < 0 {
				return s.flush(true)
			}
			s.lastWord = ""
		case isWordByte(c) || (c == '?' && !s.started):
			s.begin()
			j := i + 1
			for j < n && isWordByte(src[j]) {
				j++
			}
			word := strings.ToUpper(src[i:j])
			if s.first == "" {
				s.first = word
				s.nlEnds = lineShell[word]
				s.inBatch = word == "BEGIN"
			} else if s.lastWord == "APPLY" && word == "BATCH" {
				s.batchEnd = true
			}
			s.lastWord = word
			if err := s.add(src[i:j]); err != nil {
				return err
			}
			i = j
		default:
			s.begin()
			s.lastWord = ""
			if err := s.add(src[i : i+1]); err != nil {
				return err
			}
			i++
		}
	}
	if s.started {
		// A shell command ends with the file as with a line break; anything
		// else has no closing semicolon.
		return s.flush(!s.nlEnds)
	}
	return nil
}
