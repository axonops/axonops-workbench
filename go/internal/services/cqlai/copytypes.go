package cqlai

import (
	"fmt"
	"math"
	"math/big"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The CQL types COPY reads and writes, and how a value is written as a CSV
// field and read back as a CQL literal. COPY FROM has no bound parameters
// here: every field is parsed by its column's type and written out again as a
// literal this file built, so nothing a file holds is ever sent as CQL text.

// cqlType is a column type: a native type, or a collection or tuple of them.
// Anything else (a user-defined type, a vector, a custom class) is not
// supported and parseType refuses it.
type cqlType struct {
	base string // lower case: text, int, list, map, tuple, ...
	args []*cqlType
}

var nativeTypes = map[string]bool{
	"ascii": true, "text": true, "varchar": true, "int": true, "bigint": true, "smallint": true,
	"tinyint": true, "varint": true, "counter": true, "float": true, "double": true, "decimal": true,
	"boolean": true, "uuid": true, "timeuuid": true, "timestamp": true, "date": true, "time": true,
	"duration": true, "inet": true, "blob": true,
}

const maxTypeDepth = 6

// parseType reads a type as system_schema writes it, such as
// frozen<list<text>> or map<text, int>.
func parseType(s string) (*cqlType, error) {
	t, rest, err := parseTypeAt(strings.TrimSpace(s), 0)
	if err != nil || strings.TrimSpace(rest) != "" {
		return nil, ErrCopyType
	}
	return t, nil
}

func parseTypeAt(s string, depth int) (*cqlType, string, error) {
	if depth > maxTypeDepth {
		return nil, "", ErrCopyType
	}
	s = strings.TrimLeft(s, " ")
	i := 0
	for i < len(s) && (isWordByte(s[i])) {
		i++
	}
	if i == 0 {
		return nil, "", ErrCopyType
	}
	name := strings.ToLower(s[:i])
	rest := s[i:]
	if !strings.HasPrefix(rest, "<") {
		if !nativeTypes[name] {
			return nil, "", ErrCopyType
		}
		return &cqlType{base: name}, rest, nil
	}
	rest = rest[1:]
	var args []*cqlType
	for {
		a, r, err := parseTypeAt(rest, depth+1)
		if err != nil {
			return nil, "", err
		}
		args = append(args, a)
		r = strings.TrimLeft(r, " ")
		if strings.HasPrefix(r, ",") {
			rest = r[1:]
			continue
		}
		if !strings.HasPrefix(r, ">") {
			return nil, "", ErrCopyType
		}
		rest = r[1:]
		break
	}
	switch name {
	case "frozen":
		if len(args) != 1 {
			return nil, "", ErrCopyType
		}
		return args[0], rest, nil
	case "list", "set":
		if len(args) != 1 {
			return nil, "", ErrCopyType
		}
	case "map":
		if len(args) != 2 {
			return nil, "", ErrCopyType
		}
	case "tuple":
		if len(args) == 0 || len(args) > 32 {
			return nil, "", ErrCopyType
		}
	default:
		return nil, "", ErrCopyType
	}
	return &cqlType{base: name, args: args}, rest, nil
}

func (t *cqlType) isText() bool {
	return t.base == "text" || t.base == "varchar" || t.base == "ascii"
}

func (t *cqlType) isCollection() bool {
	return t.base == "list" || t.base == "set" || t.base == "map" || t.base == "tuple"
}

// ---- export: a driver value as text ----

// cqlTimestamp is how cqlsh prints a timestamp by default.
const cqlTimestamp = "2006-01-02 15:04:05.000-0700"

// fieldText is a value as the text of a CSV field. A nil value is the caller's
// to write as the NULL text.
func fieldText(t *cqlType, v any) (string, error) {
	if t.isCollection() {
		return literalOf(t, v, 0)
	}
	return scalarText(t, v, false)
}

// literalOf writes a value as a CQL literal, as cqlsh prints collections.
func literalOf(t *cqlType, v any, depth int) (string, error) {
	if depth > maxTypeDepth {
		return "", ErrCopyValue
	}
	if v == nil {
		return "null", nil
	}
	switch t.base {
	case "list", "set":
		items, ok := v.([]any)
		if !ok {
			return "", ErrCopyValue
		}
		parts := make([]string, len(items))
		for i, it := range items {
			s, err := literalOf(t.args[0], it, depth+1)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		open, cl := "[", "]"
		if t.base == "set" {
			open, cl = "{", "}"
		}
		return open + strings.Join(parts, ", ") + cl, nil
	case "map":
		m, ok := v.(map[string]any)
		if !ok {
			return "", ErrCopyValue
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			ks, err := literalOf(t.args[0], k, depth+1)
			if err != nil {
				return "", err
			}
			vs, err := literalOf(t.args[1], m[k], depth+1)
			if err != nil {
				return "", err
			}
			parts[i] = ks + ": " + vs
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	case "tuple":
		items, ok := v.([]any)
		if !ok || len(items) != len(t.args) {
			return "", ErrCopyValue
		}
		parts := make([]string, len(items))
		for i, it := range items {
			s, err := literalOf(t.args[i], it, depth+1)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return "(" + strings.Join(parts, ", ") + ")", nil
	}
	s, err := scalarText(t, v, true)
	if err != nil {
		return "", err
	}
	if scalarQuoted(t) {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'", nil
	}
	return s, nil
}

// scalarQuoted says whether a native value is written in quotes inside a
// collection literal.
func scalarQuoted(t *cqlType) bool {
	switch t.base {
	case "ascii", "text", "varchar", "timestamp", "date", "time", "inet":
		return true
	}
	return false
}

var intText = regexp.MustCompile(`^-?[0-9]+$`)

// scalarText prints a native value. nested is set inside a collection, where
// a boolean is written the way CQL reads it.
func scalarText(t *cqlType, v any, nested bool) (string, error) {
	switch t.base {
	case "ascii", "text", "varchar", "uuid", "timeuuid", "inet", "blob", "decimal", "varint", "duration":
		s, ok := v.(string)
		if !ok {
			if t.base == "varint" || t.base == "decimal" {
				return numText(v)
			}
			return "", ErrCopyValue
		}
		return s, nil
	case "boolean":
		b, ok := v.(bool)
		if str, isStr := v.(string); isStr && (str == "true" || str == "false") { // a map key
			b, ok = str == "true", true
		}
		if !ok {
			return "", ErrCopyValue
		}
		if nested {
			return strconv.FormatBool(b), nil
		}
		if b {
			return "True", nil
		}
		return "False", nil
	case "int", "bigint", "smallint", "tinyint", "counter":
		return numText(v)
	case "float", "double":
		if s, ok := v.(string); ok { // NaN and the infinities
			return s, nil
		}
		return numText(v)
	case "timestamp":
		s, ok := v.(string)
		if !ok {
			return "", ErrCopyValue
		}
		ts, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return "", ErrCopyValue
		}
		return ts.UTC().Format(cqlTimestamp), nil
	case "date":
		s, ok := v.(string)
		if !ok {
			return "", ErrCopyValue
		}
		if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return ts.UTC().Format("2006-01-02"), nil
		}
		return s, nil
	case "time":
		s, ok := v.(string)
		if !ok {
			return "", ErrCopyValue
		}
		d, err := time.ParseDuration(s)
		if err != nil || d < 0 || d >= 24*time.Hour {
			return s, nil
		}
		return fmt.Sprintf("%02d:%02d:%02d.%09d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60, d.Nanoseconds()%1e9), nil
	}
	return "", ErrCopyType
}

func numText(v any) (string, error) {
	switch x := v.(type) {
	case int:
		return strconv.FormatInt(int64(x), 10), nil
	case int8:
		return strconv.FormatInt(int64(x), 10), nil
	case int16:
		return strconv.FormatInt(int64(x), 10), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case uint:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint64:
		return strconv.FormatUint(x, 10), nil
	case float32:
		return floatText(float64(x), 32), nil
	case float64:
		return floatText(x, 64), nil
	case string:
		if len(x) <= 4096 {
			return x, nil
		}
	}
	return "", ErrCopyValue
}

func floatText(f float64, bits int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return strconv.FormatFloat(f, 'g', -1, bits)
}

// ---- import: a field of text as a CQL literal ----

var (
	uuidField     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	decimalField  = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$`)
	blobField     = regexp.MustCompile(`^0[xX]([0-9a-fA-F]{2})*$`)
	timestampText = regexp.MustCompile(`^[0-9][0-9TtZz:+. -]{0,39}$`)
	dateField     = regexp.MustCompile(`^-?[0-9]{1,6}-[0-9]{2}-[0-9]{2}$`)
	timeField     = regexp.MustCompile(`^[0-9]{1,2}:[0-9]{2}(:[0-9]{2}(\.[0-9]{1,9})?)?$`)
	durationField = regexp.MustCompile(`^-?[0-9A-Za-z:.+-]{1,64}$`)
)

const (
	maxLiteralDepth = 6
	maxLiteralItems = 20000
)

// fieldLiteral reads the text of a CSV field of type t and returns the CQL
// literal to put in an INSERT. A collection is read from cqlsh's own syntax.
func fieldLiteral(t *cqlType, s string) (string, error) {
	if t.base == "counter" {
		return "", ErrCopyType
	}
	if t.isCollection() {
		p := &litParser{s: s}
		out, err := p.value(t, 0)
		if err != nil {
			return "", err
		}
		p.skip()
		if p.i != len(p.s) {
			return "", ErrCopyValue
		}
		return out, nil
	}
	return scalarLiteral(t, s)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func scalarLiteral(t *cqlType, s string) (string, error) {
	if strings.IndexByte(s, 0) >= 0 { // a NUL cannot be sent in a statement
		return "", ErrCopyValue
	}
	switch t.base {
	case "text", "varchar":
		return quote(s), nil
	case "ascii":
		for i := 0; i < len(s); i++ {
			if s[i] > 0x7f {
				return "", ErrCopyValue
			}
		}
		return quote(s), nil
	case "int", "bigint", "smallint", "tinyint":
		bits := map[string]int{"int": 32, "bigint": 64, "smallint": 16, "tinyint": 8}[t.base]
		n, err := strconv.ParseInt(strings.TrimPrefix(s, "+"), 10, bits)
		if err != nil {
			return "", ErrCopyValue
		}
		return strconv.FormatInt(n, 10), nil
	case "varint":
		s = strings.TrimPrefix(s, "+")
		if !intText.MatchString(s) || len(s) > 1000 {
			return "", ErrCopyValue
		}
		if _, ok := new(big.Int).SetString(s, 10); !ok {
			return "", ErrCopyValue
		}
		return s, nil
	case "float", "double":
		switch s {
		case "NaN", "Infinity", "-Infinity":
			return s, nil
		}
		bits := 64
		if t.base == "float" {
			bits = 32
		}
		f, err := strconv.ParseFloat(s, bits)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return "", ErrCopyValue
		}
		return strconv.FormatFloat(f, 'g', -1, bits), nil
	case "decimal":
		if !decimalField.MatchString(s) || len(s) > 1000 {
			return "", ErrCopyValue
		}
		return strings.TrimPrefix(s, "+"), nil
	case "boolean":
		switch strings.ToLower(s) {
		case "true":
			return "true", nil
		case "false":
			return "false", nil
		}
		return "", ErrCopyValue
	case "uuid", "timeuuid":
		if !uuidField.MatchString(s) {
			return "", ErrCopyValue
		}
		return strings.ToLower(s), nil
	case "timestamp":
		if intText.MatchString(s) && len(s) <= 19 {
			return s, nil
		}
		if !timestampText.MatchString(s) {
			return "", ErrCopyValue
		}
		return quote(s), nil
	case "date":
		if intText.MatchString(s) && len(s) <= 10 || dateField.MatchString(s) {
			return quote(s), nil
		}
		return "", ErrCopyValue
	case "time":
		if !timeField.MatchString(s) {
			return "", ErrCopyValue
		}
		return quote(s), nil
	case "duration":
		if !durationField.MatchString(s) {
			return "", ErrCopyValue
		}
		return s, nil
	case "inet":
		ip := net.ParseIP(s)
		if ip == nil {
			return "", ErrCopyValue
		}
		return quote(ip.String()), nil
	case "blob":
		if !blobField.MatchString(s) || len(s) > 1<<20 {
			return "", ErrCopyValue
		}
		return s, nil
	}
	return "", ErrCopyType
}

// litParser reads a collection written the way cqlsh prints it: [a, b] for a
// list, {a, b} for a set, {k: v} for a map and (a, b) for a tuple; text and
// the other quoted types are in single quotes with ” for a quote.
type litParser struct {
	s     string
	i     int
	items int
}

func (p *litParser) skip() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t' || p.s[p.i] == '\n' || p.s[p.i] == '\r') {
		p.i++
	}
}

func (p *litParser) peek() byte {
	p.skip()
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

// scalar reads one quoted or bare token and returns its text.
func (p *litParser) scalar() (string, error) {
	p.skip()
	if p.i >= len(p.s) {
		return "", ErrCopyValue
	}
	if p.s[p.i] == '\'' {
		var b strings.Builder
		p.i++
		for p.i < len(p.s) {
			c := p.s[p.i]
			if c == '\'' {
				if p.i+1 < len(p.s) && p.s[p.i+1] == '\'' {
					b.WriteByte('\'')
					p.i += 2
					continue
				}
				p.i++
				return b.String(), nil
			}
			b.WriteByte(c)
			p.i++
		}
		return "", ErrCopyValue
	}
	start := p.i
	for p.i < len(p.s) && !strings.ContainsRune(",:]})( \t\r\n'", rune(p.s[p.i])) {
		p.i++
	}
	if p.i == start {
		return "", ErrCopyValue
	}
	return p.s[start:p.i], nil
}

func (p *litParser) value(t *cqlType, depth int) (string, error) {
	if depth > maxLiteralDepth {
		return "", ErrCopyValue
	}
	if p.items++; p.items > maxLiteralItems {
		return "", ErrCopyValue
	}
	switch t.base {
	case "list", "set":
		open := p.peek()
		var cl byte
		switch open {
		case '[':
			cl = ']'
		case '{':
			cl = '}'
		default:
			return "", ErrCopyValue
		}
		p.i++
		items, err := p.sequence(cl, func() (string, error) { return p.value(t.args[0], depth+1) })
		if err != nil {
			return "", err
		}
		if t.base == "set" {
			return "{" + strings.Join(items, ", ") + "}", nil
		}
		return "[" + strings.Join(items, ", ") + "]", nil
	case "tuple":
		if p.peek() != '(' {
			return "", ErrCopyValue
		}
		p.i++
		n := 0
		items, err := p.sequence(')', func() (string, error) {
			if n >= len(t.args) {
				return "", ErrCopyValue
			}
			n++
			return p.value(t.args[n-1], depth+1)
		})
		if err != nil || len(items) != len(t.args) {
			return "", ErrCopyValue
		}
		return "(" + strings.Join(items, ", ") + ")", nil
	case "map":
		if p.peek() != '{' {
			return "", ErrCopyValue
		}
		p.i++
		items, err := p.sequence('}', func() (string, error) {
			k, err := p.value(t.args[0], depth+1)
			if err != nil {
				return "", err
			}
			if p.peek() != ':' {
				return "", ErrCopyValue
			}
			p.i++
			v, err := p.value(t.args[1], depth+1)
			if err != nil {
				return "", err
			}
			return k + ": " + v, nil
		})
		if err != nil {
			return "", err
		}
		return "{" + strings.Join(items, ", ") + "}", nil
	}
	text, err := p.scalar()
	if err != nil {
		return "", err
	}
	return scalarLiteral(t, text)
}

// sequence reads items up to the closing byte; the opening one is consumed.
func (p *litParser) sequence(closing byte, item func() (string, error)) ([]string, error) {
	var out []string
	if p.peek() == closing {
		p.i++
		return out, nil
	}
	for {
		s, err := item()
		if err != nil {
			return nil, err
		}
		out = append(out, s)
		switch p.peek() {
		case ',':
			p.i++
		case closing:
			p.i++
			return out, nil
		default:
			return nil, ErrCopyValue
		}
	}
}
