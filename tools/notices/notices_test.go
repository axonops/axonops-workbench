package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadModules(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, body string
		want       []module
		err        string
	}{
		{
			name: "deps and a replacement",
			body: "bin: go1.27\n\tpath\tx/cmd\n\tmod\tx\t(devel)\t\n\tdep\ta.io/one\tv1.0.0\th1:x\n\tdep\tb.io/two\tv0.1.0\th1:y\n\t=>\tc.io/two\tv0.2.0\th1:z\n\tbuild\t-tags=production\n",
			want: []module{{"a.io/one", "v1.0.0"}, {"c.io/two", "v0.2.0"}},
		},
		{name: "dep without a hash", body: "\tdep\ta.io/one\tv1.0.0\n", want: []module{{"a.io/one", "v1.0.0"}}},
		{name: "local replacement", body: "\tdep\ta.io/one\tv1.0.0\th1:x\n\t=>\t../one\t\t\n", err: "local folder"},
		{name: "replacement first", body: "\t=>\tc.io/two\tv0.2.0\th1:z\n", err: "without a dependency"},
		{name: "no deps", body: "bin: go1.27\n\tpath\tx/cmd\n", err: "no dependencies"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
			write(t, f, c.body)
			got, err := readModules(f)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("got %v, want %v", got, c.want)
				}
			}
		})
	}
}

func TestLicenceFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"LICENSE", "LICENCE.md", "COPYING", "NOTICE.txt", "LICENSE-MIT", "LICENSE.BSD", "README.md", "license.go", "notice_test.go", "licence.json", "licensing.go"} {
		write(t, filepath.Join(dir, n), n+"\r\n")
	}
	if err := os.Mkdir(filepath.Join(dir, "LICENSES"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := licenceFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range got {
		names = append(names, x.file)
		if strings.Contains(x.body, "\r") {
			t.Errorf("%s keeps CR", x.file)
		}
	}
	want := "COPYING LICENCE.md LICENSE LICENSE-MIT LICENSE.BSD NOTICE.txt"
	if strings.Join(names, " ") != want {
		t.Fatalf("got %q, want %q", strings.Join(names, " "), want)
	}
}

func TestNpmNotices(t *testing.T) {
	root := t.TempDir()
	nm := filepath.Join(root, "node_modules")
	write(t, filepath.Join(nm, "with-file", "package.json"), `{"name":"with-file","version":"1.0.0","license":"MIT"}`)
	write(t, filepath.Join(nm, "with-file", "LICENSE"), "MIT text")
	write(t, filepath.Join(nm, "field-only", "package.json"), `{"name":"field-only","version":"2.0.0","license":{"type":"ISC"}}`)
	write(t, filepath.Join(nm, "old-field", "package.json"), `{"name":"old-field","version":"0.1.0","licenses":[{"type":"MIT"},{"type":"GPL-2.0"}]}`)
	write(t, filepath.Join(nm, "readme", "package.json"), `{"name":"readme","version":"0.1.0"}`)
	write(t, filepath.Join(nm, "readme", "README.md"), "# readme\n\nUsage\n-----\n\nx\n\nLicense\n-------\n\n(MIT License)\n\nCopyright 2013, Someone\n\n## Other\n\nnot this\n")
	write(t, filepath.Join(nm, "@scope", "pkg", "package.json"), `{"name":"@scope/pkg","version":"3.0.0","license":"Apache-2.0"}`)
	write(t, filepath.Join(nm, "with-file", "node_modules", "dup", "package.json"), `{"name":"field-only","version":"2.0.0","license":"ISC"}`)

	list := filepath.Join(root, "bundle-packages.txt")
	write(t, list, "node_modules/with-file\nnode_modules/field-only\nnode_modules/old-field\nnode_modules/readme\nnode_modules/with-file/node_modules/dup\n\n")
	staged := filepath.Join(root, "embedded", "node_modules")
	write(t, filepath.Join(staged, "with-file", "dist", "x.js"), "")
	write(t, filepath.Join(staged, "@scope", "pkg", "dist", "y.js"), "")

	dirs, err := npmFolders(list, root, staged, nm)
	if err != nil {
		t.Fatal(err)
	}
	es, err := npmNotices(dirs)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]entry{}
	var order []string
	for _, e := range es {
		got[e.name] = e
		order = append(order, e.name)
	}
	if strings.Join(order, " ") != "@scope/pkg field-only old-field readme with-file" {
		t.Fatalf("order = %v", order)
	}
	if e := got["with-file"]; len(e.texts) != 1 || e.texts[0].body != "MIT text\n" || e.note != "License: MIT" {
		t.Errorf("with-file = %+v", e)
	}
	if e := got["field-only"]; e.note != "License: ISC (the package has no licence file)" {
		t.Errorf("field-only note = %q", e.note)
	}
	if e := got["old-field"]; !strings.HasPrefix(e.note, "License: MIT OR GPL-2.0") {
		t.Errorf("old-field note = %q", e.note)
	}
	e := got["readme"]
	if len(e.texts) != 1 || !strings.Contains(e.texts[0].body, "Copyright 2013, Someone") || strings.Contains(e.texts[0].body, "not this") {
		t.Errorf("readme = %+v", e)
	}

	write(t, filepath.Join(nm, "bare", "package.json"), `{"name":"bare","version":"1.0.0"}`)
	if _, err := npmNotices([]string{filepath.Join(nm, "bare")}); err == nil || !strings.Contains(err.Error(), "bare@1.0.0") {
		t.Fatalf("bare: err = %v", err)
	}
	if _, err := npmNotices([]string{filepath.Join(nm, "missing")}); err == nil {
		t.Fatal("missing folder: no error")
	}
}

