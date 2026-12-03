package main

import (
	"path/filepath"
	"testing"
)

func TestKnownHostsPath_IsBesideConfig(t *testing.T) {
	cfg := filepath.Join("base", "config", "app-config.cfg")
	if got, want := knownHostsPath(cfg), filepath.Join("base", "config", "ssh_known_hosts"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestCreditsPath(t *testing.T) {
	if got, want := creditsPath(false, "src", "exe"), filepath.Join("src", "data", "credits.db"); got != want {
		t.Fatalf("dev: got %s, want %s", got, want)
	}
	if got, want := creditsPath(true, "", "exe"), filepath.Join("exe", "data", "credits.db"); got != want {
		t.Fatalf("packaged: got %s, want %s", got, want)
	}
}
