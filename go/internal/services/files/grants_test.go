package files

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pick makes the fake dialog answer with paths and returns the grants.
func (e *env) pickOpen(path string) Grant {
	e.t.Helper()
	e.dlg.answers = append(e.dlg.answers, []string{path})
	gs, err := e.m.ChooseOpenFile(context.Background(), ChooseOptions{Title: "pick"})
	if err != nil || len(gs) != 1 {
		e.t.Fatalf("ChooseOpenFile = %v, %v", gs, err)
	}
	return gs[0]
}

func (e *env) pickSave(path string) Grant {
	e.t.Helper()
	e.dlg.answers = append(e.dlg.answers, []string{path})
	gs, err := e.m.ChooseSaveFile(context.Background(), ChooseOptions{})
	if err != nil || len(gs) != 1 {
		e.t.Fatalf("ChooseSaveFile = %v, %v", gs, err)
	}
	return gs[0]
}

func (e *env) pickFolder(path string) Grant {
	e.t.Helper()
	e.dlg.answers = append(e.dlg.answers, []string{path})
	gs, err := e.m.ChooseFolder(context.Background(), ChooseOptions{})
	if err != nil || len(gs) != 1 {
		e.t.Fatalf("ChooseFolder = %v, %v", gs, err)
	}
	return gs[0]
}

func TestGrant_OpenFileIsSingleUse(t *testing.T) {
	e := newEnv(t, Limits{})
	p := e.outside("key.pem", "PRIVATE")
	g := e.pickOpen(p)
	if g.Name != "key.pem" || g.Kind != "openFile" {
		t.Fatalf("grant = %+v", g)
	}
	if strings.Contains(g.Token, "key") || strings.Contains(g.Token, e.out) || strings.Contains(g.Name, string(filepath.Separator)) {
		t.Fatalf("grant leaks the path: %+v", g)
	}
	b, err := e.m.ReadGrant(context.Background(), g.Token)
	if err != nil || string(b) != "PRIVATE" {
		t.Fatalf("ReadGrant = %q, %v", b, err)
	}
	_, err = e.m.ReadGrant(context.Background(), g.Token)
	wantErr(t, err, ErrGrant)
	if e.m.grants.outstanding() != 0 {
		t.Fatal("grant not removed")
	}
}

func TestGrant_ForgedTokensFail(t *testing.T) {
	e := newEnv(t, Limits{})
	p := e.outside("a.txt", "a")
	g := e.pickOpen(p)
	ctx := context.Background()
	forged := []string{
		"", "x", p, filepath.Dir(p), strings.Repeat("0", 64), strings.Repeat("a", 64),
		strings.ToUpper(g.Token), g.Token[:63], g.Token + "0", " " + g.Token[1:],
	}
	for _, tok := range forged {
		if tok == g.Token {
			continue
		}
		_, err := e.m.ReadGrant(ctx, tok)
		wantErr(t, err, ErrGrant)
		wantErr(t, e.m.WriteGrant(ctx, tok, []byte("x")), ErrGrant)
		wantErr(t, e.m.ImportFile(ctx, tok, "ws", "x"), ErrGrant)
		wantErr(t, e.m.ExportFile(ctx, "ws", "x", tok), ErrGrant)
		wantErr(t, e.m.ImportTree(ctx, tok, "ws", "x"), ErrGrant)
		wantErr(t, e.m.ExportTree(ctx, "ws", "x", tok, "n"), ErrGrant)
	}
	// The genuine token survived all of that.
	if b, err := e.m.ReadGrant(ctx, g.Token); err != nil || string(b) != "a" {
		t.Fatalf("genuine grant = %q, %v", b, err)
	}
}

func TestGrant_Expires(t *testing.T) {
	e := newEnv(t, Limits{GrantTTL: time.Minute})
	g := e.pickOpen(e.outside("a.txt", "a"))
	e.clock.advance(time.Minute)
	_, err := e.m.ReadGrant(context.Background(), g.Token)
	wantErr(t, err, ErrGrant)

	g = e.pickOpen(e.outside("b.txt", "b"))
	e.clock.advance(time.Minute - time.Nanosecond)
	if b, err := e.m.ReadGrant(context.Background(), g.Token); err != nil || string(b) != "b" {
		t.Fatalf("just before expiry: %q, %v", b, err)
	}
}

