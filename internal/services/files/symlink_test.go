package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSymlink_DirectoryEscape(t *testing.T) {
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "top secret")
	e.symlink(e.out, "link")
	ctx := context.Background()

	_, err := e.m.ReadFile(ctx, "ws", "link/secret.txt")
	wantErr(t, err, ErrInvalidPath)
	wantErr(t, e.m.WriteFile(ctx, "ws", "link/new.txt", []byte("x")), ErrInvalidPath)
	wantErr(t, e.m.WriteFile(ctx, "ws", "link/secret.txt", []byte("x")), ErrInvalidPath)
	wantErr(t, e.m.AppendFile(ctx, "ws", "link/secret.txt", []byte("x")), ErrInvalidPath)
	wantErr(t, e.m.Mkdir(ctx, "ws", "link/sub"), ErrInvalidPath)
	wantErr(t, e.m.Remove(ctx, "ws", "link/secret.txt"), ErrInvalidPath)
	wantErr(t, e.m.RemoveTree(ctx, "ws", "link/secret.txt"), ErrInvalidPath)
	wantErr(t, e.m.Copy(ctx, "ws", "link/secret.txt", "copy"), ErrInvalidPath)
	e.put("in.txt", "in")
	wantErr(t, e.m.Copy(ctx, "ws", "in.txt", "link/copy"), ErrInvalidPath)
	wantErr(t, e.m.Rename(ctx, "ws", "in.txt", "link/moved"), ErrInvalidPath)
	_, err = e.m.List(ctx, "ws", "link")
	if err == nil {
		t.Fatal("listing through an escaping link succeeded")
	}
	if got := e.read(secret); got != "top secret" {
		t.Fatalf("outside file changed: %q", got)
	}
	if entries, _ := os.ReadDir(e.out); len(entries) != 1 {
		t.Fatalf("outside folder was written to: %v", entries)
	}
}

func TestSymlink_FinalComponentIsNeverFollowed(t *testing.T) {
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "top secret")
	e.put("real.txt", "real")
	e.symlink(secret, "to-outside")
	e.symlink(filepath.Join(e.ws, "real.txt"), "to-inside")
	ctx := context.Background()

	for _, name := range []string{"to-outside", "to-inside"} {
		_, err := e.m.ReadFile(ctx, "ws", name)
		wantErr(t, err, ErrNotRegular)
		wantErr(t, e.m.WriteFile(ctx, "ws", name, []byte("x")), ErrNotRegular)
		wantErr(t, e.m.AppendFile(ctx, "ws", name, []byte("x")), ErrNotRegular)
		info, err := e.m.Stat(ctx, "ws", name)
		if err != nil || info.Kind != KindSymlink {
			t.Fatalf("Stat(%s) = %+v, %v", name, info, err)
		}
	}
	if got := e.read(secret); got != "top secret" {
		t.Fatalf("outside file changed: %q", got)
	}
	if got := e.read(filepath.Join(e.ws, "real.txt")); got != "real" {
		t.Fatalf("real file changed: %q", got)
	}
	noTemp(t, e.ws)
	// Removing deletes the link, not what it points at.
	if err := e.m.Remove(ctx, "ws", "to-outside"); err != nil {
		t.Fatal(err)
	}
	if got := e.read(secret); got != "top secret" {
		t.Fatal("target of removed link changed")
	}
}

func TestSymlink_RemoveTreeDoesNotFollowLinks(t *testing.T) {
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "top secret")
	e.put("tree/a.txt", "a")
	e.symlink(e.out, "tree/out")
	if err := e.m.RemoveTree(context.Background(), "ws", "tree"); err != nil {
		t.Fatal(err)
	}
	if got := e.read(secret); got != "top secret" {
		t.Fatal("RemoveTree followed a link out of the root")
	}
}

func TestSymlink_RootFolderSymlinkIsHonoured(t *testing.T) {
	// A root folder that is itself a symlink is the operator's choice (the
	// config says so); only links below it are contained.
	e := newEnv(t, Limits{})
	e.put("a.txt", "a")
	link := filepath.Join(e.dir, "rootlink")
	if err := os.Symlink(e.ws, link); err != nil {
		t.Skip("symlink unavailable")
	}
	if err := e.m.AddRoot(RootSpec{Name: "linked", Dir: link}); err != nil {
		t.Fatal(err)
	}
	b, err := e.m.ReadFile(context.Background(), "linked", "a.txt")
	if err != nil || string(b) != "a" {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
}

func TestCopy_TreeWithSymlinkFailsAndLeavesNothing(t *testing.T) {
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "top secret")
	e.put("src/a.txt", "a")
	e.put("src/sub/b.txt", "b")
	e.symlink(secret, "src/sub/leak")
	err := e.m.Copy(context.Background(), "ws", "src", "dst")
	wantErr(t, err, ErrNotRegular)
	if _, serr := os.Lstat(filepath.Join(e.ws, "dst")); !os.IsNotExist(serr) {
		t.Fatalf("partial copy left behind: %v", serr)
	}
}