func TestVendoredNotices(t *testing.T) {
	root := t.TempDir()
	ext := filepath.Join(root, "external")
	write(t, filepath.Join(ext, "a.js"), "/*! Copyright 2012, A\n * Licensed under MIT */\ncode()")
	write(t, filepath.Join(ext, "lib", "b.js"), "// b v1\n// (c) B, MIT License\ncode()")
	write(t, filepath.Join(ext, "c.js"), "/* just a comment */\ncode()")
	write(t, filepath.Join(ext, "style.css"), "/* not a script */")
	list := filepath.Join(root, "vendored.txt")
	write(t, list, "# comment\n\nexternal/c.js\tC lib\tMIT\thttps://example.com/c\n")

	known, err := readKnown(list)
	if err != nil {
		t.Fatal(err)
	}
	es, err := vendoredNotices(ext, known)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 || es[0].name != "external/a.js" || es[1].name != "external/c.js" || es[2].name != "external/lib/b.js" {
		t.Fatalf("entries = %+v", es)
	}
	if !strings.Contains(es[1].note, "License: MIT") || !strings.Contains(es[1].note, "https://example.com/c") {
		t.Errorf("c.js note = %q", es[1].note)
	}
	if !strings.Contains(es[2].texts[0].body, "(c) B, MIT License") {
		t.Errorf("b.js = %q", es[2].texts[0].body)
	}

	if _, err := vendoredNotices(ext, map[string][3]string{}); err == nil || !strings.Contains(err.Error(), "external/c.js") {
		t.Fatalf("unlisted: err = %v", err)
	}
	write(t, list, "external/c.js\tonly two\n")
	if _, err := readKnown(list); err == nil {
		t.Fatal("bad line: no error")
	}
}

func TestRender(t *testing.T) {
	g := []entry{{name: "a.io/one", version: "v1.0.0", texts: []text{{file: "LICENSE", body: "L\n"}}}}
	n := []entry{{name: "pkg", version: "1.0.0", note: "License: MIT"}}
	out := string(render(g, n, nil))
	for _, want := range []string{"Go modules (1)", "a.io/one v1.0.0", "LICENSE:\n\nL\n", "npm packages (1)", "pkg 1.0.0", "License: MIT\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Vendored scripts") {
		t.Error("empty section rendered")
	}
	if out != string(render(g, n, nil)) {
		t.Error("output is not stable")
	}
}
