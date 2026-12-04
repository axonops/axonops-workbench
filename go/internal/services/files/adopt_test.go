package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdoptFolder_GrantBecomesARootOfExactlyThatFolder(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	picked := filepath.Join(e.out, "chosen")
	if err := os.MkdirAll(picked, 0o700); err != nil {
		t.Fatal(err)
	}
	e.outside("sibling.txt", "not reachable")
	g := e.pickFolder(picked)
	err := e.svc.AdoptFolder(ctx, g.Token, "wsr_abc")
	if err != nil {
		t.Fatal(err)
	}
	if dir, _ := e.m.RootDir("wsr_abc"); dir != picked {
		t.Fatalf("dir = %q, want %q", dir, picked)
	}
	if err := e.svc.WriteText(ctx, "wsr_abc", "a/b.txt", "hi"); err == nil {
		t.Fatal("write into a missing sub-folder worked")
	}
	if err := e.svc.Mkdir(ctx, "wsr_abc", "a"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.WriteText(ctx, "wsr_abc", "a/b.txt", "hi"); err != nil {
		t.Fatal(err)
	}
	if got := e.read(filepath.Join(picked, "a", "b.txt")); got != "hi" {
		t.Fatalf("content = %q", got)
	}
	if _, err := e.svc.ReadText(ctx, "wsr_abc", "../sibling.txt"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("parent reachable: %v", err)
	}
	if _, err := e.svc.ReadText(ctx, "wsr_abc", "../chosen/a/b.txt"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("dot-dot accepted: %v", err)
	}
	// single use
	if err := e.svc.AdoptFolder(ctx, g.Token, "wsr_def"); !errors.Is(err, ErrGrant) {
		t.Fatalf("second use: %v", err)
	}
}

func TestAdoptFolder_RefusesWrongKindBadNameAndDuplicate(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	f := e.outside("f.txt", "x")
	e.dlg.answers = [][]string{{f}}
	gs, err := e.m.ChooseOpenFile(ctx, ChooseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AdoptFolder(ctx, gs[0].Token, "wsr_x"); !errors.Is(err, ErrGrant) {
		t.Fatalf("file grant: %v", err)
	}
	g := e.pickFolder(e.out)
	if err := e.svc.AdoptFolder(ctx, g.Token, "../x"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("bad name: %v", err)
	}
	g = e.pickFolder(e.out)
	if err := e.svc.AdoptFolder(ctx, g.Token, "ws"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("duplicate name: %v", err)
	}
}

func TestRestoreFolder_DoesNotCreateAMissingFolderAndDropIsLimited(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	gone := filepath.Join(e.out, "unmounted")
	if err := e.m.RestoreRoot("wsr_gone", gone); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.WriteText(ctx, "wsr_gone", "x.txt", "y"); err == nil {
		t.Fatal("write into a missing root worked")
	}
	if _, err := os.Lstat(gone); !os.IsNotExist(err) {
		t.Fatal("the missing folder was created")
	}
	if err := e.m.RestoreRoot("wsr_rel", "relative/dir"); err == nil {
		t.Fatal("relative folder accepted")
	}
	if err := e.m.RemoveRoot("wsr_gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ReadText(ctx, "wsr_gone", "x"); !errors.Is(err, ErrUnknownRoot) {
		t.Fatalf("after drop: %v", err)
	}
	if err := e.m.RemoveRoot("ws"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("built-in root dropped: %v", err)
	}
	if err := e.m.RemoveRoot("nope"); !errors.Is(err, ErrUnknownRoot) {
		t.Fatalf("unknown: %v", err)
	}
	for _, err := range []error{e.m.RemoveRoot("ws"), e.m.RestoreRoot("wsr_rel", "relative/dir")} {
		if err != nil && strings.Contains(err.Error(), e.dir) {
			t.Fatalf("error leaks a path: %v", err)
		}
	}
}

func TestAdoptFolder_AppFoldersAreRefused(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "base", "data", "workspaces")
	cfg := filepath.Join(dir, "base", "config")
	for _, d := range []string{data, cfg, filepath.Join(dir, "other")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dlg := &fakeDialogs{}
	m, err := NewManager([]RootSpec{{Name: "workspaces", Dir: data}}, WithDialogs(dlg), WithProtected(cfg))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, p := range map[string]string{
		"config":         cfg,
		"data root":      data,
		"base (holds)":   filepath.Join(dir, "base"),
		"link to config": linkTo(t, dir, cfg),
	} {
		dlg.answers = [][]string{{p}}
		gs, err := m.ChooseFolder(ctx, ChooseOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := m.AdoptFolder(ctx, gs[0].Token, "wsr_x"); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
		m.dialogCooldownEnd = time.Time{}
	}
	dlg.answers = [][]string{{filepath.Join(dir, "other")}}
	gs, err := m.ChooseFolder(ctx, ChooseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AdoptFolder(ctx, gs[0].Token, "wsr_ok"); err != nil {
		t.Fatalf("an unrelated folder: %v", err)
	}
}

func linkTo(t *testing.T, dir, target string) string {
	t.Helper()
	l := filepath.Join(dir, "link")
	if err := os.Symlink(target, l); err != nil {
		t.Skip("no symlinks")
	}
	return l
}
