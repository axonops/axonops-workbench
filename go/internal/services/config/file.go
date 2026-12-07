package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	ErrNoSection        = errors.New("config: no such section")
	ErrDuplicateSection = errors.New("config: section already exists")
	ErrParse            = errors.New("config: parse error")
	ErrInvalid          = errors.New("config: invalid section, key or value")
	ErrInterpolation    = errors.New("config: interpolation failed")
	ErrNotAllowed       = errors.New("config: setting cannot be changed")
	ErrUnavailable      = errors.New("config: file unavailable")
)

// Interpolation limits. Placeholders can fan out exponentially
// (a=%(b)s%(b)s, b=%(c)s%(c)s, ...), so one Get gets a shared budget instead
// of only a depth limit.
const (
	maxInterpolationDepth = 50
	maxExpandedLen        = 64 << 10
	maxSubstitutions      = 1000
)

var placeholder = regexp.MustCompile(`%\(([\w-]+)\)s`)

// File is an ordered INI document. It deliberately mirrors the Node
// `configparser` package the Electron app used: no quoting, no inline
// comments, comments are dropped on write.
type File struct {
	sections []*section
}

type section struct {
	name  string
	keys  []string
	items map[string]string
}

// Item is a single key/value pair, in file order.
type Item struct {
	Key   string
	Value string
}

func (f *File) find(name string) *section {
	for _, s := range f.sections {
		if s.name == name {
			return s
		}
	}
	return nil
}

func (s *section) set(key, value string) {
	if _, ok := s.items[key]; !ok {
		s.keys = append(s.keys, key)
	}
	s.items[key] = value
}

// Sections returns section names in file order.
func (f *File) Sections() []string {
	out := make([]string, 0, len(f.sections))
	for _, s := range f.sections {
		out = append(out, s.name)
	}
	return out
}

// HasSection reports whether the section exists.
func (f *File) HasSection(name string) bool { return f.find(name) != nil }

// Items returns the section's pairs in file order.
func (f *File) Items(name string) ([]Item, error) {
	s := f.find(name)
	if s == nil {
		return nil, fmt.Errorf("%w: %q", ErrNoSection, name)
	}
	out := make([]Item, 0, len(s.keys))
	for _, k := range s.keys {
		out = append(out, Item{Key: k, Value: s.items[k]})
	}
	return out, nil
}

// Raw returns the stored value without placeholder expansion.
func (f *File) Raw(sec, key string) (string, bool) {
	s := f.find(sec)
	if s == nil {
		return "", false
	}
	v, ok := s.items[key]
	return v, ok
}

// Get returns the value with %(key)s placeholders expanded within the same
// section. The bool is false when the section or key is missing. Expansion is
// bounded in depth, in the number of substitutions and in result size.
func (f *File) Get(sec, key string) (string, bool, error) {
	if _, ok := f.Raw(sec, key); !ok {
		return "", false, nil
	}
	budget := maxSubstitutions
	v, err := f.interpolate(sec, key, 1, &budget)
	if err != nil {
		return "", true, err
	}
	return v, true, nil
}

func (f *File) interpolate(sec, key string, depth int, budget *int) (string, error) {
	v, ok := f.Raw(sec, key)
	if !ok {
		return "", fmt.Errorf("%w: key %q not found in section %q", ErrInterpolation, key, sec)
	}
	if depth > maxInterpolationDepth {
		return "", fmt.Errorf("%w: maximum depth exceeded for %q in %q", ErrInterpolation, key, sec)
	}
	if len(v) > maxExpandedLen {
		return "", fmt.Errorf("%w: value of %q in %q is too long", ErrInterpolation, key, sec)
	}
	for {
		loc := placeholder.FindStringSubmatchIndex(v)
		if loc == nil {
			return v, nil
		}
		if *budget--; *budget < 0 {
			return "", fmt.Errorf("%w: too many substitutions expanding %q in %q", ErrInterpolation, key, sec)
		}
		rep, err := f.interpolate(sec, v[loc[2]:loc[3]], depth+1, budget)
		if err != nil {
			return "", err
		}
		if len(v)-(loc[1]-loc[0])+len(rep) > maxExpandedLen {
			return "", fmt.Errorf("%w: expansion of %q in %q is too long", ErrInterpolation, key, sec)
		}
		v = v[:loc[0]] + rep + v[loc[1]:]
	}
}

// AddSection appends an empty section.
func (f *File) AddSection(name string) error {
	if err := validateSection(name); err != nil {
		return err
	}
	if f.find(name) != nil {
		return fmt.Errorf("%w: %q", ErrDuplicateSection, name)
	}
	f.sections = append(f.sections, &section{name: name, items: map[string]string{}})
	return nil
}

// Set updates or adds a key. Like configparser, it does not create the
// section; a missing section is reported as ErrNoSection instead of being
// silently ignored.
func (f *File) Set(sec, key, value string) error {
	s := f.find(sec)
	if s == nil {
		return fmt.Errorf("%w: %q", ErrNoSection, sec)
	}
	if err := validateKey(key); err != nil {
		return err
	}
	if err := validateValue(value); err != nil {
		return err
	}
	s.set(key, value)
	return nil
}

// RemoveKey deletes a key and reports whether it existed.
func (f *File) RemoveKey(sec, key string) bool {
	s := f.find(sec)
	if s == nil {
		return false
	}
	if _, ok := s.items[key]; !ok {
		return false
	}
	delete(s.items, key)
	for i, k := range s.keys {
		if k == key {
			s.keys = append(s.keys[:i], s.keys[i+1:]...)
			break
		}
	}
	return true
}

// RemoveSection deletes a section and reports whether it existed.
func (f *File) RemoveSection(name string) bool {
	for i, s := range f.sections {
		if s.name == name {
			f.sections = append(f.sections[:i], f.sections[i+1:]...)
			return true
		}
	}
	return false
}

// String renders the file exactly as configparser's write(): `[s]`, then
// `key=value` lines, then a blank line, always with "\n".
func (f *File) String() string {
	var b strings.Builder
	for _, s := range f.sections {
		b.WriteString("[" + s.name + "]\n")
		for _, k := range s.keys {
			b.WriteString(k + "=" + s.items[k] + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func hasLineBreak(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r == 0x0A || r == 0x0D || r == 0x85 || r == 0x2028 || r == 0x2029
	})
}

// The writer is lossy for anything the reader cannot parse back, so reject
// those inputs up front rather than corrupt app-config.cfg.
func validateSection(name string) error {
	if name == "" || strings.Contains(name, "]") || hasLineBreak(name) || name != strings.TrimLeftFunc(name, isJSSpace) {
		return fmt.Errorf("%w: section %q", ErrInvalid, name)
	}
	return nil
}

func validateKey(key string) error {
	trimmed := strings.TrimFunc(key, isJSSpace)
	if key == "" || trimmed != key || strings.ContainsAny(key, "=:") || hasLineBreak(key) ||
		strings.HasPrefix(key, ";") || strings.HasPrefix(key, "#") || strings.HasPrefix(key, "[") {
		return fmt.Errorf("%w: key %q", ErrInvalid, key)
	}
	return nil
}

func validateValue(v string) error {
	if hasLineBreak(v) {
		return fmt.Errorf("%w: value contains a line break", ErrInvalid)
	}
	return nil
}
