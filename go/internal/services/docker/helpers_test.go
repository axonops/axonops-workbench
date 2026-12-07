package docker

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// fakeRunner records the commands and answers from a handler, so no docker is
// needed.
type fakeRunner struct {
	mu     sync.Mutex
	cmds   []Command
	handle func(ctx context.Context, c Command) (Output, error)
}

func (f *fakeRunner) Run(ctx context.Context, c Command) (Output, error) {
	f.mu.Lock()
	f.cmds = append(f.cmds, c)
	h := f.handle
	f.mu.Unlock()
	if h == nil {
		return Output{}, nil
	}
	return h(ctx, c)
}

func (f *fakeRunner) commands() []Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Command(nil), f.cmds...)
}

func (f *fakeRunner) last(t *testing.T) Command {
	t.Helper()
	c := f.commands()
	if len(c) == 0 {
		t.Fatal("no command ran")
	}
	return c[len(c)-1]
}

type cfgMap map[string]string

func (c cfgMap) Get(_ context.Context, section, key string) (string, bool, error) {
	v, ok := c[section+"."+key]
	return v, ok, nil
}

type logLines struct {
	mu sync.Mutex
	l  []string
}

func (s *logLines) AddLog(_ context.Context, _, msg string) error {
	s.mu.Lock()
	s.l = append(s.l, msg)
	s.mu.Unlock()
	return nil
}

func (s *logLines) all() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.l, "\n")
}

type env struct {
	t      *testing.T
	root   string
	bin    string
	files  *files.Manager
	run    *fakeRunner
	cfg    cfgMap
	log    *logLines
	m      *Manager
	port   int
	hostEn []string
}

func exeName(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}

func writeExe(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, exeName(name))
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// newEnv builds a manager over a real files root and a fake runner, with a
// fake docker executable on the PATH.
func newEnv(t *testing.T, opts ...Option) *env {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "localclusters")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fm, err := files.NewManager([]files.RootSpec{{Name: files.RootLocalClusters, Dir: root}})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, root: root, bin: filepath.Join(base, "bin"), files: fm, run: &fakeRunner{}, cfg: cfgMap{}, log: &logLines{}}
	writeExe(t, e.bin, "docker")
	e.hostEn = []string{
		"PATH=" + e.bin,
		"HOME=" + base,
		"DOCKER_HOST=unix:///run/test.sock",
		"APP_SECRET_TOKEN=do-not-pass",
		"AWS_SECRET_ACCESS_KEY=do-not-pass",
	}
	e.port = 40000
	all := append([]Option{
		WithConfig(e.cfg),
		WithLogger(e.log),
		WithRunner(e.run),
		WithEnviron(func() []string { return e.hostEn }, runtime.GOOS),
		WithGroupCheck(func() bool { return true }),
		WithDefaultDirs(noDefaultDirs),
		WithPortPicker(func() (int, error) { e.port++; return e.port, nil }),
	}, opts...)
	e.m = NewManager(fm, all...)
	t.Cleanup(e.m.Shutdown)
	return e
}

// seed creates a project folder with a compose file and a list entry.
func (e *env) seed(folder, compose string) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.files.Mkdir(ctx, rootName, folder); err != nil {
		e.t.Fatal(err)
	}
	if err := e.files.WriteFile(ctx, rootName, folder+"/"+composeFile, []byte(compose)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) writeList(content string) {
	e.t.Helper()
	if err := e.files.WriteFile(context.Background(), rootName, metaFile, []byte(content)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) readFile(rel string) string {
	e.t.Helper()
	b, err := e.files.ReadFile(context.Background(), rootName, rel)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// noDefaultDirs keeps the host's own docker or podman out of the tests.
func noDefaultDirs(string, string, func(string) string) []string { return nil }
