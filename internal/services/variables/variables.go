// Package variables expands ${NAME} placeholders in the text of a saved
// connection from the variables the user keeps in Settings.
//
// The renderer keeps two JSON documents in the keychain: a manifest (name and
// scope of every variable) and the values (name, scope and value). A variable
// counts only when both have it. The scope is a list of workspace IDs, or
// "workspace-all".
//
// A value that holds placeholders of its own has them resolved first, as the
// resolve button of Settings does: a name with no variable in the workspace,
// the variable itself and a name already being resolved stay as written. The
// depth, the number of variables resolved and the size of the result are
// limited. A placeholder left in a result is not expanded again. Errors name at
// most the placeholder, never a value.
package variables

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// AllWorkspaces is the scope of a variable that every workspace sees.
const AllWorkspaces = "workspace-all"

// Limits.
const (
	MaxDocument     = 256 << 10 // each of the two JSON documents
	MaxVariables    = 2000
	MaxScopes       = 1000
	MaxNameLen      = 128
	MaxValueLen     = 16 << 10
	MaxInput        = 64 << 10
	MaxOutput       = 256 << 10
	MaxPlaceholders = 256
	MaxDepth        = 8
	MaxResolutions  = 2000
)

var (
	// ErrInvalid means the saved variables cannot be read.
	ErrInvalid = errors.New("variables: saved variables are not valid")
	// ErrTooLarge means the text, or what it would expand to, is over the limit.
	ErrTooLarge = errors.New("variables: text too large")
	// ErrUnknown means a placeholder names no variable of the workspace. Use
	// errors.As with *UnknownError to read the name.
	ErrUnknown = errors.New("variables: unknown variable")
)

// UnknownError is ErrUnknown with the name found in the text, when it is a
// plain one.
type UnknownError struct{ Name string }

func (e *UnknownError) Error() string   { return ErrUnknown.Error() }
func (e *UnknownError) Is(t error) bool { return t == ErrUnknown }

var (
	placeholder = regexp.MustCompile(`\$\{([^}]+)\}`)
	plainName   = regexp.MustCompile(`^[A-Za-z0-9_. -]{1,64}$`)
)

type variable struct {
	scopes map[string]bool
	value  string
}

// Set is the variables of a user. The zero value has none.
type Set struct {
	byName map[string][]variable
}

type manifestEntry struct {
	Name  string   `json:"name"`
	Scope []string `json:"scope"`
}

type valueEntry struct {
	Name  string   `json:"name"`
	Scope []string `json:"scope"`
	Value string   `json:"value"`
}

// Parse reads the two documents. An empty document is an empty list. Anything
// that is not a list of well-formed entries, or is over a limit, is ErrInvalid.
func Parse(manifest, values string) (*Set, error) {
	var m []manifestEntry
	var v []valueEntry
	if err := decodeList(manifest, &m); err != nil {
		return nil, err
	}
	if err := decodeList(values, &v); err != nil {
		return nil, err
	}
	if len(m) > MaxVariables || len(v) > MaxVariables {
		return nil, ErrInvalid
	}
	declared := make(map[string]bool, len(m))
	for _, e := range m {
		if !validEntry(e.Name, e.Scope) {
			return nil, ErrInvalid
		}
		declared[key(e.Name, e.Scope)] = true
	}
	s := &Set{byName: map[string][]variable{}}
	for _, e := range v {
		if !validEntry(e.Name, e.Scope) || len(e.Value) > MaxValueLen || !utf8.ValidString(e.Value) || strings.ContainsRune(e.Value, 0) {
			return nil, ErrInvalid
		}
		if !declared[key(e.Name, e.Scope)] {
			continue // a value nobody declared is not a variable
		}
		sc := make(map[string]bool, len(e.Scope))
		for _, x := range e.Scope {
			sc[x] = true
		}
		s.byName[e.Name] = append(s.byName[e.Name], variable{scopes: sc, value: e.Value})
	}
	return s, nil
}

func decodeList(doc string, into any) error {
	if strings.TrimSpace(doc) == "" {
		return nil
	}
	if len(doc) > MaxDocument {
		return ErrInvalid
	}
	dec := json.NewDecoder(strings.NewReader(doc))
	if err := dec.Decode(into); err != nil || dec.More() {
		return ErrInvalid
	}
	if _, err := dec.Token(); err == nil {
		return ErrInvalid
	}
	return nil
}

