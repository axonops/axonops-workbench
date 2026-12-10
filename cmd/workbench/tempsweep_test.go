package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsTempDirName(t *testing.T) {
	for name, want := range map[string]bool{
		"axonops-workbench-123456": true, "axonops-workbench-": false, "axonops-workbench-12a": false,
		"axonops-workbench-1/..": false, "other-123": false, "axonops-workbench": false,
	} {
		if got := isTempDirName(name); got != want {
			t.Errorf("isTempDirName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestSweepStaleTempDirs(t *testing.T) {
	parent := t.TempDir()
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(parent, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := mk("axonops-workbench-111", 2*time.Hour)
	fresh := mk("axonops-workbench-222", 5*time.Minute)
	other := mk("something-else-333", 2*time.Hour)
	odd := mk("axonops-workbench-44x", 2*time.Hour)
	// A link named like a temp folder is left alone, with what it points at.
	target := mk("target", 2*time.Hour)
	link := filepath.Join(parent, "axonops-workbench-555")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks:", err)
	}
	if err := os.Chtimes(target, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}

	if n := sweepStaleTempDirs(parent, time.Now()); n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Error("stale folder was kept")
	}
	for _, p := range []string{fresh, other, odd, target, link} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}
}
