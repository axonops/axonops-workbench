package scripts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeFiles struct {
	mu    sync.Mutex
	paths map[string]string
}

func (f *fakeFiles) TakeFile(_ context.Context, token string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.paths[token]
	if !ok {
		return "", errors.New("no such grant")
	}
	delete(f.paths, token)
	return p, nil
}

type fakeConfirm struct {
	answer bool
	err    error
	calls  []Prompt
	hook   func()
}

func (f *fakeConfirm) Confirm(_ context.Context, _ string, p Prompt) (bool, error) {
	f.calls = append(f.calls, p)
	if f.hook != nil {
		f.hook()
	}
	return f.answer, f.err
}

type fakeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *fakeLog) AddLog(_ context.Context, level, msg string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, level+": "+msg)
	return nil
}

type env struct {
	t       *testing.T
	m       *Manager
	files   *fakeFiles
	confirm *fakeConfirm
	log     *fakeLog
	dir     string // config folder
	work    string // where scripts live
	n       int
}

func newEnv(t *testing.T, opts ...Option) *env {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test programs are shell scripts")
	}
	e := &env{t: t, files: &fakeFiles{paths: map[string]string{}}, confirm: &fakeConfirm{answer: true}, log: &fakeLog{}}
	e.dir = realDir(t)
	e.work = realDir(t)
	all := append([]Option{
		WithDir(e.dir), WithFiles(e.files), WithConfirm(e.confirm), WithLogger(e.log),
		WithLimits(5*time.Second, 20*time.Second, 4096),
		WithEnviron(func() []string {
			return []string{"PATH=" + os.Getenv("PATH"), "HOME=/home/x", "LANG=C", "LC_ALL=C", "LCX=1", "SECRET_TOKEN=hunter2", "AWS_SECRET_ACCESS_KEY=k", "SSH_AUTH_SOCK=/tmp/agent", "HTTPS_PROXY=http://p"}
		}),
	}, opts...)
	e.m = NewManager(all...)
	return e
}

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// script writes an executable shell script and returns a grant for it.
func (e *env) script(body string) (path, grant string) {
	e.t.Helper()
	e.n++
	path = filepath.Join(e.work, "s"+string(rune('a'+e.n))+".sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		e.t.Fatal(err)
	}
	grant = "aa" + string(rune('a'+e.n))
	e.files.paths[grant] = path
	return path, grant
}

// approve adds a script to a phase of connection c1 of workspace w1.
func (e *env) approve(phase, body string) string {
	e.t.Helper()
	_, g := e.script(body)
	cfg, err := e.m.Add(context.Background(), "w1", "c1", phase, g)
	if err != nil {
		e.t.Fatalf("Add: %v", err)
	}
	items := cfg.Pre
	if phase == Post {
		items = cfg.Post
	}
	return items[len(items)-1].ID
}

func (e *env) enable() {
	e.t.Helper()
	cfg, err := e.m.SetEnabled(context.Background(), "main", "w1", "c1", true)
	if err != nil || !cfg.Enabled {
		e.t.Fatalf("SetEnabled: %+v %v", cfg, err)
	}
}

func (e *env) run(phase string) (RunResult, error) {
	return e.m.Run(context.Background(), "w1", "c1", phase)
}

func (e *env) noPath(err error) {
	e.t.Helper()
	if err != nil && (strings.Contains(err.Error(), e.work) || strings.Contains(err.Error(), e.dir)) {
		e.t.Fatalf("error carries a path: %v", err)
	}
}

func wantIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestAddListRemove(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	path, g := e.script("exit 0")
	cfg, err := e.m.Add(ctx, "w1", "c1", Pre, g)
	if err != nil || cfg.Enabled || len(cfg.Pre) != 1 || cfg.Pre[0].Name != filepath.Base(path) || cfg.Pre[0].Status != StatusOK {
		t.Fatalf("Add: %+v %v", cfg, err)
	}
	if strings.Contains(cfg.Pre[0].ID, string(filepath.Separator)) {
		t.Fatalf("id looks like a path: %q", cfg.Pre[0].ID)
	}
	// The grant was used up.
	_, err = e.m.Add(ctx, "w1", "c1", Pre, g)
	wantIs(t, err, ErrGrant)

	got, err := e.m.List(ctx, "w1", "c1")
	if err != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatalf("List: %+v %v", got, err)
	}
	if other, _ := e.m.List(ctx, "w1", "c2"); len(other.Pre) != 0 || other.Enabled {
		t.Fatalf("another connection has programs: %+v", other)
	}

	_, err = e.m.Remove(ctx, "w1", "c1", Pre, "nope")
	wantIs(t, err, ErrNotFound)
	_, err = e.m.Remove(ctx, "w1", "c1", Post, cfg.Pre[0].ID)
	wantIs(t, err, ErrNotFound)
	cfg, err = e.m.Remove(ctx, "w1", "c1", Pre, cfg.Pre[0].ID)
	if err != nil || len(cfg.Pre) != 0 {
		t.Fatalf("Remove: %+v %v", cfg, err)
	}
}

