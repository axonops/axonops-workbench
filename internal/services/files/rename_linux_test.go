//go:build linux

package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRenameNoReplaceFallback(t *testing.T) {
	e := newEnv(t, Limits{})
	e.put("a.txt", "a")
	e.put("b.txt", "b")
	e.put("d/x", "x")
	r, err := os.OpenRoot(e.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := renameNoReplaceFallback(r, "a.txt", "b.txt"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("file onto file = %v, want ErrExist", err)
	}
	if err := renameNoReplaceFallback(r, "a.txt", "c.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Lstat("a.txt"); !errors.Is(err, fs.ErrNotExist) || e.read(filepath.Join(e.ws, "c.txt")) != "a" {
		t.Fatal("link fallback did not move the file")
	}
	if err := renameNoReplaceFallback(r, "d", "b.txt"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("dir onto file = %v, want ErrExist", err)
	}
	if err := renameNoReplaceFallback(r, "d", "e"); err != nil {
		t.Fatal(err)
	}
}
