package cqlai

import (
	"errors"
	"strings"
	"testing"
)

func texts(st []Statement) []string {
	out := make([]string, len(st))
	for i, s := range st {
		out[i] = s.Text
	}
	return out
}

func TestSplitStatements(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"empty", "", nil},
		{"only comments and blanks", "-- a\n// b\n/* c\n d */\n\n  ;;  \n", nil},
		{"two statements", "SELECT 1; SELECT 2;", []string{"SELECT 1", "SELECT 2"}},
		{"semicolon in string", "INSERT INTO t (a) VALUES ('x;y'); SELECT 1;", []string{"INSERT INTO t (a) VALUES ('x;y')", "SELECT 1"}},
		{"doubled quote in string", "INSERT INTO t (a) VALUES ('it''s; ok'); SELECT 1;", []string{"INSERT INTO t (a) VALUES ('it''s; ok')", "SELECT 1"}},
		{"quoted name with semicolon", `SELECT "a;b" FROM t; SELECT 2;`, []string{`SELECT "a;b" FROM t`, "SELECT 2"}},
		{"doubled double quote", `SELECT "a""; b" FROM t; X;`, []string{`SELECT "a""; b" FROM t`, "X"}},
		{"line comment hides semicolon", "SELECT 1 -- ; not here\n; SELECT 2;", []string{"SELECT 1", "SELECT 2"}},
		{"slash comment", "SELECT 1 // ;\n; SELECT 2;", []string{"SELECT 1", "SELECT 2"}},
		{"block comment inside", "SELECT /* ; */ 1; SELECT 2;", []string{"SELECT   1", "SELECT 2"}},
		{"comment marker in string", "SELECT '-- no', '/* no */' FROM t; SELECT 2;", []string{"SELECT '-- no', '/* no */' FROM t", "SELECT 2"}},
		{"dollar body", "CREATE FUNCTION f() RETURNS NULL ON NULL INPUT RETURNS int LANGUAGE java AS $$ int a = 1; return a; $$; SELECT 1;",
			[]string{"CREATE FUNCTION f() RETURNS NULL ON NULL INPUT RETURNS int LANGUAGE java AS $$ int a = 1; return a; $$", "SELECT 1"}},
		{"dollar body with quote", "CREATE FUNCTION f() AS $$ it's; $$; SELECT 1;", []string{"CREATE FUNCTION f() AS $$ it's; $$", "SELECT 1"}},
		{"batch", "BEGIN BATCH INSERT INTO t (a) VALUES (1); INSERT INTO t (a) VALUES (2); APPLY BATCH; SELECT 1;",
			[]string{"BEGIN BATCH INSERT INTO t (a) VALUES (1); INSERT INTO t (a) VALUES (2); APPLY BATCH", "SELECT 1"}},
		{"unlogged batch lower case", "begin unlogged batch insert into t (a) values (1); apply batch;", []string{"begin unlogged batch insert into t (a) values (1); apply batch"}},
		{"apply batch in string does not end", "BEGIN BATCH INSERT INTO t (a) VALUES ('APPLY BATCH;'); APPLY BATCH;", []string{"BEGIN BATCH INSERT INTO t (a) VALUES ('APPLY BATCH;'); APPLY BATCH"}},
		{"shell commands end at line", "CONSISTENCY ONE\nTRACING ON\nSELECT 1;", []string{"CONSISTENCY ONE", "TRACING ON", "SELECT 1"}},
		{"shell command with semicolon", "CONSISTENCY QUORUM; SELECT 1;", []string{"CONSISTENCY QUORUM", "SELECT 1"}},
		{"describe ends at line", "DESCRIBE KEYSPACES\nUSE ks;\nSELECT 1;", []string{"DESCRIBE KEYSPACES", "USE ks", "SELECT 1"}},
		{"shell command at eof", "SELECT 1; TRACING OFF", []string{"SELECT 1", "TRACING OFF"}},
		{"multi line statement", "SELECT *\n  FROM t\n WHERE a = 1;\n", []string{"SELECT *\n  FROM t\n WHERE a = 1"}},
		{"string spanning lines", "INSERT INTO t (a) VALUES ('a\nb;c'); SELECT 1;", []string{"INSERT INTO t (a) VALUES ('a\nb;c')", "SELECT 1"}},
		{"crlf", "SELECT 1;\r\nSELECT 2;\r\n", []string{"SELECT 1", "SELECT 2"}},
		{"unicode", "INSERT INTO t (a) VALUES ('héllo ☃;'); SELECT 1;", []string{"INSERT INTO t (a) VALUES ('héllo ☃;')", "SELECT 1"}},
		{"keyword begin as column", "SELECT begin FROM t; SELECT 2;", []string{"SELECT begin FROM t", "SELECT 2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := SplitStatements(c.src, SplitLimits{})
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range got {
				if s.Incomplete {
					t.Fatalf("incomplete %q", s.Text)
				}
			}
			if g := texts(got); strings.Join(g, "\x00") != strings.Join(c.want, "\x00") {
				t.Fatalf("got %q\nwant %q", g, c.want)
			}
		})
	}
}

