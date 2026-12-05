package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestReadFile_Caps(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 10})
	ctx := context.Background()
	e.put("exact", strings.Repeat("x", 10))
	e.put("over", strings.Repeat("x", 11))
	if b, err := e.m.ReadFile(ctx, "ws", "exact"); err != nil || len(b) != 10 {
		t.Fatalf("exact: %d bytes, %v", len(b), err)
	}
	_, err := e.m.ReadFile(ctx, "ws", "over")
	wantErr(t, err, ErrTooLarge)
	_, err = e.m.ReadFile(ctx, "ws", "missing")
	wantErr(t, err, ErrNotFound)
	e.put("d/x", "x")
	_, err = e.m.ReadFile(ctx, "ws", "d")
	wantErr(t, err, ErrNotRegular)
}

func TestWriteFile_NewFileIs0600AndAtomic(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	if err := e.m.WriteFile(ctx, "ws", "a.json", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if got := e.read(filepath.Join(e.ws, "a.json")); got != "one" {
		t.Fatalf("content = %q", got)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(e.ws, "a.json"))
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
		}
	}
	noTemp(t, e.ws)
}

func TestWriteFile_OverwriteKeepsMode(t *testing.T) {
	skipIfRoot(t)
	e := newEnv(t, Limits{})
	p := e.put("a.txt", "old")
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := e.m.WriteFile(context.Background(), "ws", "a.txt", []byte("new")); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o640 || e.read(p) != "new" {
		t.Fatalf("mode %v content %q", fi.Mode().Perm(), e.read(p))
	}
}

func TestWriteFile_FailureLeavesOldContentAndNoTemp(t *testing.T) {
	e := newEnv(t, Limits{})
	p := e.put("a.txt", "old")
	e.m.beforeRename = func() error { return errors.New("disk exploded at " + e.ws) }
	err := e.m.WriteFile(context.Background(), "ws", "a.txt", []byte("new content"))
	wantErr(t, err, ErrIO)
	if got := e.read(p); got != "old" {
		t.Fatalf("content = %q, old content lost", got)
	}
	noTemp(t, e.ws)
	if pub := public(err); pub != ErrIO {
		t.Fatalf("public error = %v", pub)
	}
	// A failed first write leaves no file either.
	wantErr(t, e.m.WriteFile(context.Background(), "ws", "b.txt", []byte("x")), ErrIO)
	if _, serr := os.Lstat(filepath.Join(e.ws, "b.txt")); !os.IsNotExist(serr) {
		t.Fatal("failed write created the target")
	}
	noTemp(t, e.ws)
}

func TestWriteFile_Refusals(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 4})
	ctx := context.Background()
	e.put("d/x", "x")
	wantErr(t, e.m.WriteFile(ctx, "ws", "d", []byte("x")), ErrNotRegular)
	wantErr(t, e.m.WriteFile(ctx, "ws", "big", []byte("12345")), ErrTooLarge)
	wantErr(t, e.m.WriteFile(ctx, "ws", "nodir/x", []byte("x")), ErrNotFound)
	if _, err := os.Lstat(filepath.Join(e.ws, "big")); !os.IsNotExist(err) {
		t.Fatal("oversize write created a file")
	}
	noTemp(t, e.ws)
}

func TestWriteFile_UnwritableFolder(t *testing.T) {
	skipIfRoot(t)
	e := newEnv(t, Limits{})
	e.put("locked/x", "x")
	locked := filepath.Join(e.ws, "locked")
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	err := e.m.WriteFile(context.Background(), "ws", "locked/y", []byte("x"))
	wantErr(t, err, ErrIO)
	if strings.Contains(public(err).Error(), e.dir) {
		t.Fatal("path leaked")
	}
	wantErr(t, e.m.Remove(context.Background(), "ws", "locked/x"), ErrIO)
}

