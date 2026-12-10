package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStatGrant_ReportsNameAndSizeAndKeepsTheGrant(t *testing.T) {
	e := newEnv(t, Limits{})
	g := e.pickOpen(e.outside("a.cql", "SELECT 1;"))
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		info, err := e.m.StatGrant(ctx, g.Token)
		if err != nil || info != (GrantInfo{Name: "a.cql", Size: 9}) {
			t.Fatalf("StatGrant = %+v, %v", info, err)
		}
	}
	if b, err := e.m.ReadGrant(ctx, g.Token); err != nil || string(b) != "SELECT 1;" {
		t.Fatalf("grant not kept: %q, %v", b, err)
	}
}

func TestStatGrant_RefusesWhatIsNotAnOpenFileGrant(t *testing.T) {
	e := newEnv(t, Limits{GrantTTL: time.Minute})
	ctx := context.Background()
	save := e.pickSave(filepath.Join(e.out, "new.txt"))
	folder := e.pickFolder(e.out)
	for _, tok := range []string{"", "x", save.Token, folder.Token} {
		_, err := e.m.StatGrant(ctx, tok)
		wantErr(t, err, ErrGrant)
	}
	g := e.pickOpen(e.outside("a.txt", "a"))
	e.clock.advance(time.Minute)
	_, err := e.m.StatGrant(ctx, g.Token)
	wantErr(t, err, ErrGrant)
}

func TestStatGrant_FileGoneOrNotRegular(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	p := e.outside("gone.txt", "x")
	g := e.pickOpen(p)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	_, err := e.m.StatGrant(ctx, g.Token)
	wantErr(t, err, ErrNotFound)

	// A file swapped for a folder after the pick.
	q := e.outside("swapped.txt", "x")
	g = e.pickOpen(q)
	if err := os.Remove(q); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(q, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = e.m.StatGrant(ctx, g.Token)
	wantErr(t, err, ErrNotRegular)
}

func TestStatGrant_ServiceHidesDetail(t *testing.T) {
	e := newEnv(t, Limits{})
	s := NewService(e.m)
	_, err := s.StatGrant(context.Background(), "nope")
	wantErr(t, err, ErrGrant)
}
