//go:build dev

package main

import "testing"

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
