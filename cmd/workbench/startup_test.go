package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEnsureConfigDir_CreatesPrivateDirs(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".axonops-workbench", "config", "app-config.cfg")
	if err := ensureConfigDir(path); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // POSIX modes do not apply
	}
	for _, d := range []string{filepath.Join(root, ".axonops-workbench"), filepath.Dir(path)} {
		fi, err := os.Stat(d)
		if err != nil || !fi.IsDir() {
			t.Fatalf("%s: %v", d, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o700 {
			t.Errorf("%s mode = %o, want 700", d, perm)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("config file must not be created: %v", err)
	}
}

func TestEnsureConfigDir_ExistingDirUntouched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	dir := filepath.Join(t.TempDir(), "config")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "app-config.cfg")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureConfigDir(marker); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o755 {
		t.Errorf("existing mode changed to %o", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(marker); string(b) != "x" {
		t.Error("existing file changed")
	}
}

func TestEnsureConfigDir_ParentIsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureConfigDir(filepath.Join(file, "config", "app-config.cfg")); err == nil {
		t.Fatal("expected an error")
	}
}