func validEntry(name string, scope []string) bool {
	if name == "" || len(name) > MaxNameLen || !utf8.ValidString(name) || strings.ContainsAny(name, "}\x00") || len(scope) == 0 || len(scope) > MaxScopes {
		return false
	}
	for _, s := range scope {
		if s == "" || len(s) > MaxNameLen || !utf8.ValidString(s) {
			return false
		}
	}
	return true
}

func key(name string, scope []string) string {
	s := append([]string(nil), scope...)
	sort.Strings(s)
	b, _ := json.Marshal(append([]string{name}, s...))
	return string(b)
}

// find returns the variable for name in a workspace: one scoped to that
// workspace first, then one for all workspaces. With no workspace only the
// latter count.
func (s *Set) find(workspaceID, name string) (variable, bool) {
	if s == nil {
		return variable{}, false
	}
	vs := s.byName[name]
	if workspaceID != "" {
		for _, v := range vs {
			if v.scopes[workspaceID] {
				return v, true
			}
		}
	}
	for _, v := range vs {
		if v.scopes[AllWorkspaces] {
			return v, true
		}
	}
	return variable{}, false
}

// resolver resolves the placeholders inside values.
type resolver struct {
	set    *Set
	ws     string
	budget int
}

// value returns the value of name with its own placeholders resolved. chain
// holds the names being resolved.
func (r *resolver) value(name string, v variable, chain map[string]bool, depth int) (string, error) {
	r.budget--
	if r.budget < 0 {
		return "", ErrTooLarge
	}
	locs := placeholder.FindAllStringSubmatchIndex(v.value, MaxPlaceholders+1)
	if len(locs) == 0 || depth >= MaxDepth {
		return v.value, nil
	}
	if len(locs) > MaxPlaceholders {
		return "", ErrTooLarge
	}
	chain[name] = true
	defer delete(chain, name)
	var out strings.Builder
	last := 0
	for _, l := range locs {
		inner := v.value[l[2]:l[3]]
		out.WriteString(v.value[last:l[0]])
		last = l[1]
		nv, ok := variable{}, false
		if len(inner) <= MaxNameLen && !chain[inner] {
			nv, ok = r.set.find(r.ws, inner)
		}
		if !ok {
			out.WriteString(v.value[l[0]:l[1]])
		} else {
			res, err := r.value(inner, nv, chain, depth+1)
			if err != nil {
				return "", err
			}
			out.WriteString(res)
		}
		if out.Len() > MaxOutput {
			return "", ErrTooLarge
		}
	}
	out.WriteString(v.value[last:])
	if out.Len() > MaxOutput {
		return "", ErrTooLarge
	}
	return out.String(), nil
}

// Has reports whether text holds a placeholder.
func Has(text string) bool { return placeholder.MatchString(text) }

// Expand replaces every ${NAME} in text. A name the workspace has no variable
// for is ErrUnknown (as *UnknownError).
func (s *Set) Expand(workspaceID, text string) (string, error) {
	return s.expand(workspaceID, text, true)
}

// ExpandKnown replaces the placeholders that have a variable and leaves the
// others as they are, for text such as a password that may hold "${" itself.
func (s *Set) ExpandKnown(workspaceID, text string) (string, error) {
	return s.expand(workspaceID, text, false)
}

func (s *Set) expand(workspaceID, text string, strict bool) (string, error) {
	if len(text) > MaxInput {
		return "", ErrTooLarge
	}
	locs := placeholder.FindAllStringSubmatchIndex(text, MaxPlaceholders+1)
	if len(locs) == 0 {
		return text, nil
	}
	if len(locs) > MaxPlaceholders {
		return "", ErrTooLarge
	}
	var out bytes.Buffer
	last := 0
	r := &resolver{set: s, ws: workspaceID, budget: MaxResolutions}
	for _, l := range locs {
		name := text[l[2]:l[3]]
		var found variable
		ok := false
		if len(name) <= MaxNameLen {
			found, ok = s.find(workspaceID, name)
		}
		out.WriteString(text[last:l[0]])
		last = l[1]
		switch {
		case ok:
			val, err := r.value(name, found, map[string]bool{}, 0)
			if err != nil {
				return "", err
			}
			out.WriteString(val)
		case strict:
			e := &UnknownError{}
			if plainName.MatchString(name) {
				e.Name = name
			}
			return "", e
		default:
			out.WriteString(text[l[0]:l[1]])
		}
		if out.Len() > MaxOutput {
			return "", ErrTooLarge
		}
	}
	out.WriteString(text[last:])
	if out.Len() > MaxOutput {
		return "", ErrTooLarge
	}
	return out.String(), nil
}