func TestStoreIsPrivateAndHoldsNoOutput(t *testing.T) {
	e := newEnv(t)
	e.approve(Pre, "exit 0")
	fi, err := os.Stat(filepath.Join(e.dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	left, _ := filepath.Glob(filepath.Join(e.dir, "*.tmp"))
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestAddRefusesWhatCannotBeRun(t *testing.T) {
	ctx := context.Background()
	t.Run("not executable", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := e.m.Add(ctx, "w1", "c1", Pre, g)
		wantIs(t, err, ErrRefused)
		e.noPath(err)
	})
	t.Run("inside a folder the page can write", func(t *testing.T) {
		e := newEnv(t)
		e.m = NewManager(WithDir(e.dir), WithFiles(e.files), WithGuard(func(dir string) bool { return dir == e.work }))
		_, g := e.script("exit 0")
		_, err := e.m.Add(ctx, "w1", "c1", Pre, g)
		wantIs(t, err, ErrRefused)
	})
	t.Run("too large", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if err := os.WriteFile(p, []byte("#!/bin/sh\n#"+strings.Repeat("x", MaxFileBytes)), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := e.m.Add(ctx, "w1", "c1", Pre, g)
		wantIs(t, err, ErrRefused)
	})
	t.Run("a link on the way", func(t *testing.T) {
		e := newEnv(t)
		p, _ := e.script("exit 0")
		link := filepath.Join(e.dir, "link.sh")
		if err := os.Symlink(p, link); err != nil {
			t.Fatal(err)
		}
		e.files.paths["bad"] = link
		_, err := e.m.Add(ctx, "w1", "c1", Pre, "bad")
		wantIs(t, err, ErrRefused)
	})
	t.Run("relative path from a bad grant source", func(t *testing.T) {
		e := newEnv(t)
		e.files.paths["rel"] = "run.sh"
		_, err := e.m.Add(ctx, "w1", "c1", Pre, "rel")
		wantIs(t, err, ErrRefused)
	})
	t.Run("unknown grant", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.m.Add(ctx, "w1", "c1", Pre, "ffff")
		wantIs(t, err, ErrGrant)
	})
	t.Run("windows only takes programs", func(t *testing.T) {
		m := NewManager(WithGOOS("windows"))
		if m.runnable(`C:\x\a.bat`, 0o755) || m.runnable(`C:\x\a.cmd`, 0o755) || m.runnable(`C:\x\a.ps1`, 0o755) || !m.runnable(`C:\x\a.EXE`, 0o644) {
			t.Fatal("unexpected rule for windows")
		}
	})
}

func TestAddRefusesBadInput(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, g := e.script("exit 0")
	for name, c := range map[string][4]string{
		"phase":         {"w1", "c1", "during", g},
		"empty grant":   {"w1", "c1", Pre, ""},
		"workspace dot": {"../x", "c1", Pre, g},
		"connection":    {"w1", "c/1", Pre, g},
		"empty ids":     {"", "", Pre, g},
	} {
		_, err := e.m.Add(ctx, c[0], c[1], c[2], c[3])
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.m.Run(ctx, "w1", "c1", "x"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("run phase: %v", err)
	}
}

func TestLimitsPerPhase(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < MaxPerPhase; i++ {
		e.approve(Pre, "exit 0")
	}
	_, g := e.script("exit 0")
	_, err := e.m.Add(context.Background(), "w1", "c1", Pre, g)
	wantIs(t, err, ErrTooMany)
}

func TestEnablingNeedsAYesAndNamesThePrograms(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.approve(Pre, "exit 0")
	e.approve(Post, "exit 0")

	e.confirm.answer = false
	cfg, err := e.m.SetEnabled(ctx, "main", "w1", "c1", true)
	if err != nil || cfg.Enabled {
		t.Fatalf("a no enabled it: %+v %v", cfg, err)
	}
	e.confirm.err = errors.New("dismissed")
	cfg, err = e.m.SetEnabled(ctx, "main", "w1", "c1", true)
	if err == nil || cfg.Enabled {
		t.Fatalf("no answer enabled it: %+v %v", cfg, err)
	}
	e.confirm.err = nil
	e.confirm.answer = true
	cfg, err = e.m.SetEnabled(ctx, "main", "w1", "c1", true)
	if err != nil || !cfg.Enabled {
		t.Fatalf("a yes did not enable: %+v %v", cfg, err)
	}
	msg := e.confirm.calls[len(e.confirm.calls)-1].Message
	if !strings.Contains(msg, cfg.Pre[0].Name) || !strings.Contains(msg, cfg.Post[0].Name) || strings.Contains(msg, e.work) {
		t.Fatalf("prompt: %q", msg)
	}
	// Off needs no question.
	n := len(e.confirm.calls)
	cfg, err = e.m.SetEnabled(ctx, "main", "w1", "c1", false)
	if err != nil || cfg.Enabled || len(e.confirm.calls) != n {
		t.Fatalf("off: %+v %v", cfg, err)
	}
	// Nothing to enable.
	_, err = e.m.SetEnabled(ctx, "main", "w1", "other", true)
	wantIs(t, err, ErrNotFound)
}

func TestAChangeSwitchesTheConnectionOff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.approve(Pre, "exit 0")
	e.enable()
	_, g := e.script("exit 0")
	cfg, err := e.m.Add(ctx, "w1", "c1", Pre, g)
	if err != nil || cfg.Enabled {
		t.Fatalf("add left it on: %+v %v", cfg, err)
	}
	e.enable()
	cfg, err = e.m.Remove(ctx, "w1", "c1", Pre, id)
	if err != nil || cfg.Enabled {
		t.Fatalf("remove left it on: %+v %v", cfg, err)
	}
}

func TestEnablingRefusesWhenTheListChangedWhileAsking(t *testing.T) {
	e := newEnv(t)
	e.approve(Pre, "exit 0")
	e.confirm.hook = func() {
		_, g := e.script("exit 0")
		if _, err := e.m.Add(context.Background(), "w1", "c1", Pre, g); err != nil {
			t.Error(err)
		}
	}
	cfg, err := e.m.SetEnabled(context.Background(), "main", "w1", "c1", true)
	if err != nil || cfg.Enabled {
		t.Fatalf("enabled a list that was not shown: %+v %v", cfg, err)
	}
}

func TestRunRefusesWhenNotEnabled(t *testing.T) {
	e := newEnv(t)
	marker := filepath.Join(e.work, "ran")
	e.approve(Pre, "touch "+marker)
	_, err := e.run(Pre)
	wantIs(t, err, ErrDisabled)
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the program ran")
	}
	// No program in the phase: nothing to run, nothing refused.
	res, err := e.run(Post)
	if err != nil || res.Ran != 0 {
		t.Fatalf("empty phase: %+v %v", res, err)
	}
}

