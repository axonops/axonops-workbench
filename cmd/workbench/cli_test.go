package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestCLICheck(t *testing.T) {
	ver := func() string { return "9.9.9" }
	cases := []struct {
		name    string
		args    []string
		handled bool
		code    int
		stdout  string
		stderr  string
	}{
		{"no arguments opens the window", nil, false, 0, "", ""},
		{"unrelated flags are left alone", []string{"--gtk-debug=all", "-probe-results", "x"}, false, 0, "", ""},
		{"plain words are left alone", []string{"workspace"}, false, 0, "", ""},
		{"-v", []string{"-v"}, true, 0, "AxonOps Workbench 9.9.9\n", ""},
		{"--version", []string{"--version"}, true, 0, "AxonOps Workbench 9.9.9\n", ""},
		{"-h", []string{"-h"}, true, 0, cliHelp, ""},
		{"--help", []string{"--help"}, true, 0, cliHelp, ""},
		{"help wins over a command", []string{"--list-workspaces", "--help"}, true, 0, cliHelp, ""},
		{"a command is refused", []string{"--list-workspaces"}, true, 2, "", cliNotAvailable},
		{"a command with a value is refused", []string{"--import-workspace=/etc/passwd"}, true, 2, "", cliNotAvailable},
		{"a command with its value after it is refused", []string{"--list-connections", "abc"}, true, 2, "", cliNotAvailable},
		{"one dash is a command too", []string{"-json"}, true, 2, "", cliNotAvailable},
		{"after a bare double dash", []string{"--", "x"}, false, 0, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, ok := cliCheck(c.args, ver)
			if ok != c.handled || res.code != c.code || res.stdout != c.stdout || res.stderr != c.stderr {
				t.Fatalf("got %+v handled=%v", res, ok)
			}
		})
	}
}

func TestCLICheck_VersionIsReadOnlyWhenAsked(t *testing.T) {
	called := false
	cliCheck([]string{"--help"}, func() string { called = true; return "" })
	cliCheck([]string{"--list-workspaces"}, func() string { called = true; return "" })
	cliCheck(nil, func() string { called = true; return "" })
	if called {
		t.Fatal("the version was read for something other than --version")
	}
}

func TestCLICheck_NoPathOrArgumentIsEchoed(t *testing.T) {
	res, _ := cliCheck([]string{"--import-workspace=/secret/place"}, func() string { return "1" })
	if strings.Contains(res.stdout+res.stderr, "/secret/place") {
		t.Fatal("an argument was echoed")
	}
}

func TestVersionFrom(t *testing.T) {
	for name, c := range map[string]struct{ json, want string }{
		"normal":    {`{"name":"x","version":"0.9.3"}`, "0.9.3"},
		"missing":   {`{"name":"x"}`, "unknown"},
		"not json":  {`nope`, "unknown"},
		"newline":   {"{\"version\":\"1\\n2\"}", "unknown"},
		"too long":  {`{"version":"` + strings.Repeat("1", 100) + `"}`, "unknown"},
		"not found": {"", "unknown"},
	} {
		fsys := fstest.MapFS{}
		if name != "not found" {
			fsys["package.json"] = &fstest.MapFile{Data: []byte(c.json)}
		}
		if got := versionFrom(fsys); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
