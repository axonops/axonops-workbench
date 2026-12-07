package variables

import (
	"errors"
	"strings"
	"testing"
)

const (
	manifest = `[{"name":"host","scope":["workspace-all"]},{"name":"user","scope":["ws1"]},{"name":"user","scope":["workspace-all"]},{"name":"nested","scope":["workspace-all"]},{"name":"orphan","scope":["workspace-all"]}]`
	values   = `[{"name":"host","scope":["workspace-all"],"value":"db1.internal"},{"name":"user","scope":["ws1"],"value":"alice"},{"name":"user","scope":["workspace-all"],"value":"everyone"},{"name":"nested","scope":["workspace-all"],"value":"${host}:${nested}"},{"name":"undeclared","scope":["workspace-all"],"value":"x"}]`
)

func mustParse(t *testing.T) *Set {
	t.Helper()
	s, err := Parse(manifest, values)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestExpand(t *testing.T) {
	s := mustParse(t)
	tests := []struct {
		name, ws, in, want string
	}{
		{"no placeholder", "ws1", "plain", "plain"},
		{"a variable for all", "ws1", "${host}", "db1.internal"},
		{"inside text", "ws1", "a-${host}-b:9042", "a-db1.internal-b:9042"},
		{"workspace scope wins", "ws1", "${user}", "alice"},
		{"other workspace gets the all scope", "ws2", "${user}", "everyone"},
		{"no workspace gets the all scope only", "", "${user}", "everyone"},
		{"twice", "ws1", "${host}${host}", "db1.internal" + "db1.internal"},
		{"a value is resolved first, a cycle stays as written", "ws1", "${nested}", "db1.internal:${nested}"},
		{"unterminated is literal", "ws1", "a${host", "a${host"},
		{"empty braces are literal", "ws1", "a${}b", "a${}b"},
		{"dollar alone", "ws1", "$host $ {host}", "$host $ {host}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.Expand(tc.ws, tc.in)
			if err != nil || got != tc.want {
				t.Fatalf("got %q err %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestExpand_UnknownIsAnErrorWithTheNameOnly(t *testing.T) {
	s := mustParse(t)
	for _, in := range []string{"${nope}", "x${host}${nope}", "${orphan}", "${undeclared}", "${HOST}"} {
		_, err := s.Expand("ws1", in)
		var u *UnknownError
		if !errors.Is(err, ErrUnknown) || !errors.As(err, &u) {
			t.Fatalf("%q: %v", in, err)
		}
		if strings.Contains(err.Error(), "db1") {
			t.Errorf("error holds a value: %v", err)
		}
	}
	_, err := s.Expand("ws1", "${bad/name}")
	var u *UnknownError
	if !errors.As(err, &u) || u.Name != "bad/name" && u.Name != "" {
		t.Fatalf("%v", err)
	}
	_, err = s.Expand("ws1", "${"+strings.Repeat("a", 200)+"}")
	if !errors.As(err, &u) || u.Name != "" {
		t.Fatalf("a long name must not be echoed: %+v", u)
	}
	_, err = s.Expand("ws1", "${pa ss\n}")
	if !errors.As(err, &u) || u.Name != "" {
		t.Fatalf("an unplain name must not be echoed: %+v", u)
	}
}

func TestExpandKnown_LeavesTheRest(t *testing.T) {
	s := mustParse(t)
	got, err := s.ExpandKnown("ws1", "pw-${host}-${secret}-${")
	if err != nil || got != "pw-db1.internal-${secret}-${" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestExpand_NilAndEmptySets(t *testing.T) {
	var nilSet *Set
	if got, err := nilSet.Expand("w", "plain"); err != nil || got != "plain" {
		t.Fatal(got, err)
	}
	if _, err := nilSet.Expand("w", "${a}"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	s, err := Parse("", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Expand("w", "${a}"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
}

func TestExpand_Limits(t *testing.T) {
	s := mustParse(t)
	if _, err := s.Expand("ws1", strings.Repeat("a", MaxInput+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("long input: %v", err)
	}
	if _, err := s.Expand("ws1", strings.Repeat("${host}", MaxPlaceholders+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("many placeholders: %v", err)
	}
	// Large values repeated: bounded by the output cap.
	big := strings.Repeat("v", MaxValueLen)
	s2, err := Parse(`[{"name":"b","scope":["workspace-all"]}]`, `[{"name":"b","scope":["workspace-all"],"value":"`+big+`"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Expand("", strings.Repeat("${b}", 17)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("output cap: %v", err)
	}
	if got, err := s2.Expand("", strings.Repeat("${b}", 2)); err != nil || len(got) != 2*MaxValueLen {
		t.Errorf("two values: %d %v", len(got), err)
	}
}

func TestParse_Strict(t *testing.T) {
	ok := `[{"name":"a","scope":["workspace-all"]}]`
	okv := `[{"name":"a","scope":["workspace-all"],"value":"1"}]`
	bad := map[string][2]string{
		"manifest not json":       {`{`, okv},
		"values not json":         {ok, `[`},
		"manifest not a list":     {`{"name":"a"}`, okv},
		"trailing data":           {ok + `[]`, okv},
		"trailing garbage":        {ok + ` x`, okv},
		"value not a string":      {ok, `[{"name":"a","scope":["workspace-all"],"value":1}]`},
		"empty name":              {`[{"name":"","scope":["workspace-all"]}]`, okv},
		"brace in name":           {`[{"name":"a}b","scope":["workspace-all"]}]`, okv},
		"long name":               {`[{"name":"` + strings.Repeat("a", MaxNameLen+1) + `","scope":["workspace-all"]}]`, okv},
		"no scope":                {`[{"name":"a","scope":[]}]`, okv},
		"scope not a list":        {`[{"name":"a","scope":"workspace-all"}]`, okv},
		"empty scope item":        {`[{"name":"a","scope":[""]}]`, okv},
		"huge value":              {ok, `[{"name":"a","scope":["workspace-all"],"value":"` + strings.Repeat("v", MaxValueLen+1) + `"}]`},
		"nul in value":            {ok, `[{"name":"a","scope":["workspace-all"],"value":"a\u0000b"}]`},
		"document over the limit": {strings.Repeat(" ", MaxDocument+1) + ok, okv},
	}
	for name, c := range bad {
		if _, err := Parse(c[0], c[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	many := "[" + strings.Repeat(`{"name":"a","scope":["x"]},`, MaxVariables) + `{"name":"a","scope":["x"]}]`
	if _, err := Parse(many, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("too many entries: %v", err)
	}
	// The scope may be listed in any order in the two documents.
	s, err := Parse(`[{"name":"a","scope":["x","y"]}]`, `[{"name":"a","scope":["y","x"],"value":"1"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.Expand("x", "${a}"); err != nil || v != "1" {
		t.Errorf("scope order: %q %v", v, err)
	}
}

func nest(t *testing.T, defs ...[2]string) *Set {
	t.Helper()
	var m, v []string
	for _, d := range defs {
		m = append(m, `{"name":"`+d[0]+`","scope":["workspace-all"]}`)
		v = append(v, `{"name":"`+d[0]+`","scope":["workspace-all"],"value":"`+d[1]+`"}`)
	}
	s, err := Parse("["+strings.Join(m, ",")+"]", "["+strings.Join(v, ",")+"]")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestExpand_NestedValues(t *testing.T) {
	s := nest(t,
		[2]string{"a", "x-${b}-x"}, [2]string{"b", "${c}.${c}"}, [2]string{"c", "leaf"},
		[2]string{"self", "${self}!"},
		[2]string{"p", "${q}"}, [2]string{"q", "${p}"},
		[2]string{"half", "${c}:${undefined}"},
	)
	for in, want := range map[string]string{
		"${a}":     "x-leaf.leaf-x",
		"${self}":  "${self}!",
		"${p}":     "${p}",
		"${q}":     "${q}",
		"${half}":  "leaf:${undefined}",
		"${c}${a}": "leafx-leaf.leaf-x",
	} {
		got, err := s.Expand("ws1", in)
		if err != nil || got != want {
			t.Errorf("%s = %q (%v), want %q", in, got, err, want)
		}
	}
}

func TestExpand_NestedScopeFollowsTheWorkspace(t *testing.T) {
	s, err := Parse(
		`[{"name":"top","scope":["workspace-all"]},{"name":"leaf","scope":["ws1"]},{"name":"leaf","scope":["workspace-all"]}]`,
		`[{"name":"top","scope":["workspace-all"],"value":"[${leaf}]"},{"name":"leaf","scope":["ws1"],"value":"one"},{"name":"leaf","scope":["workspace-all"],"value":"all"}]`)
	if err != nil {
		t.Fatal(err)
	}
	for ws, want := range map[string]string{"ws1": "[one]", "ws2": "[all]", "": "[all]"} {
		if got, err := s.Expand(ws, "${top}"); err != nil || got != want {
			t.Errorf("%q: %q %v", ws, got, err)
		}
	}
}

func TestExpand_NestedValuesAreBounded(t *testing.T) {
	// A chain longer than the depth stops resolving at the depth.
	var defs [][2]string
	for i := 0; i < MaxDepth+4; i++ {
		defs = append(defs, [2]string{"n" + string(rune('a'+i)), "${n" + string(rune('a'+i+1)) + "}"})
	}
	defs = append(defs, [2]string{"n" + string(rune('a'+MaxDepth+4)), "end"})
	s := nest(t, defs...)
	got, err := s.Expand("", "${na}")
	if err != nil || strings.Contains(got, "end") || !strings.HasPrefix(got, "${n") {
		t.Errorf("depth: %q %v", got, err)
	}
	// A fan-out that would be exponential ends in an error, quickly.
	fan := strings.Repeat("${b}", 200)
	s = nest(t, [2]string{"a", fan}, [2]string{"b", strings.Repeat("${c}", 200)}, [2]string{"c", strings.Repeat("${d}", 200)}, [2]string{"d", "x"})
	if _, err := s.Expand("", "${a}"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("fan-out: %v", err)
	}
	// Many small variables hit the resolution budget.
	var many [][2]string
	body := ""
	for i := 0; i < 250; i++ {
		body += "${v" + string(rune('A'+i%26)) + string(rune('a'+i/26)) + "}"
	}
	for i := 0; i < 250; i++ {
		many = append(many, [2]string{"v" + string(rune('A'+i%26)) + string(rune('a'+i/26)), "1"})
	}
	many = append(many, [2]string{"all", body})
	s = nest(t, many...)
	if got, err := s.Expand("", strings.Repeat("${all}", 10)); err != nil && !errors.Is(err, ErrTooLarge) {
		t.Errorf("many: %q %v", got, err)
	}
}
