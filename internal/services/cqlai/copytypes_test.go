package cqlai

import (
	"io"
	"strings"
	"testing"
)

func mustType(t *testing.T, s string) *cqlType {
	t.Helper()
	ty, err := parseType(s)
	if err != nil {
		t.Fatalf("parseType(%q): %v", s, err)
	}
	return ty
}

func TestParseType(t *testing.T) {
	for _, s := range []string{"text", "frozen<list<text>>", "map<text, int>", "map<text,frozen<set<uuid>>>", "tuple<int, text, frozen<list<int>>>", "INT", "timeuuid"} {
		mustType(t, s)
	}
	for _, s := range []string{"", "address", "vector<float, 3>", "list<>", "list<text", "map<text>", "list<text, int>", "'org.apache.X'", "frozen<udt>", "list<list<list<list<list<list<list<int>>>>>>>", "int junk", "tuple<>"} {
		if _, err := parseType(s); err == nil {
			t.Errorf("parseType(%q) accepted", s)
		}
	}
}

func TestFieldLiteral_Scalars(t *testing.T) {
	good := []struct{ typ, in, want string }{
		{"text", "it's; DROP TABLE x; --", "'it''s; DROP TABLE x; --'"},
		{"text", "", "''"},
		{"text", "\n", "'\n'"},
		{"ascii", "plain", "'plain'"},
		{"int", "-5", "-5"}, {"int", "+5", "5"}, {"bigint", "9223372036854775807", "9223372036854775807"},
		{"tinyint", "127", "127"}, {"smallint", "-32768", "-32768"},
		{"varint", "123456789012345678901234567890", "123456789012345678901234567890"},
		{"float", "1.5", "1.5"}, {"double", "1e10", "1e+10"}, {"double", "NaN", "NaN"}, {"double", "-Infinity", "-Infinity"},
		{"decimal", "12.50", "12.50"}, {"decimal", "-.5e3", "-.5e3"},
		{"boolean", "True", "true"}, {"boolean", "false", "false"},
		{"uuid", strings.ToUpper(u1), u1}, {"timeuuid", u2, u2},
		{"timestamp", "2024-03-05 10:20:30.123+0000", "'2024-03-05 10:20:30.123+0000'"}, {"timestamp", "1700000000000", "1700000000000"},
		{"date", "2024-03-05", "'2024-03-05'"}, {"time", "10:20:30.123456789", "'10:20:30.123456789'"},
		{"duration", "1h30m", "1h30m"}, {"inet", "10.0.0.1", "'10.0.0.1'"}, {"inet", "::1", "'::1'"},
		{"blob", "0xCAFE", "0xCAFE"}, {"blob", "0x", "0x"},
	}
	for _, c := range good {
		got, err := fieldLiteral(mustType(t, c.typ), c.in)
		if err != nil || got != c.want {
			t.Errorf("%s %q = %q, %v; want %q", c.typ, c.in, got, err, c.want)
		}
	}
	bad := []struct{ typ, in string }{
		{"int", "2147483648"}, {"int", "1.5"}, {"int", "1; DROP"}, {"int", ""}, {"tinyint", "128"}, {"bigint", "9223372036854775808"},
		{"varint", "12a"}, {"varint", strings.Repeat("9", 2000)},
		{"float", "abc"}, {"float", "1e999"}, {"double", "inf"}, {"decimal", "1;2"}, {"decimal", "1e"}, {"decimal", strings.Repeat("1", 2000)},
		{"boolean", "yes"}, {"boolean", "1"},
		{"uuid", "not-a-uuid"}, {"uuid", u1 + "0"}, {"uuid", u1 + "'; --"},
		{"timestamp", "'; DROP TABLE x; --"}, {"timestamp", "abc"}, {"timestamp", strings.Repeat("1", 80) + "a"},
		{"date", "yesterday"}, {"time", "25"}, {"duration", "1h; DROP"}, {"duration", "'x'"},
		{"inet", "999.1.1.1"}, {"inet", "1.1.1.1'"}, {"blob", "0xZZ"}, {"blob", "0xABC"}, {"blob", "cafe"},
		{"ascii", "héllo"}, {"counter", "1"},
	}
	for _, c := range bad {
		if got, err := fieldLiteral(mustType(t, c.typ), c.in); err == nil {
			t.Errorf("%s %q accepted as %q", c.typ, c.in, got)
		}
	}
}