func TestGrant_WrongKindIsRefusedAndConsumed(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	g := e.pickOpen(e.outside("a.txt", "a"))
	wantErr(t, e.m.WriteGrant(ctx, g.Token, []byte("overwrite")), ErrGrant)
	_, err := e.m.ReadGrant(ctx, g.Token)
	wantErr(t, err, ErrGrant)
	if e.read(filepath.Join(e.out, "a.txt")) != "a" {
		t.Fatal("file changed through a read grant")
	}

	f := e.pickFolder(e.out)
	_, err = e.m.ReadGrant(ctx, f.Token)
	wantErr(t, err, ErrGrant)
	s := e.pickSave(filepath.Join(e.out, "new.txt"))
	wantErr(t, e.m.ImportTree(ctx, s.Token, "ws", "x"), ErrGrant)
}

func TestGrant_ConcurrentRedeemOnlyOneWins(t *testing.T) {
	e := newEnv(t, Limits{})
	g := e.pickOpen(e.outside("a.txt", "a"))
	var wins, fails atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.m.ReadGrant(context.Background(), g.Token); err == nil {
				wins.Add(1)
			} else if err == ErrGrant {
				fails.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || fails.Load() != 15 {
		t.Fatalf("wins=%d fails=%d", wins.Load(), fails.Load())
	}
}

func TestGrant_TokensAreUnique(t *testing.T) {
	e := newEnv(t, Limits{MaxGrants: 1000})
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		tok, err := e.m.grants.mint(grant{kind: grantOpenFile, dir: e.out, name: "a"})
		if err != nil || len(tok) != 64 || seen[tok] {
			t.Fatalf("token %q err %v dup=%v", tok, err, seen[tok])
		}
		seen[tok] = true
	}
}

func TestGrant_OutstandingCapAndExpiredAreReclaimed(t *testing.T) {
	e := newEnv(t, Limits{MaxGrants: 2, GrantTTL: time.Minute})
	a := e.outside("a.txt", "a")
	e.pickOpen(a)
	e.pickOpen(a)
	e.dlg.answers = append(e.dlg.answers, []string{a})
	_, err := e.m.ChooseOpenFile(context.Background(), ChooseOptions{})
	wantErr(t, err, ErrTooMany)
	e.clock.advance(2 * time.Minute)
	e.pickOpen(a) // the expired ones made room
}

func TestGrant_FileSwappedForSymlinkAfterPicking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "secret")
	p := e.outside("picked.txt", "picked")
	g := e.pickOpen(p)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, p); err != nil {
		t.Fatal(err)
	}
	_, err := e.m.ReadGrant(context.Background(), g.Token)
	wantErr(t, err, ErrNotRegular)
}

func TestGrant_PickedSymlinkIsResolvedOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	e := newEnv(t, Limits{})
	real := e.outside("real.txt", "real")
	link := filepath.Join(e.out, "link.txt")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	g := e.pickOpen(link)
	if g.Name != "real.txt" {
		t.Fatalf("name = %q", g.Name)
	}
	if b, err := e.m.ReadGrant(context.Background(), g.Token); err != nil || string(b) != "real" {
		t.Fatalf("ReadGrant = %q, %v", b, err)
	}
}

func TestGrant_ReadCap(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 4})
	g := e.pickOpen(e.outside("big.txt", "12345"))
	_, err := e.m.ReadGrant(context.Background(), g.Token)
	wantErr(t, err, ErrTooLarge)
	_, err = e.m.ReadGrant(context.Background(), g.Token)
	wantErr(t, err, ErrGrant) // used up even though the read failed
}