func TestWriteFile_UnwritableRootFolder(t *testing.T) {
	skipIfRoot(t)
	e := newEnv(t, Limits{})
	parent := filepath.Join(e.dir, "ro-parent")
	if err := os.Mkdir(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	if err := e.m.AddRoot(RootSpec{Name: "late", Dir: filepath.Join(parent, "root")}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.WriteFile(context.Background(), "late", "a", []byte("x")), ErrIO)
	_, err := e.m.ReadFile(context.Background(), "late", "a")
	wantErr(t, err, ErrNotFound)
}

func TestWriteFile_CreatesMissingRootFolderWith0700(t *testing.T) {
	e := newEnv(t, Limits{})
	dir := filepath.Join(e.dir, "fresh", "root")
	if err := e.m.AddRoot(RootSpec{Name: "fresh", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.WriteFile(context.Background(), "fresh", "a", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Fatalf("root mode = %v", fi.Mode().Perm())
		}
	}
}

func TestCancelledContext_DoesNothing(t *testing.T) {
	e := newEnv(t, Limits{})
	e.put("a.txt", "a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.m.ReadFile(ctx, "ws", "a.txt")
	wantErr(t, err, context.Canceled)
	wantErr(t, e.m.WriteFile(ctx, "ws", "b.txt", []byte("x")), context.Canceled)
	wantErr(t, e.m.AppendFile(ctx, "ws", "a.txt", []byte("x")), context.Canceled)
	wantErr(t, e.m.Mkdir(ctx, "ws", "d"), context.Canceled)
	wantErr(t, e.m.Remove(ctx, "ws", "a.txt"), context.Canceled)
	wantErr(t, e.m.RemoveTree(ctx, "ws", "a.txt"), context.Canceled)
	wantErr(t, e.m.Copy(ctx, "ws", "a.txt", "c"), context.Canceled)
	wantErr(t, e.m.Rename(ctx, "ws", "a.txt", "c"), context.Canceled)
	_, err = e.m.List(ctx, "ws", ".")
	wantErr(t, err, context.Canceled)
	_, err = e.svc.Stat(ctx, "ws", "a.txt")
	wantErr(t, err, context.Canceled)
	if got := e.read(filepath.Join(e.ws, "a.txt")); got != "a" {
		t.Fatalf("content = %q", got)
	}
	for _, n := range []string{"b.txt", "d", "c"} {
		if _, err := os.Lstat(filepath.Join(e.ws, n)); !os.IsNotExist(err) {
			t.Fatalf("%s exists", n)
		}
	}
}

func TestCancelledContext_StopsACopyMidway(t *testing.T) {
	e := newEnv(t, Limits{})
	for i := 0; i < 50; i++ {
		e.put(fmt.Sprintf("src/f%02d", i), "x")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel as soon as the first file is created in the destination.
	go func() {
		for ctx.Err() == nil {
			if entries, _ := os.ReadDir(filepath.Join(e.ws, "dst")); len(entries) > 0 {
				cancel()
				return
			}
		}
	}()
	err := e.m.Copy(ctx, "ws", "src", "dst")
	if err == nil {
		t.Skip("copy finished before the cancel landed")
	}
	wantErr(t, err, context.Canceled)
	if _, serr := os.Lstat(filepath.Join(e.ws, "dst")); !os.IsNotExist(serr) {
		t.Fatal("cancelled copy left a partial destination")
	}
}

func TestAppendFile(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 8})
	ctx := context.Background()
	if err := e.m.AppendFile(ctx, "ws", "log.txt", []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := e.m.AppendFile(ctx, "ws", "log.txt", []byte("def")); err != nil {
		t.Fatal(err)
	}
	if got := e.read(filepath.Join(e.ws, "log.txt")); got != "abcdef" {
		t.Fatalf("content = %q", got)
	}
	wantErr(t, e.m.AppendFile(ctx, "ws", "log.txt", []byte("ghi")), ErrTooLarge)
	if got := e.read(filepath.Join(e.ws, "log.txt")); got != "abcdef" {
		t.Fatalf("content after refused append = %q", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(e.ws, "log.txt")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v", fi.Mode().Perm())
		}
	}
	e.put("d/x", "x")
	wantErr(t, e.m.AppendFile(ctx, "ws", "d", []byte("x")), ErrNotRegular)
}

func TestList(t *testing.T) {
	e := newEnv(t, Limits{MaxListEntries: 3})
	ctx := context.Background()
	e.put("b.txt", "bb")
	e.put("a/x", "x")
	e.put("c.txt", "c")
	got, err := e.m.List(ctx, "ws", ".")
	if err != nil {
		t.Fatal(err)
	}
	if !sameStrings(names(got), []string{"a", "b.txt", "c.txt"}) {
		t.Fatalf("names = %v", names(got))
	}
	if got[0].Kind != KindDir || got[1].Kind != KindFile || got[1].Size != 2 {
		t.Fatalf("infos = %+v", got)
	}
	e.put("d.txt", "d")
	_, err = e.m.List(ctx, "ws", ".")
	wantErr(t, err, ErrTooMany)
	_, err = e.m.List(ctx, "ws", "b.txt")
	wantErr(t, err, ErrNotRegular)
	_, err = e.m.List(ctx, "ws", "nope")
	wantErr(t, err, ErrNotFound)
}

func TestStatAndExists(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	e.put("a/b.txt", "hello")
	info, err := e.m.Stat(ctx, "ws", "a/b.txt")
	if err != nil || info.Name != "b.txt" || info.Kind != KindFile || info.Size != 5 {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
	if ok, err := e.m.Exists(ctx, "ws", "a/b.txt"); !ok || err != nil {
		t.Fatalf("Exists = %v, %v", ok, err)
	}
	if ok, err := e.m.Exists(ctx, "ws", "a/none"); ok || err != nil {
		t.Fatalf("Exists(missing) = %v, %v", ok, err)
	}
	if ok, err := e.m.Exists(ctx, "ws", "a/b.txt/x"); ok {
		t.Fatalf("Exists(below a file) = %v, %v", ok, err)
	}
	_, err = e.m.Exists(ctx, "ws", "../x")
	wantErr(t, err, ErrInvalidPath)
}

func TestMkdirRemoveRename(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	if err := e.m.Mkdir(ctx, "ws", "w/c/snapshots"); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Mkdir(ctx, "ws", "w/c/snapshots"); err != nil {
		t.Fatalf("second Mkdir: %v", err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(e.ws, "w", "c")); fi.Mode().Perm() != 0o700 {
			t.Fatalf("mode = %v", fi.Mode().Perm())
		}
	}
	e.put("f.txt", "f")
	wantErr(t, e.m.Mkdir(ctx, "ws", "f.txt/sub"), ErrNotRegular)

	wantErr(t, e.m.Remove(ctx, "ws", "w"), ErrExists) // not empty
	if err := e.m.Remove(ctx, "ws", "f.txt"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.Remove(ctx, "ws", "f.txt"), ErrNotFound)

	e.put("one", "1")
	e.put("two", "2")
	wantErr(t, e.m.Rename(ctx, "ws", "one", "two"), ErrExists)
	if got := e.read(filepath.Join(e.ws, "two")); got != "2" {
		t.Fatal("rename overwrote the destination")
	}
	if err := e.m.Rename(ctx, "ws", "one", "uno"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.Rename(ctx, "ws", "w", "w/c/inside"), ErrInvalidPath)
	wantErr(t, e.m.Rename(ctx, "ws", "ghost", "g2"), ErrNotFound)
}

func TestRemoveTree_LargeTreeIsDeleted(t *testing.T) {
	e := newEnv(t, Limits{})
	// Over the 10,000 entries the old pre-count refused.
	base := filepath.Join(e.ws, "big")
	for d := 0; d < 10; d++ {
		dir := filepath.Join(base, fmt.Sprintf("d%d", d))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 1100; f++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d", f)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := e.m.RemoveTree(context.Background(), "ws", "big"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(base); !os.IsNotExist(err) {
		t.Fatalf("tree still there: %v", err)
	}
}

func TestRemoveTree_DeepTreeBeyondCopyDepthIsDeleted(t *testing.T) {
	e := newEnv(t, Limits{})
	deep := filepath.Join(e.ws, "deep", strings.Repeat("d/", 100)+"leaf")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.m.RemoveTree(context.Background(), "ws", "deep"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(e.ws, "deep")); !os.IsNotExist(err) {
		t.Fatalf("tree still there: %v", err)
	}
}

func TestRemoveTree_DepthCap(t *testing.T) {
	e := newEnv(t, Limits{MaxRemoveDepth: 4})
	if err := os.MkdirAll(filepath.Join(e.ws, "deep", "a", "b", "c", "d", "e"), 0o700); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.RemoveTree(context.Background(), "ws", "deep"), ErrTooMany)
	if _, err := os.Lstat(filepath.Join(e.ws, "deep", "a", "b", "c")); err != nil {
		t.Fatalf("a refused tree lost folders it could not reach: %v", err)
	}
}

func TestRemoveTree_BudgetStopsAndARetryContinues(t *testing.T) {
	e := newEnv(t, Limits{MaxRemoveEntries: 5})
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		e.put(fmt.Sprintf("many/sub/f%d", i), "x")
		e.put(fmt.Sprintf("many/g%d", i), "x")
	}
	calls := 0
	for {
		calls++
		err := e.m.RemoveTree(ctx, "ws", "many")
		if err == nil {
			break
		}
		wantErr(t, err, ErrTooMany)
		if calls > 20 {
			t.Fatal("no progress")
		}
	}
	// 12 files + "sub" + "many" = 14 deletions, 5 per call.
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	wantErr(t, e.m.RemoveTree(ctx, "ws", "many"), ErrNotFound)
}

func TestRemoveTree_SmallTreesAndFiles(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	e.put("small/a", "a")
	if err := e.m.RemoveTree(ctx, "ws", "small"); err != nil {
		t.Fatal(err)
	}
	e.put("file", "x")
	if err := e.m.RemoveTree(ctx, "ws", "file"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.RemoveTree(ctx, "ws", "file"), ErrNotFound)
}

func TestRemoveTree_CancelledContextDeletesNothing(t *testing.T) {
	e := newEnv(t, Limits{})
	for i := 0; i < 20; i++ {
		e.put(fmt.Sprintf("t/f%d", i), "x")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	wantErr(t, e.m.RemoveTree(ctx, "ws", "t"), context.Canceled)
	if err := e.m.RemoveTree(context.Background(), "ws", "t"); err != nil {
		t.Fatal(err)
	}
}

func TestCopy(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	e.put("src/a.txt", "a")
	e.put("src/sub/b.txt", "b")
	if err := e.m.Copy(ctx, "ws", "src", "dst"); err != nil {
		t.Fatal(err)
	}
	if e.read(filepath.Join(e.ws, "dst", "sub", "b.txt")) != "b" {
		t.Fatal("tree not copied")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(e.ws, "dst", "a.txt")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("copied file mode = %v", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(filepath.Join(e.ws, "dst", "sub")); fi.Mode().Perm() != 0o700 {
			t.Fatalf("copied folder mode = %v", fi.Mode().Perm())
		}
	}
	wantErr(t, e.m.Copy(ctx, "ws", "src", "dst"), ErrExists)
	wantErr(t, e.m.Copy(ctx, "ws", "src", "src/inside"), ErrInvalidPath)
	wantErr(t, e.m.Copy(ctx, "ws", "src", "src"), ErrInvalidPath)
	if err := e.m.Copy(ctx, "ws", "src/a.txt", "single.txt"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.Copy(ctx, "ws", "ghost", "g"), ErrNotFound)
}

func TestCopy_Caps(t *testing.T) {
	e := newEnv(t, Limits{MaxEntries: 4, MaxCopyBytes: 10, MaxDepth: 3})
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		e.put(fmt.Sprintf("many/f%d", i), "x")
	}
	wantErr(t, e.m.Copy(ctx, "ws", "many", "m2"), ErrTooMany)
	e.put("deep/a/b/c", "x")
	wantErr(t, e.m.Copy(ctx, "ws", "deep", "d2"), ErrTooMany)
	e.put("big/a", "123456")
	e.put("big/b", "123456")
	wantErr(t, e.m.Copy(ctx, "ws", "big", "b2"), ErrTooLarge)
	e.put("huge", strings.Repeat("x", 11))
	wantErr(t, e.m.Copy(ctx, "ws", "huge", "h2"), ErrTooLarge)
	for _, n := range []string{"m2", "d2", "b2", "h2"} {
		if _, err := os.Lstat(filepath.Join(e.ws, n)); !os.IsNotExist(err) {
			t.Fatalf("%s left behind after a refused copy", n)
		}
	}
}

func TestReadOnlyRoot(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(e.dir, "logs", "s.log"), []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := e.m.ReadFile(ctx, "logs", "s.log"); err != nil || string(b) != "log" {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
	wantErr(t, e.m.WriteFile(ctx, "logs", "s.log", nil), ErrReadOnly)
	wantErr(t, e.m.AppendFile(ctx, "logs", "s.log", nil), ErrReadOnly)
	wantErr(t, e.m.Remove(ctx, "logs", "s.log"), ErrReadOnly)
	wantErr(t, e.m.RemoveTree(ctx, "logs", "s.log"), ErrReadOnly)
	wantErr(t, e.m.Mkdir(ctx, "logs", "d"), ErrReadOnly)
	wantErr(t, e.m.Rename(ctx, "logs", "s.log", "t.log"), ErrReadOnly)
	wantErr(t, e.m.Copy(ctx, "logs", "s.log", "t.log"), ErrReadOnly)
	wantErr(t, e.m.ImportFile(ctx, strings.Repeat("0", 64), "logs", "x"), ErrReadOnly)
	wantErr(t, e.m.ImportTree(ctx, strings.Repeat("0", 64), "logs", "x"), ErrReadOnly)
	if got := e.read(filepath.Join(e.dir, "logs", "s.log")); got != "log" {
		t.Fatalf("content = %q", got)
	}
}

func TestSuffixRoot_FlatBlobsOnly(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	if err := e.m.WriteFile(ctx, "blobs", "metadata_c1.blob", []byte("enc")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"x.txt", "sub/x.blob", ".blob", "x.blob.txt", "config.cfg"} {
		wantErr(t, e.m.WriteFile(ctx, "blobs", rel, []byte("x")), ErrInvalidPath)
		_, err := e.m.ReadFile(ctx, "blobs", rel)
		wantErr(t, err, ErrInvalidPath)
	}
	wantErr(t, e.m.Mkdir(ctx, "blobs", "dir"), ErrInvalidPath)
	wantErr(t, e.m.Rename(ctx, "blobs", "metadata_c1.blob", "x.txt"), ErrInvalidPath)
	wantErr(t, e.m.Copy(ctx, "blobs", "metadata_c1.blob", "x.txt"), ErrInvalidPath)
	if err := os.WriteFile(filepath.Join(e.dir, "blobs", "other.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := e.m.List(ctx, "blobs", ".")
	if err != nil || !sameStrings(names(got), []string{"metadata_c1.blob"}) {
		t.Fatalf("List = %v, %v", names(got), err)
	}
	if err := e.m.Rename(ctx, "blobs", "metadata_c1.blob", "metadata_c2.blob"); err != nil {
		t.Fatal(err)
	}
}

func TestAddRoot_Validation(t *testing.T) {
	e := newEnv(t, Limits{})
	for _, r := range []RootSpec{
		{Name: "", Dir: e.dir},
		{Name: "bad name", Dir: e.dir},
		{Name: "../x", Dir: e.dir},
		{Name: "rel", Dir: "relative/dir"},
		{Name: "ws", Dir: e.dir}, // duplicate
		{Name: "suf", Dir: e.dir, Suffixes: []string{"blob"}},
		{Name: "suf2", Dir: e.dir, Suffixes: []string{"./blob"}},
	} {
		if err := e.m.AddRoot(r); err == nil {
			t.Errorf("AddRoot(%+v) succeeded", r)
		}
	}
	if _, ok := e.m.RootDir("ws"); !ok {
		t.Fatal("RootDir(ws)")
	}
	if _, ok := e.m.RootDir("nope"); ok {
		t.Fatal("RootDir(nope)")
	}
}

func TestSweepStaleTemp(t *testing.T) {
	e := newEnv(t, Limits{})
	old := filepath.Join(e.ws, ".0011223344556677"+tmpSuffix)
	fresh := filepath.Join(e.ws, ".8899aabbccddeeff"+tmpSuffix)
	keep := e.put("keep.txt", "k")
	for _, p := range []string{old, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := e.clock.now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	e.clock.t = time.Now() // files carry real mtimes
	n, err := e.m.SweepStaleTemp(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatal("stale temp file kept")
	}
	for _, p := range []string{fresh, keep} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s removed", p)
		}
	}
}

func TestSweepStaleTemp_ReachesConnectionFilesButNotFurtherOrThroughLinks(t *testing.T) {
	e := newEnv(t, Limits{})
	past := time.Now().Add(-2 * time.Hour)
	temp := func(rel string) string {
		p := e.put(rel, "x")
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
		return p
	}
	deep := temp("Team/Prod/config/.0011223344556677" + tmpSuffix)
	tooDeep := temp("a/b/c/d/.0011223344556677" + tmpSuffix)
	notOurs := temp("Team/.notahexname" + tmpSuffix)
	plain := temp("Team/Prod/config/.0011223344556677.json")
	outside := e.outside(".0011223344556677"+tmpSuffix, "x")
	if err := os.Chtimes(outside, past, past); err != nil {
		t.Fatal(err)
	}
	e.symlink(e.out, "Team/link")
	e.clock.t = time.Now()
	n, err := e.m.SweepStaleTemp(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if _, err := os.Lstat(deep); !os.IsNotExist(err) {
		t.Fatal("stale temp file of a connection kept")
	}
	for _, p := range []string{tooDeep, notOurs, plain, outside} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s removed", p)
		}
	}
}

func TestBigWriteReadRoundTrip(t *testing.T) {
	e := newEnv(t, Limits{})
	data := bytes.Repeat([]byte{0, 1, 2, 255}, 1<<18)
	if err := e.svc.WriteBytes(context.Background(), "ws", "bin.dat", data); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.ReadBytes(context.Background(), "ws", "bin.dat")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("round trip failed: %v", err)
	}
}

func TestRenameNoReplace_RefusesExistingTargetAtomically(t *testing.T) {
	e := newEnv(t, Limits{})
	e.put("a.txt", "a")
	e.put("b.txt", "b")
	r, err := os.OpenRoot(e.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := renameNoReplace(r, "a.txt", "b.txt"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("renameNoReplace = %v, want ErrExist", err)
	}
	if e.read(filepath.Join(e.ws, "b.txt")) != "b" || e.read(filepath.Join(e.ws, "a.txt")) != "a" {
		t.Fatal("files changed")
	}
	if err := renameNoReplace(r, "a.txt", "c.txt"); err != nil {
		t.Fatal(err)
	}
	if err := renameAdvisory(r, "c.txt", "b.txt"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("renameAdvisory = %v, want ErrExist", err)
	}
}