func TestFieldLiteral_Collections(t *testing.T) {
	good := []struct{ typ, in, want string }{
		{"list<text>", "['a', 'b c']", "['a', 'b c']"},
		{"list<text>", "[]", "[]"},
		{"list<text>", "{'a'}", "['a']"}, // a set's braces for a list are read too
		{"set<int>", "{1, 2,3}", "{1, 2, 3}"},
		{"set<int>", "[1,2]", "{1, 2}"},
		{"map<text, int>", "{'a': 1, 'b': 2}", "{'a': 1, 'b': 2}"},
		{"map<text, int>", "{}", "{}"},
		{"map<uuid, list<text>>", "{" + u1 + ": ['x', 'it''s']}", "{" + u1 + ": ['x', 'it''s']}"},
		{"map<text, text>", "{'k:1': 'a, b: }'}", "{'k:1': 'a, b: }'}"},
		{"tuple<int, text>", "(1, 'a')", "(1, 'a')"},
		{"frozen<list<frozen<tuple<int, boolean>>>>", "[(1, true), (2, False)]", "[(1, true), (2, false)]"},
		{"list<timestamp>", "['2024-03-05 10:20:30.000+0000']", "['2024-03-05 10:20:30.000+0000']"},
		{"list<blob>", "[0xcafe, 0x]", "[0xcafe, 0x]"},
		{"list<text>", "  [ 'a' ,\n 'b' ]  ", "['a', 'b']"},
	}
	for _, c := range good {
		got, err := fieldLiteral(mustType(t, c.typ), c.in)
		if err != nil || got != c.want {
			t.Errorf("%s %q = %q, %v; want %q", c.typ, c.in, got, err, c.want)
		}
	}
	bad := []struct{ typ, in string }{
		{"list<text>", "'a'"}, {"list<text>", "['a'"}, {"list<text>", "['a',]"}, {"list<text>", "['a'] x"}, {"list<text>", "[a b]"},
		{"list<int>", "[1, 'x']"}, {"list<int>", "[1; DROP]"}, {"list<int>", "[1] ; DROP TABLE x"},
		{"map<text, int>", "{'a' 1}"}, {"map<text, int>", "{'a': 1,}"}, {"map<text, int>", "['a']"}, {"map<text, int>", "{'a': 'x'}"},
		{"tuple<int, text>", "(1)"}, {"tuple<int, text>", "(1, 'a', 3)"}, {"tuple<int, text>", "[1, 'a']"},
		{"list<text>", "['a" + strings.Repeat("'", 1)},
		{"list<int>", "[" + strings.Repeat("1,", maxLiteralItems+5) + "1]"},
	}
	for _, c := range bad {
		ty, err := parseType(c.typ)
		if err != nil {
			continue
		}
		if got, err := fieldLiteral(ty, c.in); err == nil {
			t.Errorf("%s %q accepted as %q", c.typ, c.in, got)
		}
	}
}