func TestGrant_TakeFolderReturnsTheResolvedFolderOnce(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	real := filepath.Join(e.out, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.out, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	g := e.pickFolder(link)
	dir, err := e.m.TakeFolder(ctx, g.Token)
	if err != nil || dir != want {
		t.Fatalf("TakeFolder = %q, %v; want %q", dir, err, want)
	}
	_, err = e.m.TakeFolder(ctx, g.Token)
	wantErr(t, err, ErrGrant)
	// A file grant is not a folder grant, and is used up by the attempt.
	f := e.pickOpen(e.outside("a.txt", "a"))
	_, err = e.m.TakeFolder(ctx, f.Token)
	wantErr(t, err, ErrGrant)
	if _, err := e.m.ReadGrant(ctx, f.Token); err == nil {
		t.Fatal("the file grant survived a wrong-kind redeem")
	}
}

func TestGrant_TakeFileReturnsTheResolvedFileOnce(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	real := e.outside("real.sh", "x")
	link := filepath.Join(e.out, "link.sh")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	g := e.pickOpen(link)
	got, err := e.m.TakeFile(ctx, g.Token)
	if err != nil || got != want {
		t.Fatalf("TakeFile = %q, %v; want %q", got, err, want)
	}
	_, err = e.m.TakeFile(ctx, g.Token)
	wantErr(t, err, ErrGrant)
	// A folder grant is not a file grant.
	f := e.pickFolder(e.out)
	_, err = e.m.TakeFile(ctx, f.Token)
	wantErr(t, err, ErrGrant)
}

func TestGrant_ReadGrantLimitUsesTheLowerCap(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 4})
	ctx := context.Background()
	cases := []struct {
		name    string
		content string
		limit   int64
		want    error
	}{
		{"under both", "12", 3, nil},
		{"over the caller's", "123", 2, ErrTooLarge},
		{"over the service's", "12345", 100, ErrTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := e.pickOpen(e.outside(strings.ReplaceAll(c.name, " ", "_")+".txt", c.content))
			b, err := e.m.ReadGrantLimit(ctx, g.Token, c.limit)
			if c.want != nil {
				wantErr(t, err, c.want)
			} else if err != nil || string(b) != c.content {
				t.Fatalf("got %q, %v", b, err)
			}
			_, err = e.m.ReadGrantLimit(ctx, g.Token, c.limit)
			wantErr(t, err, ErrGrant)
		})
	}
}

func TestGrant_SaveFile(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 8})
	ctx := context.Background()
	dest := filepath.Join(e.out, "export.json")
	g := e.pickSave(dest)
	if g.Kind != "saveFile" || g.Name != "export.json" {
		t.Fatalf("grant = %+v", g)
	}
	if err := e.m.WriteGrant(ctx, g.Token, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if e.read(dest) != "{}" {
		t.Fatalf("content = %q", e.read(dest))
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(dest); fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v", fi.Mode().Perm())
		}
	}
	wantErr(t, e.m.WriteGrant(ctx, g.Token, []byte("again")), ErrGrant)
	// Overwrite of an existing file the user confirmed in the dialog.
	g = e.pickSave(dest)
	if err := e.m.WriteGrant(ctx, g.Token, []byte("[]")); err != nil || e.read(dest) != "[]" {
		t.Fatalf("overwrite: %v, %q", err, e.read(dest))
	}
	// Over the cap: nothing written, and the old content stays.
	g = e.pickSave(dest)
	wantErr(t, e.m.WriteGrant(ctx, g.Token, []byte("123456789")), ErrTooLarge)
	if e.read(dest) != "[]" {
		t.Fatal("content changed")
	}
	noTemp(t, e.out)
}

func TestGrant_SaveRefusesSymlinkTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "secret")
	link := filepath.Join(e.out, "link")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	// At pick time.
	e.dlg.answers = append(e.dlg.answers, []string{link})
	_, err := e.m.ChooseSaveFile(context.Background(), ChooseOptions{})
	wantErr(t, err, ErrDialog)
	// Swapped in after picking.
	dest := filepath.Join(e.out, "later.txt")
	g := e.pickSave(dest)
	if err := os.Symlink(secret, dest); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.WriteGrant(context.Background(), g.Token, []byte("x")), ErrNotRegular)
	if e.read(secret) != "secret" {
		t.Fatal("secret overwritten through a swapped link")
	}
}

func TestGrant_ImportAndExportFile(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	g := e.pickOpen(e.outside("bundle.zip", "zipdata"))
	if err := e.m.ImportFile(ctx, g.Token, "ws", "w/bundle.zip"); err != nil {
		wantErr(t, err, ErrNotFound) // parent missing
	}
	e.put("w/x", "x")
	g = e.pickOpen(e.outside("bundle2.zip", "zipdata"))
	if err := e.m.ImportFile(ctx, g.Token, "ws", "w/bundle.zip"); err != nil {
		t.Fatal(err)
	}
	if e.read(filepath.Join(e.ws, "w", "bundle.zip")) != "zipdata" {
		t.Fatal("import content")
	}
	wantErr(t, e.m.ImportFile(ctx, g.Token, "ws", "w/again"), ErrGrant)

	s := e.pickSave(filepath.Join(e.out, "out.zip"))
	if err := e.m.ExportFile(ctx, "ws", "w/bundle.zip", s.Token); err != nil {
		t.Fatal(err)
	}
	if e.read(filepath.Join(e.out, "out.zip")) != "zipdata" {
		t.Fatal("export content")
	}
	wantErr(t, e.m.ExportFile(ctx, "ws", "w/bundle.zip", s.Token), ErrGrant)
}

