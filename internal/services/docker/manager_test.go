package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func ok(out string) func(context.Context, Command) (Output, error) {
	return func(context.Context, Command) (Output, error) { return Output{Data: []byte(out)}, nil }
}

func TestCreate_WritesComposeAndList(t *testing.T) {
	e := newEnv(t)
	p, err := e.m.Create(context.Background(), CreateRequest{Name: "my cluster", CassandraVersion: "4.1", Nodes: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !validFolder(p.Folder) || p.Name != "my cluster" || p.CassandraVersion != "4.1" || p.Nodes != 3 || !p.AxonOps {
		t.Fatalf("project = %+v", p)
	}
	data := e.readFile(p.Folder + "/" + composeFile)
	for _, n := range []string{"cassandra-0:", "cassandra-1:", "cassandra-2:", "axon-dash:", "axon-server:", "opensearch:"} {
		if !strings.Contains(data, n) {
			t.Errorf("compose lacks %q", n)
		}
	}
	if strings.Contains(data, "cassandra-3:") {
		t.Error("too many nodes")
	}
	if p.Ports.Cassandra != 40001 || p.Ports.AxonOps != axonopsHostPort {
		t.Fatalf("ports = %+v", p.Ports)
	}
	if got, _ := e.m.Ports(context.Background(), p.Folder); got != p.Ports {
		t.Fatalf("Ports = %+v, want %+v", got, p.Ports)
	}
	for _, port := range []string{"'127.0.0.1:40001:40001'", "'127.0.0.1:40002:40002'", "'127.0.0.1:40003:40003'", "'127.0.0.1:33787:3000'", "CASSANDRA_NATIVE_TRANSPORT_PORT=40003"} {
		if !strings.Contains(data, port) {
			t.Errorf("compose lacks %s", port)
		}
	}
	if _, err := os.Stat(filepath.Join(e.root, p.Folder, "snapshots")); err != nil {
		t.Fatal(err)
	}
	list, err := e.m.Projects(context.Background())
	if err != nil || len(list) != 1 || list[0] != p {
		t.Fatalf("Projects = %+v, %v", list, err)
	}
}

func TestCreate_Defaults_AndWithoutAxonOps(t *testing.T) {
	e := newEnv(t)
	f := false
	p, err := e.m.Create(context.Background(), CreateRequest{InstallAxonOps: &f})
	if err != nil {
		t.Fatal(err)
	}
	if p.CassandraVersion != "5.0" || p.Nodes != 3 || p.AxonOps || p.Ports.AxonOps != 0 {
		t.Fatalf("project = %+v", p)
	}
	data := e.readFile(p.Folder + "/" + composeFile)
	for _, n := range []string{"axon-dash:", "axon-server:"} {
		if strings.Contains(data, n) {
			t.Errorf("compose still has %q", n)
		}
	}
	// As in the Electron app, the opensearch service stays.
	if !strings.Contains(data, "image: opensearchproject/opensearch") {
		t.Error("opensearch was dropped")
	}
}

func TestCreate_InvalidRequests(t *testing.T) {
	e := newEnv(t)
	cases := map[string]CreateRequest{
		"nodes negative":    {Nodes: -1},
		"nodes too many":    {Nodes: 21},
		"version text":      {CassandraVersion: "latest"},
		"version injection": {CassandraVersion: "5.0\nimage: evil"},
		"version long":      {CassandraVersion: "1.2.3.4"},
		"version no image":  {CassandraVersion: "3.11"},
		"name control":      {Name: "a\x00b"},
		"name newline":      {Name: "a\nb"},
		"name too long":     {Name: strings.Repeat("x", maxNameBytes+1)},
		"name bad utf8":     {Name: "\xff\xfe"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := e.m.Create(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if list, _ := e.m.Projects(context.Background()); len(list) != 0 {
		t.Fatalf("projects saved: %+v", list)
	}
}

func TestCreate_CapAndCorruptList(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{MaxProjects: 2}))
	for range 2 {
		if _, err := e.m.Create(context.Background(), CreateRequest{Nodes: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.m.Create(context.Background(), CreateRequest{Nodes: 1}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("err = %v", err)
	}

	e2 := newEnv(t)
	e2.writeList("{not json")
	if _, err := e2.m.Create(context.Background(), CreateRequest{Nodes: 1}); !errors.Is(err, ErrStorage) {
		t.Fatalf("corrupt list: err = %v", err)
	}
	if got := e2.readFile(metaFile); got != "{not json" {
		t.Fatalf("corrupt list was replaced: %q", got)
	}
	if list, err := e2.m.Projects(context.Background()); err != nil || len(list) != 0 {
		t.Fatalf("Projects = %v, %v", list, err)
	}
}

func TestCreate_FailureLeavesNothingBehind(t *testing.T) {
	e := newEnv(t, WithPortPicker(func() (int, error) { return 0, errors.New("no ports") }))
	if _, err := e.m.Create(context.Background(), CreateRequest{}); err == nil {
		t.Fatal("expected an error")
	}
	entries, _ := os.ReadDir(e.root)
	if len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestProjects_LegacyEntriesKeepUnknownFieldsOnRewrite(t *testing.T) {
	e := newEnv(t)
	e.writeList(`[{"ports":{"axonops":54542,"cassandra":54543},"axonops":true,"folder":"a0a53","cassandraVersion":"5.0","nodes":1,"future":"keep-me"},{"folder":"../x"},"junk"]`)
	list, err := e.m.Projects(context.Background())
	if err != nil || len(list) != 1 || list[0].Folder != "a0a53" || list[0].Ports.Cassandra != 54543 {
		t.Fatalf("Projects = %+v, %v", list, err)
	}
	if _, err := e.m.Create(context.Background(), CreateRequest{Nodes: 1}); err != nil {
		t.Fatal(err)
	}
	got := e.readFile(metaFile)
	for _, s := range []string{`"future": "keep-me"`, `"../x"`, `"junk"`} {
		if !strings.Contains(got, s) {
			t.Errorf("rewritten list lost %s:\n%s", s, got)
		}
	}
}

func TestStart_RunsComposeUpWithArgvOnly(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.run.handle = ok("Container up\n")
	res, err := e.m.Start(context.Background(), "abc12")
	if err != nil || !res.OK || !strings.Contains(res.Output, "Container up") {
		t.Fatalf("Start = %+v, %v", res, err)
	}
	c := e.run.last(t)
	if c.Path != filepath.Join(e.bin, exeName("docker")) {
		t.Errorf("path = %q", c.Path)
	}
	want := []string{"compose", "-f", "docker-compose.yml", "-p", "cassandra_abc12", "up", "-d"}
	if !slices.Equal(c.Args, want) {
		t.Errorf("args = %v", c.Args)
	}
	if c.Dir != filepath.Join(e.root, "abc12") {
		t.Errorf("dir = %q", c.Dir)
	}
	if c.MaxOutput <= 0 {
		t.Error("output not capped")
	}
	for _, a := range append([]string{c.Path}, c.Args...) {
		if a == "sh" || a == "-c" || a == "cmd" || a == "/c" {
			t.Errorf("shell in argv: %v", c.Args)
		}
	}
}

func TestStart_FailureAndAlreadyInUse(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.run.handle = func(context.Context, Command) (Output, error) {
		return Output{Data: []byte("boom: no such image"), ExitCode: 1}, nil
	}
	res, err := e.m.Start(context.Background(), "abc12")
	if err != nil || res.OK || !strings.Contains(res.Output, "no such image") {
		t.Fatalf("Start = %+v, %v", res, err)
	}
	e.run.handle = func(context.Context, Command) (Output, error) {
		return Output{Data: []byte("port is already in use"), ExitCode: 1}, nil
	}
	res, err = e.m.Start(context.Background(), "abc12")
	if err != nil || !res.OK {
		t.Fatalf("already in use: %+v, %v", res, err)
	}
}

func TestFolderValidation_RejectsPathsAndOptions(t *testing.T) {
	e := newEnv(t)
	bad := []string{"", "../x", "a/b", `a\b`, "-p", "--x", ".", "..", "A1", "a b", "a;b", "a$(x)", strings.Repeat("a", 33), "a\x00", "é"}
	for _, f := range bad {
		for name, call := range map[string]func() error{
			"Start":     func() error { _, err := e.m.Start(context.Background(), f); return err },
			"Stop":      func() error { _, err := e.m.Stop(context.Background(), f); return err },
			"Ports":     func() error { _, err := e.m.Ports(context.Background(), f); return err },
			"IsRunning": func() error { _, err := e.m.IsRunning(context.Background(), f); return err },
			"Delete":    func() error { return e.m.Delete(context.Background(), f, false) },
			"Cancel":    func() error { _, err := e.m.Cancel(context.Background(), f); return err },
		} {
			if err := call(); !errors.Is(err, ErrInvalidRequest) {
				t.Errorf("%s(%q) = %v", name, f, err)
			}
		}
	}
	if n := len(e.run.commands()); n != 0 {
		t.Fatalf("%d commands ran", n)
	}
}

func TestStart_UnknownProject_AndLinkedFolder(t *testing.T) {
	e := newEnv(t)
	if _, err := e.m.Start(context.Background(), "nope1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, composeFile), []byte("services:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.root, "link1")); err != nil {
		t.Skip("no symlinks: ", err)
	}
	if _, err := e.m.Start(context.Background(), "link1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("linked folder: err = %v", err)
	}
	if n := len(e.run.commands()); n != 0 {
		t.Fatalf("%d commands ran", n)
	}
}

func TestStart_ToolMissing(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.hostEn = []string{"PATH=" + t.TempDir()}
	if _, err := e.m.Start(context.Background(), "abc12"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
}

func TestStart_EnvironmentIsAllowListed(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(e.run.last(t).Env, "\n")
	if strings.Contains(joined, "do-not-pass") || strings.Contains(joined, "SECRET") {
		t.Errorf("secret reached the process:\n%s", joined)
	}
	for _, want := range []string{"DOCKER_HOST=unix:///run/test.sock", "HOME=", "PATH=" + e.bin, "NO_COLOR=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("env lacks %q:\n%s", want, joined)
		}
	}
}

func TestTool_PodmanAndConfiguredFolders(t *testing.T) {
	e := newEnv(t)
	other := filepath.Join(filepath.Dir(e.bin), "podman-bin")
	pod := writeExe(t, other, "podman")
	e.cfg["features.containersManagementTool"] = "podman"
	e.cfg["containersManagementToolsPaths.podman"] = other + "|relative/dir|"
	e.seed("abc12", "services:\n")
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	c := e.run.last(t)
	if c.Path != pod {
		t.Fatalf("path = %q, want %q", c.Path, pod)
	}
	if !strings.Contains(strings.Join(c.Env, "\n"), "PATH="+other) {
		t.Fatalf("env = %v", c.Env)
	}
	if strings.Contains(strings.Join(c.Env, "\n"), "relative") {
		t.Fatal("relative folder was used")
	}

	e.cfg["features.containersManagementTool"] = "/bin/sh"
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	if got := e.run.last(t).Path; got != filepath.Join(e.bin, exeName("docker")) {
		t.Fatalf("unknown tool should mean docker, got %q", got)
	}
}

func TestStop_CancelsAStartAndRuns(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	started := make(chan struct{})
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		if slices.Contains(c.Args, "up") {
			close(started)
			<-ctx.Done()
			return Output{}, ctx.Err()
		}
		return Output{Data: []byte("down ok")}, nil
	}
	errc := make(chan error, 1)
	go func() {
		_, err := e.m.Start(context.Background(), "abc12")
		errc <- err
	}()
	<-started
	res, err := e.m.Stop(context.Background(), "abc12")
	if err != nil || !res.OK {
		t.Fatalf("Stop = %+v, %v", res, err)
	}
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v", err)
	}
	if !slices.Contains(e.run.last(t).Args, "down") {
		t.Fatalf("last = %v", e.run.last(t).Args)
	}
}

func TestStart_SecondStartIsBusy_CancelEndsIt(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	started := make(chan struct{})
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		close(started)
		<-ctx.Done()
		return Output{}, ctx.Err()
	}
	errc := make(chan error, 1)
	go func() {
		_, err := e.m.Start(context.Background(), "abc12")
		errc <- err
	}()
	<-started
	if _, err := e.m.Start(context.Background(), "abc12"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	if err := e.m.Delete(context.Background(), "abc12", false); !errors.Is(err, ErrBusy) {
		t.Fatalf("delete while starting: %v", err)
	}
	if found, err := e.m.Cancel(context.Background(), "abc12"); err != nil || !found {
		t.Fatalf("Cancel = %v, %v", found, err)
	}
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v", err)
	}
	if found, _ := e.m.Cancel(context.Background(), "abc12"); found {
		t.Fatal("Cancel found an operation after it ended")
	}
}

func TestStart_Timeout(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{StartTimeout: 20 * time.Millisecond}))
	e.seed("abc12", "services:\n")
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		<-ctx.Done()
		return Output{}, ctx.Err()
	}
	if _, err := e.m.Start(context.Background(), "abc12"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestStart_CallerContextCancelled(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	ctx, cancel := context.WithCancel(context.Background())
	e.run.handle = func(c context.Context, _ Command) (Output, error) {
		cancel()
		<-c.Done()
		return Output{}, c.Err()
	}
	if _, err := e.m.Start(ctx, "abc12"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestOperations_GlobalCap(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{MaxConcurrent: 1}))
	e.seed("aaa11", "services:\n")
	e.seed("bbb22", "services:\n")
	started := make(chan struct{})
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		close(started)
		<-ctx.Done()
		return Output{}, ctx.Err()
	}
	errc := make(chan error, 1)
	go func() { _, err := e.m.Start(context.Background(), "aaa11"); errc <- err }()
	<-started
	if _, err := e.m.Start(context.Background(), "bbb22"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	_, _ = e.m.Cancel(context.Background(), "aaa11")
	<-errc
}

func TestOutput_CappedAndCleaned(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.run.handle = func(context.Context, Command) (Output, error) {
		return Output{Data: []byte("\x1b[31mred\x1b[0m\r\nline\x00two\xff\r50%\r100%\n"), Truncated: true}, nil
	}
	res, err := e.m.Start(context.Background(), "abc12")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(res.Output, "\x1b\x00") || !utf8.ValidString(res.Output) || !res.Truncated || !strings.HasPrefix(res.Output, "red\nlinetwo") {
		t.Fatalf("output = %q", res.Output)
	}
}

func TestStop_Failure(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.run.handle = func(context.Context, Command) (Output, error) {
		return Output{Data: []byte("daemon not running"), ExitCode: 1}, nil
	}
	res, err := e.m.Stop(context.Background(), "abc12")
	if err != nil || res.OK || !strings.Contains(res.Output, "daemon") {
		t.Fatalf("Stop = %+v, %v", res, err)
	}
}

func TestRunnerFailure_IsBareErrRun(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.run.handle = func(context.Context, Command) (Output, error) {
		return Output{}, errors.New("fork/exec /home/testuser/bin/docker: permission denied")
	}
	_, err := e.m.Start(context.Background(), "abc12")
	if !errors.Is(err, ErrRun) || strings.Contains(err.Error(), "testuser") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name string
		out  Output
		want bool
	}{
		{"exit zero", Output{Data: []byte("Docker Compose version v2")}, true},
		{"non zero but version", Output{Data: []byte("compose version 1.0"), ExitCode: 1}, true},
		{"non zero", Output{Data: []byte("unknown command"), ExitCode: 125}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.run.handle = func(context.Context, Command) (Output, error) { return c.out, nil }
			r, err := e.m.Check(context.Background())
			if err != nil || r.Installed != c.want || r.Tool != "docker" || !r.GroupOK {
				t.Fatalf("Check = %+v, %v", r, err)
			}
			if got := e.run.last(t).Args; !slices.Equal(got, []string{"compose", "version"}) {
				t.Fatalf("args = %v", got)
			}
		})
	}
}

