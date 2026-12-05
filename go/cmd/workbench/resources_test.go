package main

import (
	"path/filepath"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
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
	bundle := filepath.Join("A.app", "Contents")
	if got, want := creditsPath(true, "", filepath.Join(bundle, "MacOS")), filepath.Join(bundle, "Resources", "data", "credits.db"); got != want {
		t.Fatalf("app bundle: got %s, want %s", got, want)
	}
}

func TestDataBase_IsWhatTheDefaultWorkspacesFolderHangsFrom(t *testing.T) {
	sep := string(filepath.Separator)
	home, src := filepath.Join(sep, "home", "me"), filepath.Join(sep, "src")
	for _, packaged := range []bool{true, false} {
		for _, goos := range []string{"linux", "windows", "darwin"} {
			base := config.ResolveBase(goos, packaged, home, src)
			roots := files.DefaultRoots(goos, packaged, src, home, "logs", "tmp")
			if got := dataBase(roots); got != base {
				t.Errorf("%s packaged=%v: got %q, want %q", goos, packaged, got, base)
			}
		}
	}
}

func TestDataBase_EmptyWithoutTheDefaultLayout(t *testing.T) {
	for name, roots := range map[string][]files.RootSpec{
		"none":        nil,
		"no root":     {{Name: files.RootLogs, Dir: "/x/data/workspaces"}},
		"other name":  {{Name: files.RootWorkspaces, Dir: "/x/data/ws"}},
		"not in data": {{Name: files.RootWorkspaces, Dir: "/x/other/workspaces"}},
	} {
		if got := dataBase(roots); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}
