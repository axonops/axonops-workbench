//go:build !dev

package main

import "testing"

func TestDevRoot_ReleaseBuildIgnoresEnvironment(t *testing.T) {
	t.Setenv(devRootEnv, "/home/testuser/elsewhere")
	if got := devRoot(); got != "" {
		t.Fatalf("devRoot() = %q, want empty in a build without the dev tag", got)
	}
}

func TestDevTools_ReleaseBuildHasThemOff(t *testing.T) {
	if devBuild || devToolsEnabled || mainWindowOptions().DevToolsEnabled || introWindowOptions().DevToolsEnabled {
		t.Fatal("a build without the dev tag has the web inspector on")
	}
}

func TestDevBrowserArgs_ReleaseBuildIgnoresEnvironment(t *testing.T) {
	t.Setenv("AXONOPS_WORKBENCH_DEBUG_PORT", "9222")
	if got := devBrowserArgs(); got != nil {
		t.Fatalf("devBrowserArgs() = %q, want none in a build without the dev tag", got)
	}
}