func TestCheck_NotInstalled_Podman_Group(t *testing.T) {
	e := newEnv(t, WithGroupCheck(func() bool { return false }))
	e.hostEn = []string{"PATH=" + t.TempDir()}
	r, err := e.m.Check(context.Background())
	if err != nil || r.Installed || r.Tool != "docker" || (runtime.GOOS == "linux") == r.GroupOK {
		t.Fatalf("Check = %+v, %v", r, err)
	}
	if n := len(e.run.commands()); n != 0 {
		t.Fatalf("%d commands ran", n)
	}

	e.cfg["features.containersManagementTool"] = "podman"
	pod := writeExe(t, filepath.Join(t.TempDir(), "p"), "podman")
	e.cfg["containersManagementToolsPaths.podman"] = filepath.Dir(pod)
	r, err = e.m.Check(context.Background())
	if err != nil || !r.Installed || r.Tool != "podman" || !r.GroupOK {
		t.Fatalf("podman Check = %+v, %v", r, err)
	}
	if got := e.run.last(t).Args; !slices.Equal(got, []string{"compose", "--version"}) {
		t.Fatalf("args = %v", got)
	}
}

func TestIsRunning(t *testing.T) {
	e := newEnv(t)
	e.run.handle = ok("cassandra_abc12-cassandra-0-1\n")
	running, err := e.m.IsRunning(context.Background(), "abc12")
	if err != nil || !running {
		t.Fatalf("IsRunning = %v, %v", running, err)
	}
	want := []string{"ps", "-a", "--filter", "label=com.docker.compose.project=cassandra_abc12", "--format", "{{.Names}}"}
	if got := e.run.last(t).Args; !slices.Equal(got, want) {
		t.Fatalf("args = %v", got)
	}
	e.run.handle = ok("  \n")
	if running, _ := e.m.IsRunning(context.Background(), "abc12"); running {
		t.Fatal("empty listing means not running")
	}
	e.run.handle = func(context.Context, Command) (Output, error) {
		return Output{Data: []byte("cassandra_abc12"), ExitCode: 1}, nil
	}
	if running, _ := e.m.IsRunning(context.Background(), "abc12"); running {
		t.Fatal("failed command means not running")
	}
}

