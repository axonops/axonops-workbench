package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeDialogs answers Choose from a queue. If block is set it waits for it
// (or for the context) first.
type fakeDialogs struct {
	mu      sync.Mutex
	answers [][]string
	err     error
	block   chan struct{}
	started chan struct{}
	reqs    []DialogRequest
}

func (f *fakeDialogs) Choose(ctx context.Context, req DialogRequest) ([]string, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if len(f.answers) == 0 {
		return nil, nil
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	return a, nil
}

type env struct {
	t     *testing.T
	m     *Manager
	svc   *Service
	dir   string // holds every root and the outside folder
	ws    string // the "ws" root folder
	out   string // a folder outside every root
	clock *fakeClock
	dlg   *fakeDialogs
}

func newEnv(t *testing.T, limits Limits) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{
		t: t, dir: dir,
		ws:    filepath.Join(dir, "ws"),
		out:   filepath.Join(dir, "outside"),
		clock: &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		dlg:   &fakeDialogs{},
	}
	for _, d := range []string{e.ws, e.out, filepath.Join(dir, "blobs"), filepath.Join(dir, "logs")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m, err := NewManager([]RootSpec{
		{Name: "ws", Dir: e.ws},
		{Name: "blobs", Dir: filepath.Join(dir, "blobs"), Suffixes: []string{".blob"}},
		{Name: "logs", Dir: filepath.Join(dir, "logs"), ReadOnly: true},
	}, WithLimits(limits), WithClock(e.clock.now), WithDialogs(e.dlg))
	if err != nil {
		t.Fatal(err)
	}
	e.m, e.svc = m, NewService(m)
	return e
}

func (e *env) put(rel, content string) string {
	e.t.Helper()
	p := filepath.Join(e.ws, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) outside(name, content string) string {
	e.t.Helper()
	p := filepath.Join(e.out, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) read(p string) string {
	e.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func (e *env) symlink(target, rel string) {
	e.t.Helper()
	if runtime.GOOS == "windows" {
		e.t.Skip("symlinks need privileges on Windows")
	}
	if err := os.Symlink(target, filepath.Join(e.ws, filepath.FromSlash(rel))); err != nil {
		e.t.Fatal(err)
	}
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func noTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), tmpSuffix) {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func names(infos []Info) []string {
	out := make([]string, 0, len(infos))
	for _, i := range infos {
		out = append(out, i.Name)
	}
	return out
}

func sameStrings(a, b []string) bool { return slices.Equal(a, b) }

func skipIfRoot(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits are not enforced here")
	}
}
