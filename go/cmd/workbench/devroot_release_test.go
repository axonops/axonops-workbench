//go:build !dev

package main

import "testing"

func TestDevRoot_ReleaseBuildIgnoresEnvironment(t *testing.T) {
	t.Setenv(devRootEnv, "/home/testuser/elsewhere")
	if got := devRoot(); got != "" {
		t.Fatalf("devRoot() = %q, want empty in a build without the dev tag", got)
	}
}