func TestDelete(t *testing.T) {
	e := newEnv(t)
	a, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	b, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})

	if err := e.m.Delete(context.Background(), a.Folder, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, a.Folder)); !os.IsNotExist(err) {
		t.Fatalf("folder still there: %v", err)
	}
	if err := e.m.Delete(context.Background(), b.Folder, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, b.Folder, composeFile)); err != nil {
		t.Fatalf("kept folder lost its file: %v", err)
	}
	if list, _ := e.m.Projects(context.Background()); len(list) != 0 {
		t.Fatalf("list = %+v", list)
	}
	if err := e.m.Delete(context.Background(), a.Folder, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	// The only commands a delete runs are the checks for containers.
	for _, c := range e.run.commands() {
		if len(c.Args) == 0 || c.Args[0] != "ps" {
			t.Fatalf("Delete ran %v", c.Args)
		}
	}
}

func TestStart_MigratesOldComposeWithBackup(t *testing.T) {
	old := "services:\n  axon-dash:\n    image: x\n    command: >\n      /bin/sh -c \"sed -i 's|private_endpoints:.*|private_endpoints: http://axon-server:8080|' /etc/axonops/axon-dash.yml && run\"\n  cassandra-0:\n    image: y\n"
	e := newEnv(t, WithClock(func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.Local) }))
	e.seed("abc12", old)
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	got := e.readFile("abc12/" + composeFile)
	if strings.Contains(got, "sed") || !strings.Contains(got, "- AXONSERVER_PRIVATE_ENDPOINTS=http://axon-server:8080") {
		t.Fatalf("not migrated:\n%s", got)
	}
	if e.readFile("abc12/"+composeFile+".bak.2026030405") != old {
		t.Fatal("backup differs from the original")
	}
	if !strings.Contains(got, "cassandra-0:") {
		t.Fatal("other services lost")
	}
	// A migrated file is left alone.
	before := got
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	if e.readFile("abc12/"+composeFile) != before {
		t.Fatal("migrated twice")
	}
}

