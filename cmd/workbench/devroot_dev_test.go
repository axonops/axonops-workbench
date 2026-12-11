//go:build dev

package main

import (
	"slices"
	"testing"
)

func TestDevRoot_DevBuildHonoursEnvironment(t *testing.T) {
	t.Setenv(devRootEnv, "/home/testuser/src")
	if got := devRoot(); got != "/home/testuser/src" {
		t.Fatalf("devRoot() = %q", got)
	}
}

func TestDevTools_DevBuildHasThemOn(t *testing.T) {
	if !devBuild || !devToolsEnabled || !mainWindowOptions().DevToolsEnabled {
		t.Fatal("a dev build has the web inspector off")
	}
}

func TestDevBrowserArgs_DevBuildOpensTheDebugPort(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  []string
	}{
		{"9222", []string{"--remote-debugging-port=9222"}},
		{"", nil},
		{"80", nil},
		{"70000", nil},
		{"9222 --no-sandbox", nil},
	} {
		t.Setenv(debugPortEnv, tc.value)
		if got := devBrowserArgs(); !slices.Equal(got, tc.want) {
			t.Errorf("%s=%q: devBrowserArgs() = %q, want %q", debugPortEnv, tc.value, got, tc.want)
		}
	}
}