func TestGrant_ImportFileFailureDoesNotTouchTarget(t *testing.T) {
	e := newEnv(t, Limits{MaxCopyBytes: 4})
	e.put("keep.txt", "keep")
	g := e.pickOpen(e.outside("big.bin", "123456"))
	wantErr(t, e.m.ImportFile(context.Background(), g.Token, "ws", "keep.txt"), ErrTooLarge)
	if e.read(filepath.Join(e.ws, "keep.txt")) != "keep" {
		t.Fatal("target replaced by a failed import")
	}
	noTemp(t, e.ws)
}

func TestGrant_ImportAndExportTree(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	src := filepath.Join(e.out, "WorkspaceToImport")
	if err := os.MkdirAll(filepath.Join(src, "c1"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, c := range map[string]string{"connections.json": "[]", "c1/info.json": "{}"} {
		if err := os.WriteFile(filepath.Join(src, filepath.FromSlash(p)), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := e.pickFolder(src)
	if g.Name != "WorkspaceToImport" || g.Kind != "folder" {
		t.Fatalf("grant = %+v", g)
	}
	if err := e.m.ImportTree(ctx, g.Token, "ws", "imported"); err != nil {
		t.Fatal(err)
	}
	if e.read(filepath.Join(e.ws, "imported", "c1", "info.json")) != "{}" {
		t.Fatal("tree content")
	}
	wantErr(t, e.m.ImportTree(ctx, g.Token, "ws", "imported2"), ErrGrant)

	g = e.pickFolder(src)
	wantErr(t, e.m.ImportTree(ctx, g.Token, "ws", "imported"), ErrExists)
	if e.read(filepath.Join(e.ws, "imported", "connections.json")) != "[]" {
		t.Fatal("existing tree damaged by a refused import")
	}
	wantErr(t, e.m.ImportTree(ctx, e.pickFolder(src).Token, "blobs", "x.blob"), ErrInvalidPath)

	dest := filepath.Join(e.dir, "exports")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	g = e.pickFolder(dest)
	if err := e.m.ExportTree(ctx, "ws", "imported", g.Token, "snapshot-1"); err != nil {
		t.Fatal(err)
	}
	if e.read(filepath.Join(dest, "snapshot-1", "c1", "info.json")) != "{}" {
		t.Fatal("exported content")
	}
	g = e.pickFolder(dest)
	wantErr(t, e.m.ExportTree(ctx, "ws", "imported", g.Token, "snapshot-1"), ErrExists)
	for _, name := range []string{"..", "a/b", "", ".", "x\x00"} {
		g = e.pickFolder(dest)
		wantErr(t, e.m.ExportTree(ctx, "ws", "imported", g.Token, name), ErrInvalidPath)
	}
}

func TestGrant_ImportTreeWithSymlinkLeavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	e := newEnv(t, Limits{})
	src := filepath.Join(e.out, "tree")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "pw")); err != nil {
		t.Fatal(err)
	}
	g := e.pickFolder(src)
	wantErr(t, e.m.ImportTree(context.Background(), g.Token, "ws", "t"), ErrNotRegular)
	if _, err := os.Lstat(filepath.Join(e.ws, "t")); !os.IsNotExist(err) {
		t.Fatal("partial import left behind")
	}
}

func TestChoose_CancelledDialogGivesNoGrants(t *testing.T) {
	e := newEnv(t, Limits{})
	e.dlg.answers = [][]string{nil}
	gs, err := e.m.ChooseOpenFile(context.Background(), ChooseOptions{})
	if err != nil || len(gs) != 0 {
		t.Fatalf("grants = %v, err = %v", gs, err)
	}
	if e.m.grants.outstanding() != 0 {
		t.Fatal("a grant was minted")
	}
}

func TestChoose_MultipleAndCap(t *testing.T) {
	e := newEnv(t, Limits{MaxDialogFiles: 2})
	a, b, c := e.outside("a", "a"), e.outside("b", "b"), e.outside("c", "c")
	e.dlg.answers = [][]string{{a, b}}
	gs, err := e.m.ChooseOpenFile(context.Background(), ChooseOptions{Multiple: true})
	if err != nil || len(gs) != 2 || gs[0].Token == gs[1].Token {
		t.Fatalf("grants = %v, %v", gs, err)
	}
	e.dlg.answers = [][]string{{a, b, c}}
	_, err = e.m.ChooseOpenFile(context.Background(), ChooseOptions{Multiple: true})
	wantErr(t, err, ErrDialog)
	e.dlg.answers = [][]string{{a, b}}
	_, err = e.m.ChooseOpenFile(context.Background(), ChooseOptions{Multiple: false})
	wantErr(t, err, ErrDialog)
	if e.m.grants.outstanding() != 2 {
		t.Fatalf("outstanding = %d, want only the two from the good call", e.m.grants.outstanding())
	}
}

func TestChoose_BadPathsFromTheDialogAreRefused(t *testing.T) {
	e := newEnv(t, Limits{})
	file := e.outside("a.txt", "a")
	for name, tc := range map[string]struct {
		call func() ([]Grant, error)
		path string
	}{
		"relative open": {func() ([]Grant, error) { return e.m.ChooseOpenFile(context.Background(), ChooseOptions{}) }, "a.txt"},
		"missing open":  {func() ([]Grant, error) { return e.m.ChooseOpenFile(context.Background(), ChooseOptions{}) }, filepath.Join(e.out, "none")},
		"dir as file":   {func() ([]Grant, error) { return e.m.ChooseOpenFile(context.Background(), ChooseOptions{}) }, e.out},
		"file as dir":   {func() ([]Grant, error) { return e.m.ChooseFolder(context.Background(), ChooseOptions{}) }, file},
		"save in file":  {func() ([]Grant, error) { return e.m.ChooseSaveFile(context.Background(), ChooseOptions{}) }, filepath.Join(file, "x")},
		"save on dir":   {func() ([]Grant, error) { return e.m.ChooseSaveFile(context.Background(), ChooseOptions{}) }, e.out},
		"empty":         {func() ([]Grant, error) { return e.m.ChooseOpenFile(context.Background(), ChooseOptions{}) }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e.dlg.answers = [][]string{{tc.path}}
			_, err := tc.call()
			wantErr(t, err, ErrDialog)
			if e.m.grants.outstanding() != 0 {
				t.Fatal("grant minted for a bad path")
			}
		})
	}
}