func TestMigrate_NotNeeded(t *testing.T) {
	for name, text := range map[string]string{
		"new format":   composeYAML(true, "5.0", []int{40001}),
		"sed comment":  "services:\n  axon-dash:\n    # sed -i private_endpoints /etc/axonops/axon-dash.yml\n    image: x\n",
		"no endpoints": "services:\n  axon-dash:\n    command: sed -i /etc/axonops/axon-dash.yml\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, changed := migrateCompose(text); changed {
				t.Fatal("changed")
			}
		})
	}
}

func TestMigrate_HostileEndpointFallsBack(t *testing.T) {
	text := "services:\n  axon-dash:\n    image: x\n    command: sed -i 's|private_endpoints:.*|private_endpoints: http://a$(evil)|' /etc/axonops/axon-dash.yml\n"
	got, changed := migrateCompose(text)
	if !changed || strings.Contains(got, "evil") || !strings.Contains(got, "AXONSERVER_PRIVATE_ENDPOINTS="+defaultEndpoint) {
		t.Fatalf("changed=%v\n%s", changed, got)
	}
}

func TestShutdown_StopsSavedProjects_Idempotent(t *testing.T) {
	e := newEnv(t)
	a, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	b, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	for _, p := range []Project{a, b} {
		if _, err := e.m.Start(context.Background(), p.Folder); err != nil {
			t.Fatal(err)
		}
	}
	e.m.Shutdown()
	e.m.Shutdown()
	var downs []string
	for _, c := range e.run.commands() {
		if slices.Contains(c.Args, "down") {
			downs = append(downs, c.Args[slices.Index(c.Args, "-p")+1])
		}
	}
	sort.Strings(downs)
	want := []string{"cassandra_" + a.Folder, "cassandra_" + b.Folder}
	sort.Strings(want)
	if !reflect.DeepEqual(downs, want) {
		t.Fatalf("downs = %v, want %v", downs, want)
	}
	if _, err := e.m.Start(context.Background(), a.Folder); !errors.Is(err, ErrClosed) {
		t.Fatalf("Start after Shutdown: %v", err)
	}
	if _, err := e.m.Create(context.Background(), CreateRequest{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Create after Shutdown: %v", err)
	}
}

func TestShutdown_CancelsRunningStart_BoundedParallelism(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{ShutdownParallel: 2}))
	for _, f := range []string{"aaa11", "bbb22", "ccc33", "ddd44"} {
		e.seed(f, "services:\n")
	}
	e.writeList(`[{"folder":"aaa11"},{"folder":"bbb22"},{"folder":"ccc33"},{"folder":"ddd44"}]`)
	// Shutdown only takes down projects this process started or saw running.
	for _, f := range []string{"aaa11", "bbb22", "ccc33", "ddd44"} {
		e.m.touch(f)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	two := make(chan struct{})
	var once, relOnce sync.Once
	releaseAll := func() { relOnce.Do(func() { close(release) }) }
	// Registered after the Shutdown of the helper, so it runs first and a
	// failing test does not hang on stops that are still held.
	t.Cleanup(releaseAll)
	var mu sync.Mutex
	var cur, peak int
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		if slices.Contains(c.Args, "up") {
			close(started)
			<-ctx.Done()
			return Output{}, ctx.Err()
		}
		// Hold every stop until released, so that the ones in flight can be
		// counted.
		mu.Lock()
		cur++
		peak = max(peak, cur)
		if cur == 2 {
			once.Do(func() { close(two) })
		}
		mu.Unlock()
		<-release
		mu.Lock()
		cur--
		mu.Unlock()
		return Output{}, nil
	}
	errc := make(chan error, 1)
	go func() { _, err := e.m.Start(context.Background(), "aaa11"); errc <- err }()
	<-started
	done := make(chan struct{})
	go func() { e.m.Shutdown(); close(done) }()
	<-two
	// A third stop would start at once if the limit were not enforced; give
	// it a short quiet period to show itself.
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	inFlight := cur
	mu.Unlock()
	if inFlight != 2 {
		t.Fatalf("stops in flight = %d, want 2", inFlight)
	}
	releaseAll()
	<-done
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v", err)
	}
	if peak != 2 {
		t.Fatalf("peak = %d", peak)
	}
	downs := 0
	for _, c := range e.run.commands() {
		if slices.Contains(c.Args, "down") {
			downs++
		}
	}
	if downs != 4 {
		t.Fatalf("downs = %d", downs)
	}
}

