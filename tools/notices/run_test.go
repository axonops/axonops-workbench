package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary stands in for the go command when NOTICES_FAKE_GO is set:
// it prints that file for `list -m -json all`, or fails with NOTICES_FAKE_FAIL.
func TestMain(m *testing.M) {
	if out := os.Getenv("NOTICES_FAKE_GO"); out != "" {
		if msg := os.Getenv("NOTICES_FAKE_FAIL"); msg != "" {
			fmt.Fprint(os.Stderr, msg)
			os.Exit(1)
		}
		if strings.Join(os.Args[1:], " ") != "list -m -json all" {
			fmt.Fprintf(os.Stderr, "unexpected args %q", os.Args[1:])
			os.Exit(2)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			os.Exit(3)
		}
		os.Stdout.Write(b)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeGo(t *testing.T, listing string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "list.json")
	write(t, f, listing)
	t.Setenv("NOTICES_FAKE_GO", f)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func jsonPath(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }

func TestGoNotices(t *testing.T) {
	cache := t.TempDir()
	one := filepath.Join(cache, "one")
	two := filepath.Join(cache, "two")
	reuse := filepath.Join(cache, "reuse")
	bare := filepath.Join(cache, "bare")
	write(t, filepath.Join(one, "LICENSE"), "one licence")
	write(t, filepath.Join(two, "COPYING"), "two licence")
	write(t, filepath.Join(reuse, "LICENSES", "MIT.txt"), "reuse licence")
	write(t, filepath.Join(bare, "license.go"), "package bare")
	listing := fmt.Sprintf(`{"Path":"x","Main":true,"Dir":"."}
{"Path":"a.io/one","Version":"v1.0.0","Dir":"%s"}
{"Path":"b.io/two","Version":"v0.1.0","Replace":{"Path":"c.io/two","Version":"v0.2.0","Dir":"%s"}}
{"Path":"r.io/reuse","Version":"v1.0.0","Dir":"%s"}
{"Path":"d.io/bare","Version":"v1.0.0","Dir":"%s"}
{"Path":"e.io/uncached","Version":"v1.0.0"}
`, jsonPath(one), jsonPath(two), jsonPath(reuse), jsonPath(bare))
	goCmd := fakeGo(t, listing)

	t.Run("found, replaced and REUSE folders", func(t *testing.T) {
		es, err := goNotices(goCmd, ".", []module{{"c.io/two", "v0.2.0"}, {"a.io/one", "v1.0.0"}, {"r.io/reuse", "v1.0.0"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(es) != 3 || es[0].name != "a.io/one" || es[1].name != "c.io/two" || es[2].name != "r.io/reuse" {
			t.Fatalf("entries = %+v", es)
		}
		if es[2].texts[0].file != "LICENSES/MIT.txt" {
			t.Errorf("reuse file = %q", es[2].texts[0].file)
		}
	})
	t.Run("no licence file, license.go does not count", func(t *testing.T) {
		_, err := goNotices(goCmd, ".", []module{{"d.io/bare", "v1.0.0"}})
		if err == nil || !strings.Contains(err.Error(), "d.io/bare@v1.0.0") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("not in the module cache", func(t *testing.T) {
		_, err := goNotices(goCmd, ".", []module{{"e.io/uncached", "v1.0.0"}})
		if err == nil || !strings.Contains(err.Error(), "build first") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("not in the build list", func(t *testing.T) {
		if _, err := goNotices(goCmd, ".", []module{{"a.io/one", "v9.9.9"}}); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("go command fails", func(t *testing.T) {
		t.Setenv("NOTICES_FAKE_FAIL", "no cache")
		_, err := goNotices(goCmd, ".", []module{{"a.io/one", "v1.0.0"}})
		if err == nil || !strings.Contains(err.Error(), "no cache") || !strings.Contains(err.Error(), "module cache") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("bad JSON", func(t *testing.T) {
		bad := fakeGo(t, "{not json")
		if _, err := goNotices(bad, ".", []module{{"a.io/one", "v1.0.0"}}); err == nil {
			t.Fatal("no error")
		}
	})
}

func TestRunIsStable(t *testing.T) {
	root := t.TempDir()
	mod := filepath.Join(root, "cache", "one")
	write(t, filepath.Join(mod, "LICENSE"), "one licence\r\n")
	goCmd := fakeGo(t, fmt.Sprintf(`{"Path":"a.io/one","Version":"v1.0.0","Dir":"%s"}`, jsonPath(mod)))
	modules := filepath.Join(root, "go-modules.txt")
	write(t, modules, "bin: go1.27\r\n\tdep\ta.io/one\tv1.0.0\th1:x\r\n")
	nm := filepath.Join(root, "node_modules")
	write(t, filepath.Join(nm, "p", "package.json"), `{"name":"p","version":"1.0.0","license":"MIT"}`)
	list := filepath.Join(root, "bundle-packages.txt")
	write(t, list, "node_modules/p\n")
	ext := filepath.Join(root, "js", "external")
	write(t, filepath.Join(ext, "v.js"), "\ufeff/*! (c) V, MIT */\nx()")

	var outs [][]byte
	for i := 0; i < 2; i++ {
		out := filepath.Join(root, fmt.Sprintf("out%d.txt", i))
		err := run([]string{"-go", goCmd, "-modules", modules, "-npm", list, "-root", root,
			"-node-modules", nm, "-vendored", ext + string(filepath.Separator), "-out", out})
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, b)
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Fatal("two runs differ")
	}
	got := string(outs[0])
	for _, want := range []string{"a.io/one v1.0.0", "one licence\n", "p 1.0.0", "external/v.js", "(c) V, MIT"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(got, "\r") {
		t.Error("output has CR")
	}
	if err := run([]string{"-out", filepath.Join(root, "x")}); err == nil {
		t.Error("missing -modules: no error")
	}
}
