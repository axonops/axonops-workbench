package nodescan

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

var update = flag.Bool("update", false, "lower baseline.json to the current counts (never raises)")

var initBaseline = flag.Bool("init", false, "write baseline.json from the current counts, raising allowed (first creation only)")

const baselineFile = "baseline.json"

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "renderer")); err != nil {
		t.Fatalf("renderer/ not found under %s: %v", root, err)
	}
	return root
}

func readBaseline(t *testing.T) Counts {
	t.Helper()
	b, err := os.ReadFile(baselineFile)
	if err != nil {
		t.Fatal(err)
	}
	var c Counts
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatalf("%s: %v", baselineFile, err)
	}
	return c
}

// TestBaseline fails when the renderer uses more Node than the baseline allows.
func TestBaseline(t *testing.T) {
	now, err := Scan(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	base := readBaseline(t)

	if *update || *initBaseline {
		if bad := Excess(base, now); len(bad) > 0 && !*initBaseline {
			t.Fatalf("-update only lowers the baseline; these went up:\n%v", bad)
		}
		b, err := json.MarshalIndent(now, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(baselineFile, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("baseline written: %v", now.Totals())
		return
	}

	if bad := Excess(base, now); len(bad) > 0 {
		t.Errorf("the renderer uses more Node than the baseline allows (#1108). Remove the new uses; the baseline only shrinks:")
		for _, l := range bad {
			t.Errorf("  %s", l)
		}
	}
	if Lowered(base, now) {
		t.Logf("counts went down: lower the baseline with: go test ./internal/nodescan -run TestBaseline -update (totals now %v, baseline %v)", now.Totals(), base.Totals())
	}
}

func TestScan_CountsEachKindAndSkipsExcluded(t *testing.T) {
	root := t.TempDir()
	put := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("renderer/js/a.js", "const A = require('a'), B = require('b')\nFS.readFileSync(x); FS.existsSync(y); FS.promises.readFile(z)\nif (window.__goIPC !== undefined) {}\n")
	put("renderer/views/v.html", `<webview src="x"></webview> <div id="webview-box"></div> document.createElement('webview')`)
	put("custom_modules/renderer/m.js", "require('x')\nconst unrequired = 1; prerequire(2)")
	put("renderer/js/external/lib.js", "require('skipped'); FS.xSync()")
	put("renderer/js/node_modules/p/i.js", "require('skipped')")
	put("renderer/.hidden/h.js", "require('skipped')")
	put("custom_modules/main/main.js", "require('not scanned')")
	put("renderer/styles/s.css", "require( FS.aSync(")

	got, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	want := Counts{
		"renderer/js/a.js":             {"require": 2, "fs_sync": 2, "go_ipc": 1},
		"renderer/views/v.html":        {"webview": 2},
		"custom_modules/renderer/m.js": {"require": 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestExcess_NewFilesAndRaisedCountsFail(t *testing.T) {
	base := Counts{"a.js": {"require": 2}, "b.js": {"fs_sync": 1}}
	tests := []struct {
		name string
		now  Counts
		want []string
	}{
		{"same", Counts{"a.js": {"require": 2}, "b.js": {"fs_sync": 1}}, nil},
		{"lower", Counts{"a.js": {"require": 1}}, nil},
		{"raised", Counts{"a.js": {"require": 3}}, []string{"a.js: require 2 -> 3"}},
		{"new kind in a known file", Counts{"b.js": {"fs_sync": 1, "webview": 1}}, []string{"b.js: webview 0 -> 1"}},
		{"new file", Counts{"c.js": {"go_ipc": 4}}, []string{"c.js: go_ipc 0 -> 4"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Excess(base, tt.now)
			sort.Strings(got)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLowered(t *testing.T) {
	base := Counts{"a.js": {"require": 2}}
	if Lowered(base, Counts{"a.js": {"require": 2}}) {
		t.Error("equal counts reported as lowered")
	}
	if !Lowered(base, Counts{"a.js": {"require": 1}}) || !Lowered(base, Counts{}) {
		t.Error("lower counts not reported")
	}
}
