package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

func TestTunnelPorts_UnknownTunnel(t *testing.T) {
	m := sshtunnel.NewManager(nil)
	defer m.Shutdown()
	if _, err := (tunnelPorts{m}).LocalPort(context.Background(), "nope"); err == nil {
		t.Fatal("unknown tunnel resolved")
	}
}

var _ cqlai.TunnelSource = tunnelPorts{}

func TestNewCQLDriver_FolderIsOutsideEveryFilesRoot(t *testing.T) {
	tempDir, err := os.MkdirTemp("", tempPrefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })
	base := t.TempDir()
	// The same roots main registers, with the real temp folder as the
	// webview-writable one.
	roots := files.DefaultRoots(runtime.GOOS, true, "", base, filepath.Join(base, "logs"), tempDir)

	drv, home, cleanup, err := newCQLDriver(roots)
	if err != nil {
		t.Fatal(err)
	}
	if drv == nil {
		t.Fatal("no driver")
	}
	if root, in := insideAnyRoot(home, roots); in {
		t.Fatalf("driver folder %q is inside the files root %q", home, root)
	}
	if home == tempDir || strings.HasPrefix(home, tempDir+string(filepath.Separator)) {
		t.Fatalf("driver folder %q is in the webview temp folder %q", home, tempDir)
	}
	// A folder left by a killed run is swept like the temp folder's.
	if !isTempDirName(filepath.Base(home)) {
		t.Fatalf("%q would not be swept when stale", filepath.Base(home))
	}
	fi, err := os.Stat(home)
	if err != nil || fi.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Fatalf("private folder mode: %v, %v", fi, err)
	}
	cleanup()
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("folder left behind: %v", err)
	}
}

func TestNewCQLDriver_RefusesAFolderInsideARoot(t *testing.T) {
	// A root that contains the system temp folder would contain the driver's.
	roots := []files.RootSpec{{Name: files.RootTemp, Dir: filepath.Dir(os.TempDir())}}
	if _, _, _, err := newCQLDriver(roots); err == nil {
		t.Fatal("a driver folder inside a files root was accepted")
	}
	roots = []files.RootSpec{{Name: files.RootTemp, Dir: os.TempDir()}}
	if _, _, _, err := newCQLDriver(roots); err == nil {
		t.Fatal("a driver folder inside a files root was accepted")
	}
}

func TestInsideAnyRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "rootsibling"), 0o700); err != nil {
		t.Fatal(err)
	}
	roots := []files.RootSpec{{Name: "r", Dir: root}, {Name: "none"}, {Name: "gone", Dir: filepath.Join(base, "missing")}}
	cases := []struct {
		dir  string
		want bool
	}{
		{root, true},
		{filepath.Join(root, "sub"), true},
		{filepath.Join(root, "not", "yet", "there"), true},
		{filepath.Join(root, "..", "root", "sub"), true},
		{filepath.Join(base, "rootsibling"), false},
		{base, false},
		{filepath.Join(base, "missing", "x"), true},
	}
	for _, tc := range cases {
		if _, in := insideAnyRoot(tc.dir, roots); in != tc.want {
			t.Errorf("insideAnyRoot(%q) = %v, want %v", tc.dir, in, tc.want)
		}
	}
	// A link into the root does not hide it.
	link := filepath.Join(base, "link")
	if err := os.Symlink(root, link); err == nil {
		if _, in := insideAnyRoot(filepath.Join(link, "sub"), roots); !in {
			t.Error("a path through a link into the root was not seen as inside")
		}
	}
}