func TestChoose_DialogErrorAndMissingDialogs(t *testing.T) {
	e := newEnv(t, Limits{})
	e.dlg.err = os.ErrPermission
	_, err := e.svc.ChooseOpenFile(context.Background(), ChooseOptions{})
	wantErr(t, err, ErrDialog)

	m, err := NewManager(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.ChooseFolder(context.Background(), ChooseOptions{})
	wantErr(t, err, ErrDialog)
}

func TestChoose_OneDialogAtATimeAndContextCancel(t *testing.T) {
	e := newEnv(t, Limits{})
	e.dlg.block = make(chan struct{})
	e.dlg.started = make(chan struct{}, 1)
	// The user will answer, but only after the call was cancelled.
	e.dlg.answers = [][]string{{e.outside("late.txt", "x")}}
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := e.m.ChooseOpenFile(ctx, ChooseOptions{}); errc <- err }()
	<-e.dlg.started
	_, err := e.m.ChooseFolder(context.Background(), ChooseOptions{})
	wantErr(t, err, ErrBusy)
	cancel()
	select {
	case err := <-errc:
		wantErr(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled Choose did not return")
	}
	close(e.dlg.block)
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case e.m.dialog <- struct{}{}: // slot free again
			<-e.m.dialog
			if e.m.grants.outstanding() != 0 {
				t.Fatal("a grant was minted for a cancelled call")
			}
			return
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("dialog slot never released")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestChooseOptions_Validation(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	bad := []ChooseOptions{
		{Title: strings.Repeat("t", maxTitleBytes+1)},
		{Title: "a\nb"},
		{Filters: []Filter{{Name: "x", Extensions: []string{"*.txt"}}}},
		{Filters: []Filter{{Name: "x", Extensions: []string{"a;b"}}}},
		{Filters: []Filter{{Name: "x", Extensions: nil}}},
		{Filters: []Filter{{Name: "x;y", Extensions: []string{"txt"}}}},
		{Filters: make([]Filter, maxFilters+1)},
		{DefaultName: "x"}, // only for save
		{Multiple: true},   // not for save (checked below)
	}
	for i, o := range bad[:len(bad)-1] {
		_, err := e.m.ChooseOpenFile(ctx, o)
		if err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	_, err := e.m.ChooseSaveFile(ctx, ChooseOptions{Multiple: true})
	wantErr(t, err, ErrInvalidPath)
	_, err = e.m.ChooseSaveFile(ctx, ChooseOptions{DefaultName: "../x"})
	wantErr(t, err, ErrInvalidPath)
	if len(e.dlg.reqs) != 0 {
		t.Fatalf("dialog shown for invalid options: %v", e.dlg.reqs)
	}
	ok := ChooseOptions{Title: "Select the key", Filters: []Filter{{Name: "Keys", Extensions: []string{"pem", "key"}}}}
	if _, err := e.m.ChooseOpenFile(ctx, ok); err != nil {
		t.Fatal(err)
	}
	if len(e.dlg.reqs) != 1 || e.dlg.reqs[0].Kind != DialogOpenFile || e.dlg.reqs[0].Title != "Select the key" {
		t.Fatalf("request = %+v", e.dlg.reqs)
	}
}

func TestGrant_CancelledContextKeepsTheToken(t *testing.T) {
	e := newEnv(t, Limits{})
	g := e.pickOpen(e.outside("a.txt", "a"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.m.ReadGrant(ctx, g.Token)
	wantErr(t, err, context.Canceled)
	if b, err := e.m.ReadGrant(context.Background(), g.Token); err != nil || string(b) != "a" {
		t.Fatalf("token lost on a cancelled call: %q, %v", b, err)
	}
}

func TestGrant_SaveOverFileThatAppearedAfterPickIsRefused(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	dest := filepath.Join(e.out, "late.json")
	g := e.pickSave(dest) // absent at pick time: nothing was confirmed
	if err := os.WriteFile(dest, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.WriteGrant(ctx, g.Token, []byte("mine")), ErrExists)
	if e.read(dest) != "theirs" {
		t.Fatalf("content = %q", e.read(dest))
	}
	noTemp(t, e.out)

	e.put("src.bin", "data")
	g = e.pickSave(filepath.Join(e.out, "late.bin"))
	if err := os.WriteFile(filepath.Join(e.out, "late.bin"), []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.ExportFile(ctx, "ws", "src.bin", g.Token), ErrExists)
	if e.read(filepath.Join(e.out, "late.bin")) != "theirs" {
		t.Fatal("export replaced a file the user was not asked about")
	}
	noTemp(t, e.out)
}

func TestGrant_SaveRaceCreatedBetweenCheckAndRename(t *testing.T) {
	e := newEnv(t, Limits{})
	dest := filepath.Join(e.out, "race.json")
	g := e.pickSave(dest)
	e.m.beforeRename = func() error {
		return os.WriteFile(dest, []byte("theirs"), 0o600)
	}
	wantErr(t, e.m.WriteGrant(context.Background(), g.Token, []byte("mine")), ErrExists)
	if e.read(dest) != "theirs" {
		t.Fatalf("content = %q", e.read(dest))
	}
	noTemp(t, e.out)
}

func TestGrant_SaveExportOverConfirmedFileReplaces(t *testing.T) {
	e := newEnv(t, Limits{})
	e.put("src.bin", "new")
	dest := e.outside("old.bin", "old")
	g := e.pickSave(dest)
	if err := e.m.ExportFile(context.Background(), "ws", "src.bin", g.Token); err != nil || e.read(dest) != "new" {
		t.Fatalf("export: %v, %q", err, e.read(dest))
	}
}

func TestChoose_CooldownAfterCancelledDialog(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	e.dlg.answers = append(e.dlg.answers, nil) // the user cancels
	gs, err := e.m.ChooseOpenFile(ctx, ChooseOptions{})
	if err != nil || len(gs) != 0 {
		t.Fatalf("cancelled dialog = %v, %v", gs, err)
	}
	_, err = e.m.ChooseOpenFile(ctx, ChooseOptions{})
	wantErr(t, err, ErrBusy)
	e.clock.advance(dialogCooldown)
	p := e.outside("a.txt", "a")
	e.pickOpen(p) // fails the test if still refused
}

func TestChoose_NoCooldownAfterAPick(t *testing.T) {
	e := newEnv(t, Limits{})
	e.pickOpen(e.outside("a.txt", "a"))
	e.pickOpen(e.outside("b.txt", "b"))
}