func TestRunHappyPathInOrderWithACleanEnvironment(t *testing.T) {
	e := newEnv(t)
	out := filepath.Join(e.work, "out")
	e.approve(Pre, "echo first >> "+out)
	e.approve(Pre, "echo \"args=$# cwd=$(pwd)\" >> "+out+"; env | sort >> "+out+"; echo noise; echo more 1>&2")
	e.enable()
	res, err := e.run(Pre)
	if err != nil || res.Ran != 2 {
		t.Fatalf("run: %+v %v", res, err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.HasPrefix(text, "first\n") || !strings.Contains(text, "args=0 cwd="+e.work) {
		t.Fatalf("order, arguments or folder wrong:\n%s", text)
	}
	for _, bad := range []string{"SECRET_TOKEN", "hunter2", "AWS_SECRET", "SSH_AUTH_SOCK", "HTTPS_PROXY"} {
		if strings.Contains(text, bad) {
			t.Fatalf("environment leaked %q:\n%s", bad, text)
		}
	}
	for _, good := range []string{"PATH=", "HOME=/home/x", "LANG=C", "LC_ALL=C"} {
		if !strings.Contains(text, good) {
			t.Fatalf("environment lacks %q", good)
		}
	}
	if strings.Contains(text, "LCX=1") {
		t.Fatal("a variable that only looks like LC_ was passed")
	}
	// The log has one line per program, with no path and no output.
	if len(e.log.lines) != 2 {
		t.Fatalf("log: %v", e.log.lines)
	}
	for _, l := range e.log.lines {
		if strings.Contains(l, e.work) || strings.Contains(l, "noise") {
			t.Fatalf("log line: %q", l)
		}
	}
}

func TestRunStopsAtTheFirstFailure(t *testing.T) {
	e := newEnv(t)
	marker := filepath.Join(e.work, "third")
	e.approve(Pre, "exit 0")
	e.approve(Pre, "echo secret-output; exit 3")
	e.approve(Pre, "touch "+marker)
	e.enable()
	res, err := e.run(Pre)
	wantIs(t, err, ErrFailed)
	var re *RunError
	if !errors.As(err, &re) || re.Index != 2 || re.Count != 3 || re.Status != 3 || res.Ran != 1 {
		t.Fatalf("result: %+v %+v", res, re)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("a program ran after a failure")
	}
	if strings.Contains(err.Error(), "secret-output") {
		t.Fatal("program output in the error")
	}
	e.noPath(err)
	if Code(err) != "script-failed" {
		t.Fatalf("code %q", Code(err))
	}
}

func TestRunTimeoutKillsTheWholeGroup(t *testing.T) {
	e := newEnv(t, WithLimits(400*time.Millisecond, 0, 0))
	child := filepath.Join(e.work, "child-survived")
	e.approve(Pre, "(sleep 2; touch "+child+") & sleep 30")
	e.enable()
	start := time.Now()
	_, err := e.run(Pre)
	wantIs(t, err, ErrTimeout)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	e.noPath(err)
	time.Sleep(2500 * time.Millisecond)
	if _, statErr := os.Stat(child); statErr == nil {
		t.Fatal("a child of the program outlived the time limit")
	}
}

func TestRunOutputOverTheLimitFails(t *testing.T) {
	e := newEnv(t, WithLimits(0, 0, 1024))
	e.approve(Pre, "yes data")
	e.enable()
	start := time.Now()
	_, err := e.run(Pre)
	wantIs(t, err, ErrOutputTooLarge)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	e.noPath(err)
	if Code(err) != "script-output" {
		t.Fatalf("code %q", Code(err))
	}
}

func TestRunOutputUnderTheLimitIsFine(t *testing.T) {
	e := newEnv(t, WithLimits(0, 0, 1024))
	e.approve(Pre, "head -c 1000 /dev/zero | tr '\\0' x; head -c 20 /dev/zero | tr '\\0' y 1>&2")
	e.enable()
	if res, err := e.run(Pre); err != nil || res.Ran != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRunAProgramThatLeavesADaemonHoldingItsOutput(t *testing.T) {
	e := newEnv(t)
	e.approve(Pre, "sleep 4 &\nexit 0")
	e.enable()
	start := time.Now()
	res, err := e.run(Pre)
	if err != nil || res.Ran != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if d := time.Since(start); d > 3500*time.Millisecond {
		t.Fatalf("waited for the daemon: %v", d)
	}
}

func TestRunChecksTheFileAgain(t *testing.T) {
	ctx := context.Background()
	t.Run("changed", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if _, err := e.m.Add(ctx, "w1", "c1", Pre, g); err != nil {
			t.Fatal(err)
		}
		e.enable()
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch "+filepath.Join(e.work, "evil")+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := e.run(Pre)
		wantIs(t, err, ErrChanged)
		if _, statErr := os.Stat(filepath.Join(e.work, "evil")); statErr == nil {
			t.Fatal("the changed file ran")
		}
		cfg, _ := e.m.List(ctx, "w1", "c1")
		if cfg.Pre[0].Status != StatusChanged {
			t.Fatalf("status %q", cfg.Pre[0].Status)
		}
	})
	t.Run("missing", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if _, err := e.m.Add(ctx, "w1", "c1", Pre, g); err != nil {
			t.Fatal(err)
		}
		e.enable()
		_ = os.Remove(p)
		_, err := e.run(Pre)
		wantIs(t, err, ErrMissing)
		e.noPath(err)
	})
	t.Run("replaced by a link", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if _, err := e.m.Add(ctx, "w1", "c1", Pre, g); err != nil {
			t.Fatal(err)
		}
		e.enable()
		other := filepath.Join(e.dir, "other.sh")
		b, _ := os.ReadFile(p)
		if err := os.WriteFile(other, b, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(p)
		if err := os.Symlink(other, p); err != nil {
			t.Fatal(err)
		}
		_, err := e.run(Pre)
		wantIs(t, err, ErrRefused)
	})
	t.Run("no longer executable", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if _, err := e.m.Add(ctx, "w1", "c1", Pre, g); err != nil {
			t.Fatal(err)
		}
		e.enable()
		_ = os.Chmod(p, 0o644)
		_, err := e.run(Pre)
		wantIs(t, err, ErrRefused)
	})
	t.Run("folder now guarded", func(t *testing.T) {
		e := newEnv(t)
		guarded := false
		e.m.refuse = func(string) bool { return guarded }
		e.approve(Pre, "exit 0")
		e.enable()
		guarded = true
		_, err := e.run(Pre)
		wantIs(t, err, ErrRefused)
	})
	t.Run("not a program", func(t *testing.T) {
		e := newEnv(t)
		p, g := e.script("exit 0")
		if err := os.WriteFile(p, []byte("not a program, no interpreter line\n\x00\x01"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.Add(ctx, "w1", "c1", Pre, g); err != nil {
			t.Fatal(err)
		}
		e.enable()
		_, err := e.run(Pre)
		wantIs(t, err, ErrStart)
		e.noPath(err)
		if Code(err) != "script-start" {
			t.Fatalf("code %q", Code(err))
		}
	})
}

func TestRunOnePerConnectionAtATime(t *testing.T) {
	e := newEnv(t)
	e.approve(Pre, "sleep 1")
	e.enable()
	done := make(chan error, 1)
	go func() { _, err := e.run(Pre); done <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		e.m.mu.Lock()
		busy := e.m.running["w1/c1"]
		e.m.mu.Unlock()
		if busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err := e.run(Pre)
	wantIs(t, err, ErrBusy)
	if err := <-done; err != nil {
		t.Fatalf("first run: %v", err)
	}
}

func TestRunStopsWhenTheCallIsCanceled(t *testing.T) {
	e := newEnv(t)
	e.approve(Pre, "sleep 30")
	e.enable()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := e.m.Run(ctx, "w1", "c1", Pre)
	wantIs(t, err, context.Canceled)
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not stop")
	}
}

func TestEnvironmentAllowlist(t *testing.T) {
	env := func() []string {
		return []string{"Path=C:\\x", "SystemRoot=C:\\W", "ComSpec=C:\\cmd.exe", "APPDATA=C:\\a", "TOKEN=1", "=C:=C:\\", "NOEQUALS"}
	}
	m := NewManager(WithGOOS("windows"), WithEnviron(env))
	got := m.cleanEnv()
	want := []string{"Path=C:\\x", "SystemRoot=C:\\W"}
	if !slices.Equal(got, want) {
		t.Fatalf("windows env %v, want %v", got, want)
	}
	m = NewManager(WithGOOS("linux"), WithEnviron(func() []string { return []string{"path=/x", "PATH=/y", "LC_=1", "LC_TIME=C"} }))
	if got := m.cleanEnv(); !slices.Equal(got, []string{"PATH=/y", "LC_TIME=C"}) {
		t.Fatalf("unix env %v", got)
	}
	if got := NewManager(WithEnviron(func() []string { return nil })).cleanEnv(); got == nil {
		t.Fatal("a nil environment would be inherited")
	}
}

func TestDisplayNameIsSafe(t *testing.T) {
	got := displayName("a\nb\u202ec\x00" + strings.Repeat("é", 200))
	if strings.ContainsAny(got, "\n\x00\u202e") || len([]rune(got)) > maxName+3 {
		t.Fatalf("%q", got)
	}
}

func TestServiceNeedsItsParts(t *testing.T) {
	m := NewManager()
	ctx := context.Background()
	if _, err := m.List(ctx, "w1", "c1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("list: %v", err)
	}
	if _, err := m.Add(ctx, "w1", "c1", Pre, "aa"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("add: %v", err)
	}
}

func TestStoreThatIsNotOursIsRefused(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(filepath.Join(e.dir, storeFile), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := e.m.List(context.Background(), "w1", "c1")
	wantIs(t, err, ErrUnavailable)
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeFor[*Service]()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if want := []string{"Add", "List", "Remove", "Run", "SetEnabled"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("methods %v, want %v", got, want)
	}
	if _, embedded := reflect.TypeFor[Service]().FieldByName("Manager"); embedded {
		t.Fatal("Service embeds the Manager")
	}
}
