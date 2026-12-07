package files

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenGrant_StreamsAndIsSingleUse(t *testing.T) {
	e := newEnv(t, Limits{})
	g := e.pickOpen(e.outside("a.csv", "a,b\n1,2\n"))
	rc, size, err := e.m.OpenGrant(context.Background(), g.Token, 1<<20)
	if err != nil || size != 8 {
		t.Fatalf("OpenGrant = %d, %v", size, err)
	}
	b, err := io.ReadAll(rc)
	if err != nil || string(b) != "a,b\n1,2\n" {
		t.Fatalf("read %q, %v", b, err)
	}
	if err := rc.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err = e.m.OpenGrant(context.Background(), g.Token, 1<<20)
	wantErr(t, err, ErrGrant)
}

func TestOpenGrant_RefusesOverLimitAndWrongKind(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	g := e.pickOpen(e.outside("big.csv", strings.Repeat("x", 100)))
	_, _, err := e.m.OpenGrant(ctx, g.Token, 50)
	wantErr(t, err, ErrTooLarge)
	_, _, err = e.m.OpenGrant(ctx, g.Token, 500) // used up by the refusal
	wantErr(t, err, ErrGrant)
	save := e.pickSave(filepath.Join(e.out, "n.csv"))
	_, _, err = e.m.OpenGrant(ctx, save.Token, 500)
	wantErr(t, err, ErrGrant)
}

func TestOpenGrant_StopsWhenContextEnds(t *testing.T) {
	e := newEnv(t, Limits{})
	g := e.pickOpen(e.outside("a.csv", "abc"))
	ctx, cancel := context.WithCancel(context.Background())
	rc, _, err := e.m.OpenGrant(ctx, g.Token, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	cancel()
	if _, err := rc.Read(make([]byte, 4)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read after cancel = %v", err)
	}
}

func TestWriteGrantStream_WritesNewFile0600(t *testing.T) {
	e := newEnv(t, Limits{})
	p := filepath.Join(e.out, "new.csv")
	g := e.pickSave(p)
	if err := e.m.WriteGrantStream(context.Background(), g.Token, strings.NewReader("a,b\n"), 100); err != nil {
		t.Fatal(err)
	}
	if e.read(p) != "a,b\n" {
		t.Fatalf("content %q", e.read(p))
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	noTemp(t, e.out)
	wantErr(t, e.m.WriteGrantStream(context.Background(), g.Token, strings.NewReader("x"), 100), ErrGrant)
}

func TestWriteGrantStream_FailureLeavesTargetAndNoTemp(t *testing.T) {
	e := newEnv(t, Limits{})
	p := e.outside("old.csv", "old")
	g := e.pickSave(p) // existed when picked: may be replaced
	boom := errors.New("boom")
	err := e.m.WriteGrantStream(context.Background(), g.Token, io.MultiReader(strings.NewReader("new"), errReader{boom}), 100)
	if err == nil {
		t.Fatal("expected a failure")
	}
	if e.read(p) != "old" {
		t.Fatalf("target changed: %q", e.read(p))
	}
	noTemp(t, filepath.Dir(p))
	g = e.pickSave(p)
	wantErr(t, e.m.WriteGrantStream(context.Background(), g.Token, bytes.NewReader(make([]byte, 101)), 100), ErrTooLarge)
	if e.read(p) != "old" {
		t.Fatal("target changed by an oversize write")
	}
	noTemp(t, filepath.Dir(p))
}

func TestWriteGrantStream_NoOverwriteOfFileThatAppearedAfterPick(t *testing.T) {
	e := newEnv(t, Limits{})
	p := filepath.Join(e.out, "late.csv")
	g := e.pickSave(p)
	if err := os.WriteFile(p, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantErr(t, e.m.WriteGrantStream(context.Background(), g.Token, strings.NewReader("x"), 100), ErrExists)
	if e.read(p) != "mine" {
		t.Fatal("file replaced")
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