func TestSplitStatements_Incomplete(t *testing.T) {
	for _, src := range []string{
		"SELECT 1",
		"SELECT 1; SELECT 'abc",
		"SELECT 1; SELECT \"abc",
		"SELECT 1; CREATE FUNCTION f() AS $$ body",
		"SELECT 1; SELECT /* never closed",
		"BEGIN BATCH INSERT INTO t (a) VALUES (1);",
		"/* only an open comment",
	} {
		got, err := SplitStatements(src, SplitLimits{})
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		if len(got) == 0 || !got[len(got)-1].Incomplete {
			t.Fatalf("%q: last statement not incomplete: %+v", src, got)
		}
	}
}

func TestSplitStatements_Lines(t *testing.T) {
	got, err := SplitStatements("\n-- c\nSELECT 1;\n\n/* a\nb */ SELECT 2;\nSELECT\n3;", SplitLimits{})
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, s := range got {
		lines = append(lines, s.Line)
	}
	if len(lines) != 3 || lines[0] != 3 || lines[1] != 6 || lines[2] != 7 {
		t.Fatalf("lines = %v (%q)", lines, texts(got))
	}
}

func TestSplitStatements_Caps(t *testing.T) {
	_, err := SplitStatements(strings.Repeat("SELECT 1;", 11), SplitLimits{MaxStatements: 10})
	if !errors.Is(err, ErrTooManyStatements) {
		t.Fatalf("too many: %v", err)
	}
	_, err = SplitStatements("SELECT '"+strings.Repeat("x", 5000)+"';", SplitLimits{MaxStatementBytes: 1000})
	if !errors.Is(err, ErrStatementTooLong) {
		t.Fatalf("too long: %v", err)
	}
	// An unterminated statement is capped as well.
	_, err = SplitStatements("SELECT "+strings.Repeat("x ", 5000), SplitLimits{MaxStatementBytes: 1000})
	if !errors.Is(err, ErrStatementTooLong) {
		t.Fatalf("too long open: %v", err)
	}
	if got, err := SplitStatements(strings.Repeat("SELECT 1;", 10), SplitLimits{MaxStatements: 10}); err != nil || len(got) != 10 {
		t.Fatalf("at the cap: %d, %v", len(got), err)
	}
}

func FuzzSplitStatements(f *testing.F) {
	for _, s := range []string{"SELECT 1;", "BEGIN BATCH x; APPLY BATCH;", "'a", "$$", "/*", "-- x", "TRACING ON\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		got, err := SplitStatements(src, SplitLimits{MaxStatements: 50, MaxStatementBytes: 4096})
		if err != nil {
			return
		}
		for _, s := range got {
			if strings.TrimSpace(s.Text) == "" || s.Line < 1 {
				t.Fatalf("bad statement %+v", s)
			}
		}
	})
}