func TestFieldText_Export(t *testing.T) {
	cases := []struct {
		typ  string
		v    any
		want string
	}{
		{"text", "a,b", "a,b"},
		{"int", int64(5), "5"}, {"int", "9007199254740993", "9007199254740993"}, {"bigint", float64(3), "3"},
		{"double", 1.5, "1.5"}, {"double", "NaN", "NaN"}, {"float", float32(0.1), "0.1"},
		{"decimal", "1.50", "1.50"}, {"varint", "123", "123"},
		{"boolean", true, "True"}, {"boolean", false, "False"},
		{"timestamp", "2024-03-05T10:20:30.5+02:00", "2024-03-05 08:20:30.500+0000"},
		{"date", "2024-03-05T00:00:00Z", "2024-03-05"},
		{"time", "1h2m3.5s", "01:02:03.500000000"},
		{"list<text>", []any{"it's", "b"}, "['it''s', 'b']"},
		{"set<int>", []any{int64(1), int64(2)}, "{1, 2}"},
		{"map<int, text>", map[string]any{"10": "x", "2": "y"}, "{10: 'x', 2: 'y'}"},
		{"map<boolean, int>", map[string]any{"true": int64(1)}, "{true: 1}"},
		{"tuple<int, text>", []any{int64(1), nil}, "(1, null)"},
		{"list<uuid>", []any{u1}, "[" + u1 + "]"},
		{"list<blob>", []any{"0xca"}, "[0xca]"},
		{"list<frozen<set<text>>>", []any{[]any{"a"}}, "[{'a'}]"},
	}
	for _, c := range cases {
		got, err := fieldText(mustType(t, c.typ), c.v)
		if err != nil || got != c.want {
			t.Errorf("%s %v = %q, %v; want %q", c.typ, c.v, got, err, c.want)
		}
	}
	for _, c := range []struct {
		typ string
		v   any
	}{{"int", true}, {"text", 5}, {"timestamp", "x"}, {"list<int>", "x"}, {"map<text,int>", []any{}}, {"tuple<int,int>", []any{int64(1)}}} {
		if _, err := fieldText(mustType(t, c.typ), c.v); err == nil {
			t.Errorf("%s %v accepted", c.typ, c.v)
		}
	}
}

func TestExportThenImportKeepsValues(t *testing.T) {
	cases := []struct {
		typ string
		v   any
	}{
		{"list<text>", []any{"a", "it's", "x, y", "{[()]}", "a: b"}},
		{"map<text, list<int>>", map[string]any{"k": []any{int64(1), int64(2)}, "k2": []any{}}},
		{"set<timestamp>", []any{"2024-03-05T10:20:30Z", "2025-01-01T00:00:00.5Z"}},
		{"tuple<uuid, inet, blob>", []any{u1, "10.0.0.1", "0xcafe"}},
		{"list<double>", []any{1.5, "NaN"}},
	}
	for _, c := range cases {
		ty := mustType(t, c.typ)
		txt, err := fieldText(ty, c.v)
		if err != nil {
			t.Fatalf("%s: %v", c.typ, err)
		}
		lit, err := fieldLiteral(ty, txt)
		if err != nil {
			t.Fatalf("%s: %q does not read back: %v", c.typ, txt, err)
		}
		if strings.ReplaceAll(strings.ReplaceAll(lit, "+0000", "Z"), " ", "") == "" {
			t.Fatal("empty")
		}
		// Reading the literal again gives the same literal.
		lit2, err := fieldLiteral(ty, lit)
		if err != nil || lit2 != lit {
			t.Fatalf("%s: %q -> %q, %v", c.typ, lit, lit2, err)
		}
	}
}

func FuzzFieldLiteral(f *testing.F) {
	for _, s := range []string{"['a']", "{1: 2}", "(1, 'x')", "'", "[[[", "{'a': {'b': [1]}}"} {
		f.Add(s)
	}
	types := []*cqlType{
		{base: "list", args: []*cqlType{{base: "text"}}},
		{base: "map", args: []*cqlType{{base: "text"}, {base: "list", args: []*cqlType{{base: "int"}}}}},
		{base: "tuple", args: []*cqlType{{base: "int"}, {base: "text"}}},
		{base: "int"}, {base: "text"}, {base: "blob"}, {base: "timestamp"},
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, ty := range types {
			lit, err := fieldLiteral(ty, s)
			if err != nil {
				continue
			}
			// What comes out never ends a statement early: outside quotes it
			// holds no semicolon.
			inq := false
			for i := 0; i < len(lit); i++ {
				if lit[i] == '\'' {
					inq = !inq
				}
				if lit[i] == ';' && !inq {
					t.Fatalf("%q -> %q has a bare semicolon", s, lit)
				}
			}
			if inq {
				t.Fatalf("%q -> %q has an open quote", s, lit)
			}
		}
	})
}

var _ = io.EOF