func TestStop_IsNotRefusedByTheCap(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{MaxConcurrent: 1}))
	e.seed("aaa11", "services:\n")
	e.seed("bbb22", "services:\n")
	started := make(chan struct{})
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		if slices.Contains(c.Args, "up") {
			close(started)
			<-ctx.Done()
			return Output{}, ctx.Err()
		}
		return Output{}, nil
	}
	errc := make(chan error, 1)
	go func() { _, err := e.m.Start(context.Background(), "aaa11"); errc <- err }()
	<-started
	if res, err := e.m.Stop(context.Background(), "bbb22"); err != nil || !res.OK {
		t.Fatalf("Stop = %+v, %v", res, err)
	}
	if res, err := e.m.Stop(context.Background(), "aaa11"); err != nil || !res.OK {
		t.Fatalf("Stop of the starting project = %+v, %v", res, err)
	}
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v", err)
	}
}

func TestLogs_CarryNoOutputOrPaths(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	e.run.handle = ok("SECRET-OUTPUT-TEXT")
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Stop(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	logs := e.log.all()
	if !strings.Contains(logs, "cassandra_abc12") || strings.Contains(logs, "SECRET-OUTPUT") || strings.Contains(logs, e.root) {
		t.Fatalf("logs:\n%s", logs)
	}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	ctxT := reflect.TypeOf((*context.Context)(nil)).Elem()
	errT := reflect.TypeOf((*error)(nil)).Elem()
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		got = append(got, m.Name)
		if m.Type.NumIn() < 2 || m.Type.In(1) != ctxT {
			t.Errorf("%s: first argument is not a context", m.Name)
		}
		if m.Type.Out(m.Type.NumOut()-1) != errT {
			t.Errorf("%s: last result is not an error", m.Name)
		}
		for j := 2; j < m.Type.NumIn(); j++ {
			if k := m.Type.In(j).Kind(); k != reflect.String && k != reflect.Bool && k != reflect.Struct {
				t.Errorf("%s: argument %d is a %s", m.Name, j, k)
			}
		}
	}
	sort.Strings(got)
	want := []string{"Cancel", "Check", "Create", "Delete", "IsRunning", "Ports", "Projects", "Start", "Stop"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bound methods = %v, want %v", got, want)
	}
	if _, ok := reflect.TypeOf(Service{}).FieldByName("Manager"); ok {
		t.Fatal("Service must not embed Manager")
	}
}

func TestService_ErrorsAreBareSentinels(t *testing.T) {
	e := newEnv(t)
	s := NewService(e.m)
	ctx := context.Background()
	if _, err := s.Start(ctx, "../x"); err != ErrInvalidRequest {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Start(ctx, "nope1"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Create(ctx, CreateRequest{Nodes: 99}); err != ErrInvalidRequest {
		t.Fatalf("err = %v", err)
	}
	if got := public(fmt.Errorf("wrapped: %w", ErrRunning)); got != ErrRunning {
		t.Fatalf("public(ErrRunning) = %v", got)
	}
	if got := public(errors.New("open /home/testuser/.axonops/data: denied")); got != ErrStorage {
		t.Fatalf("public = %v", got)
	}
	if got := public(context.Canceled); got != context.Canceled {
		t.Fatalf("public(canceled) = %v", got)
	}
	for _, s := range sentinels {
		for _, bad := range []string{"/", "\\", "@", "10."} {
			if strings.Contains(s.Error(), bad) {
				t.Errorf("%v carries %q", s, bad)
			}
		}
	}
}
