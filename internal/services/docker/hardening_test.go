package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// rootsFiles reports other root folders than the real ones.
type rootsFiles struct {
	Files
	dirs []string
}

func (r rootsFiles) RootDirs() []string { return r.dirs }

func envPathOf(c Command) []string {
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			return filepath.SplitList(v)
		}
	}
	return nil
}

// plantTool puts a fake docker in a folder inside the localclusters root, as
// the webview could through the files service.
func plantTool(t *testing.T, e *env) string {
	t.Helper()
	dir := filepath.Join(e.root, "tools")
	writeExe(t, dir, "docker")
	return dir
}

func TestTool_FolderInsideFilesRootIsNotSearched(t *testing.T) {
	e := newEnv(t)
	planted := plantTool(t, e)
	e.cfg["containersManagementToolsPaths.docker"] = planted
	e.seed("abc12", "services:\n")
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	c := e.run.last(t)
	if c.Path != filepath.Join(e.bin, exeName("docker")) {
		t.Fatalf("ran %q", c.Path)
	}
	if slices.Contains(envPathOf(c), planted) {
		t.Fatal("PATH holds the planted folder")
	}
}

func TestTool_OnlyInsideFilesRoot_IsNotInstalled(t *testing.T) {
	e := newEnv(t)
	planted := plantTool(t, e)
	if err := os.Remove(filepath.Join(e.bin, exeName("docker"))); err != nil {
		t.Fatal(err)
	}
	e.cfg["containersManagementToolsPaths.docker"] = planted
	e.hostEn = []string{"PATH=" + planted + string(os.PathListSeparator) + e.bin}
	res, err := e.m.Check(context.Background())
	if err != nil || res.Installed {
		t.Fatalf("Check = %+v, %v", res, err)
	}
	if n := len(e.run.commands()); n != 0 {
		t.Fatalf("ran %d commands", n)
	}
	e.seed("abc12", "services:\n")
	if _, err := e.m.Start(context.Background(), "abc12"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Start = %v", err)
	}
}

func TestTool_LinkIntoFilesRootIsNotSearched(t *testing.T) {
	e := newEnv(t)
	planted := plantTool(t, e)
	link := filepath.Join(filepath.Dir(e.bin), "innocent")
	if err := os.Symlink(planted, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := os.Remove(filepath.Join(e.bin, exeName("docker"))); err != nil {
		t.Fatal(err)
	}
	e.cfg["containersManagementToolsPaths.docker"] = link
	if res, err := e.m.Check(context.Background()); err != nil || res.Installed {
		t.Fatalf("Check = %+v, %v", res, err)
	}
	// A file that is a link into the root, in a folder that is outside.
	if err := os.Symlink(filepath.Join(planted, exeName("docker")), filepath.Join(e.bin, exeName("docker"))); err != nil {
		t.Fatal(err)
	}
	if res, err := e.m.Check(context.Background()); err != nil || res.Installed {
		t.Fatalf("Check with a linked file = %+v, %v", res, err)
	}
	if n := len(e.run.commands()); n != 0 {
		t.Fatalf("ran %d commands", n)
	}
}

func TestTool_RootNotCreatedYetStillCounts(t *testing.T) {
	e := newEnv(t)
	later := filepath.Join(filepath.Dir(e.bin), "later-root")
	g := newGuard(runtime.GOOS, []string{later})
	if !g.denies(filepath.Join(later, "sub")) {
		t.Fatal("a folder under a root that is not created yet is allowed")
	}
	if g.denies(e.bin) {
		t.Fatal("a folder outside the root is denied")
	}
}

func TestTool_CaseVariantOfRootIsNotSearched(t *testing.T) {
	for _, tc := range []struct {
		goos string
		deny bool
	}{{"windows", true}, {"darwin", true}, {"linux", false}} {
		t.Run(tc.goos, func(t *testing.T) {
			e := newEnv(t)
			planted := plantTool(t, e)
			upper := strings.ToUpper(e.root)
			if upper == e.root {
				t.Skip("path has no letters to change")
			}
			m := NewManager(rootsFiles{Files: e.files, dirs: []string{upper}},
				WithConfig(e.cfg), WithRunner(e.run),
				WithEnviron(func() []string { return []string{"PATH=" + planted} }, tc.goos))
			ctx := context.Background()
			dirs := m.searchDirs(ctx, "docker")
			if got := slices.Contains(dirs, planted); got == tc.deny {
				t.Fatalf("goos %s: planted folder searched = %v", tc.goos, got)
			}
		})
	}
}

func TestWithin_SeparatorBoundaryAndCase(t *testing.T) {
	sep := string(os.PathSeparator)
	root := sep + "data" + sep + "localclusters"
	cases := []struct {
		goos, p string
		want    bool
	}{
		{"linux", root, true},
		{"linux", root + sep + "x" + sep + "y", true},
		{"linux", root + "-evil", false},
		{"linux", sep + "data", false},
		{"linux", sep + "DATA" + sep + "localclusters", false},
		{"windows", sep + "DATA" + sep + "LocalClusters" + sep + "x", true},
		{"darwin", sep + "Data" + sep + "localclusters", true},
		{"windows", root + "-evil", false},
	}
	for _, c := range cases {
		if got := within(c.goos, root, c.p); got != c.want {
			t.Errorf("within(%s, %q) = %v", c.goos, c.p, got)
		}
	}
	if !within("linux", sep, sep+"anything") {
		t.Error("everything is inside /")
	}
}

func TestInsideRoots(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	other := filepath.Join(base, "other")
	for _, d := range []string{root, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if !InsideRoots(runtime.GOOS, []string{root}, filepath.Join(root)) {
		t.Error("the root itself is allowed")
	}
	if InsideRoots(runtime.GOOS, []string{root}, other) {
		t.Error("an outside folder is denied")
	}
	if InsideRoots(runtime.GOOS, []string{root}, filepath.Join(base, "missing")) {
		t.Error("a missing folder outside the roots is denied")
	}
	if !InsideRoots(runtime.GOOS, []string{root}, filepath.Join(root, "missing", "deeper")) {
		t.Error("a missing folder inside a root is allowed")
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(root, link); err == nil {
		if !InsideRoots(runtime.GOOS, []string{root}, link) {
			t.Error("a link to the root is allowed")
		}
		if !InsideRoots(runtime.GOOS, []string{link}, root) {
			t.Error("the root of a link root is allowed")
		}
	}
}

func TestTool_PathIsSystemPathPlusToolFolder(t *testing.T) {
	e := newEnv(t)
	decoy := filepath.Join(filepath.Dir(e.bin), "decoy")
	if err := os.MkdirAll(decoy, 0o755); err != nil {
		t.Fatal(err)
	}
	planted := plantTool(t, e)
	sys := filepath.Join(filepath.Dir(e.bin), "sys")
	if err := os.MkdirAll(sys, 0o755); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	e.hostEn = []string{"PATH=" + strings.Join([]string{"relative/dir", planted, sys, e.bin, ""}, sep)}
	e.cfg["containersManagementToolsPaths.docker"] = decoy
	e.seed("abc12", "services:\n")
	if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	got := envPathOf(e.run.last(t))
	if want := []string{e.bin, sys}; !slices.Equal(got, want) {
		t.Fatalf("PATH = %v, want %v", got, want)
	}
}

func TestTool_WindowsDefaultsSkipProgramData(t *testing.T) {
	get := func(k string) string {
		return map[string]string{"ProgramData": `C:\ProgramData`, "ProgramFiles": `C:\Program Files`}[k]
	}
	for _, d := range defaultDirs("windows", toolDocker, get) {
		if strings.Contains(d, "ProgramData") {
			t.Fatalf("searches %q", d)
		}
	}
	if d := defaultDirs("windows", toolDocker, get); len(d) == 0 {
		t.Fatal("no Program Files folder")
	}
}

func TestTool_SSHAgentOnlyForSSHEngines(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{{"ssh://user@host", true}, {"unix:///run/docker.sock", false}, {"", false}} {
		e := newEnv(t)
		e.hostEn = append(e.hostEn, "SSH_AUTH_SOCK=/tmp/agent.sock")
		if tc.host != "" {
			e.hostEn = slices.DeleteFunc(e.hostEn, func(s string) bool { return strings.HasPrefix(s, "DOCKER_HOST=") })
			e.hostEn = append(e.hostEn, "DOCKER_HOST="+tc.host)
		}
		e.seed("abc12", "services:\n")
		if _, err := e.m.Start(context.Background(), "abc12"); err != nil {
			t.Fatal(err)
		}
		got := slices.Contains(e.run.last(t).Env, "SSH_AUTH_SOCK=/tmp/agent.sock")
		if got != tc.want {
			t.Errorf("DOCKER_HOST=%q: agent passed = %v", tc.host, got)
		}
	}
}

func TestProbes_RunInTheFolderOfTheTool(t *testing.T) {
	e := newEnv(t)
	if _, err := e.m.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.IsRunning(context.Background(), "abc12"); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.run.commands() {
		if c.Dir != e.bin {
			t.Errorf("%v ran in %q, want %q", c.Args, c.Dir, e.bin)
		}
	}
}

func TestCleanOutput_ControlsBidiAndRootPath(t *testing.T) {
	e := newEnv(t)
	e.seed("abc12", "services:\n")
	dir, _ := e.files.RootDir(rootName)
	e.run.handle = ok("a\u0085b\u009bc\u202ed\u2066e\u200ff end\n" +
		"at " + dir + "/abc12/docker-compose.yml\n" +
		"at " + filepath.ToSlash(dir) + "/x\n")
	res, err := e.m.Start(context.Background(), "abc12")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(res.Output, "\u0085\u009b\u202e\u2066\u200f") || !strings.HasPrefix(res.Output, "abcdef end") {
		t.Fatalf("output = %q", res.Output)
	}
	if strings.Contains(res.Output, dir) || strings.Contains(res.Output, filepath.ToSlash(dir)) || !strings.Contains(res.Output, rootPlaceholder+"/abc12/") {
		t.Fatalf("root path left in %q", res.Output)
	}
}

func TestCleanOutput_RootPathCaseInsensitiveOnWindows(t *testing.T) {
	e := newEnv(t)
	e.m.goos = "windows"
	dir, _ := e.files.RootDir(rootName)
	re := e.m.rootScrubber()
	if re == nil {
		t.Fatal("no scrubber")
	}
	if got := cleanOutput([]byte(strings.ToUpper(dir)+"/x"), re); strings.Contains(strings.ToUpper(got), strings.ToUpper(dir)) {
		t.Fatalf("got %q", got)
	}
}

func TestMigrate_SameIndentListCommand(t *testing.T) {
	text := "services:\n  axon-dash:\n    image: x\n    command:\n    - /bin/sh\n    - -c\n    - \"sed -i 's|private_endpoints:.*|private_endpoints: http://dash.internal:9090|' /etc/axonops/axon-dash.yml && run\"\n    ports:\n      - '1:2'\n  cassandra-0:\n    image: y\n"
	got, changed := migrateCompose(text)
	if !changed {
		t.Fatal("not migrated")
	}
	for _, bad := range []string{"sed", "/bin/sh", "- -c", "&& run"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%q left in:\n%s", bad, got)
		}
	}
	want := "services:\n  axon-dash:\n    image: x\n    ports:\n      - '1:2'\n    environment:\n      - AXONSERVER_PRIVATE_ENDPOINTS=http://dash.internal:9090\n  cassandra-0:\n    image: y\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestMigrate_EnvVarGoesAfterTheLastEnvironmentItem(t *testing.T) {
	sed := "    command: sed -i 's|private_endpoints:.*|private_endpoints: http://dash.internal:9090|' /etc/axonops/axon-dash.yml\n"
	cases := map[string]string{
		"command before environment": "services:\n  axon-dash:\n    image: x\n" + sed +
			"    environment:\n      - A=1\n      - B=2\n    ports:\n      - '1:2'\n  cassandra-0:\n    image: y\n",
		"command after environment": "services:\n  axon-dash:\n    image: x\n    environment:\n      - A=1\n      - B=2\n" + sed +
			"    ports:\n      - '1:2'\n  cassandra-0:\n    image: y\n",
		"ports first": "services:\n  axon-dash:\n    image: x\n    ports:\n      - '1:2'\n    environment:\n      - A=1\n      - B=2\n" + sed +
			"  cassandra-0:\n    image: y\n",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			got, changed := migrateCompose(text)
			if !changed || strings.Contains(got, "sed") {
				t.Fatalf("changed=%v\n%s", changed, got)
			}
			lines := strings.Split(got, "\n")
			i := slices.Index(lines, "      - B=2")
			if i < 0 || lines[i+1] != "      - AXONSERVER_PRIVATE_ENDPOINTS=http://dash.internal:9090" {
				t.Fatalf("variable not after the last item:\n%s", got)
			}
			if strings.Count(got, "AXONSERVER_PRIVATE_ENDPOINTS") != 1 || strings.Count(got, "environment:") != 1 {
				t.Fatalf("duplicated:\n%s", got)
			}
			if !strings.Contains(got, "      - '1:2'\n") || strings.Contains(got, "- '1:2'\n      - AXON") {
				t.Fatalf("ports damaged:\n%s", got)
			}
		})
	}
}

func TestMigrate_MapFormAndInlineEnvironment(t *testing.T) {
	sed := "    command: sed -i 's|private_endpoints:.*|private_endpoints: http://dash.internal:9090|' /etc/axonops/axon-dash.yml\n"
	got, changed := migrateCompose("services:\n  axon-dash:\n    image: x\n    environment:\n      A: \"1\"\n" + sed + "  cassandra-0:\n    image: y\n")
	if !changed || !strings.Contains(got, "      A: \"1\"\n      AXONSERVER_PRIVATE_ENDPOINTS: http://dash.internal:9090\n") {
		t.Fatalf("map form:\n%s", got)
	}
	text := "services:\n  axon-dash:\n    image: x\n    environment: {A: 1}\n" + sed
	if got, changed := migrateCompose(text); changed || got != text {
		t.Fatalf("inline form should be left alone:\n%s", got)
	}
}

func TestMigrate_EndpointIsTheReplacementSide(t *testing.T) {
	text := "services:\n  axon-dash:\n    image: x\n    command: sed -i 's|private_endpoints:.*|private_endpoints: https://dash.example:8443|' /etc/axonops/axon-dash.yml\n"
	got, _ := migrateCompose(text)
	if !strings.Contains(got, "AXONSERVER_PRIVATE_ENDPOINTS=https://dash.example:8443") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestMigrate_OtherServicesMentioningDashAreLeftAlone(t *testing.T) {
	text := "services:\n  axon-server:\n    depends_on:\n      axon-dash:\n        condition: x\n    environment:\n      - Z=1\n  axon-dash:\n    image: x\n    command: sed -i 's|private_endpoints:.*|private_endpoints: http://q:1|' /etc/axonops/axon-dash.yml\n"
	got, changed := migrateCompose(text)
	if !changed || !strings.Contains(got, "      - Z=1\n  axon-dash:") {
		t.Fatalf("got:\n%s", got)
	}
	if strings.Count(got, "AXONSERVER_PRIVATE_ENDPOINTS") != 1 {
		t.Fatalf("got:\n%s", got)
	}
}

func TestCompose_PortsBoundToLoopback(t *testing.T) {
	text := composeYAML(true, "5.0", []int{41000, 41001})
	for _, line := range strings.Split(text, "\n") {
		t2 := strings.TrimSpace(line)
		if strings.HasPrefix(t2, "- '") && len(t2) > 3 && t2[3] >= '0' && t2[3] <= '9' && strings.Contains(t2, ":") && !strings.HasPrefix(t2, "- '127.0.0.1:") {
			t.Errorf("port not on loopback: %s", line)
		}
	}
	if strings.Contains(text, "- '41000:") || strings.Contains(text, "- '33787:") {
		t.Fatal("a published port has no address")
	}
	if p := composePorts([]byte(text)); p.AxonOps != axonopsHostPort || p.Cassandra != 41000 {
		t.Fatalf("ports = %+v", p)
	}
}

func TestStop_WaitsForAStopSlot(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{MaxStops: 1}))
	e.seed("aaa11", "services:\n")
	e.seed("bbb22", "services:\n")
	inFirst := make(chan struct{})
	release := make(chan struct{})
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		if slices.Contains(c.Args, "aaa11") || slices.Contains(c.Args, "cassandra_aaa11") {
			close(inFirst)
			<-release
		}
		return Output{}, nil
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	first := make(chan error, 1)
	go func() { _, err := e.m.Stop(context.Background(), "aaa11"); first <- err }()
	<-inFirst
	second := make(chan error, 1)
	go func() { _, err := e.m.Stop(context.Background(), "bbb22"); second <- err }()
	// The second stop is registered (so it can be cancelled) and waits.
	waitFor(t, func() bool { e.m.mu.Lock(); defer e.m.mu.Unlock(); return e.m.ops["bbb22"] != nil })
	select {
	case err := <-second:
		t.Fatalf("second stop returned while the slot was held: %v", err)
	default:
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatalf("second stop = %v, want it to run once the slot is free", err)
	}
}

func TestStop_QueuedStopEndsWithItsContext_AndCancel(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{MaxStops: 1}))
	for _, f := range []string{"aaa11", "bbb22", "ccc33"} {
		e.seed(f, "services:\n")
	}
	inFirst := make(chan struct{})
	release := make(chan struct{})
	e.run.handle = func(ctx context.Context, c Command) (Output, error) {
		if slices.Contains(c.Args, "cassandra_aaa11") {
			close(inFirst)
			<-release
		}
		return Output{}, nil
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	go func() { _, _ = e.m.Stop(context.Background(), "aaa11") }()
	<-inFirst
	ctx, cancel := context.WithCancel(context.Background())
	byCtx := make(chan error, 1)
	go func() { _, err := e.m.Stop(ctx, "bbb22"); byCtx <- err }()
	byCancel := make(chan error, 1)
	go func() { _, err := e.m.Stop(context.Background(), "ccc33"); byCancel <- err }()
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return e.m.ops["bbb22"] != nil && e.m.ops["ccc33"] != nil
	})
	cancel()
	if err := <-byCtx; !errors.Is(err, context.Canceled) {
		t.Fatalf("stop with a cancelled context = %v", err)
	}
	if ok, err := e.m.Cancel(context.Background(), "ccc33"); err != nil || !ok {
		t.Fatalf("Cancel = %v, %v", ok, err)
	}
	if err := <-byCancel; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled queued stop = %v", err)
	}
	// Both gave their slot-less registration back.
	e.m.mu.Lock()
	left := len(e.m.ops)
	e.m.mu.Unlock()
	if left != 1 {
		t.Fatalf("%d operations registered, want 1", left)
	}
	close(release)
}

func TestStop_NotRefusedWhenAllOperationSlotsAreTaken_StillTakesOver(t *testing.T) {
	e := newEnv(t, WithLimits(Limits{MaxConcurrent: 1, MaxStops: 1}))
	e.seed("aaa11", "services:\n")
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
	if res, err := e.m.Stop(context.Background(), "aaa11"); err != nil || !res.OK {
		t.Fatalf("Stop = %+v, %v", res, err)
	}
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v", err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDelete_RefusedWhileRunning(t *testing.T) {
	e := newEnv(t)
	p, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	e.run.handle = ok("cassandra_" + p.Folder + "-cassandra-0-1\n")
	if err := e.m.Delete(context.Background(), p.Folder, false); !errors.Is(err, ErrRunning) {
		t.Fatalf("Delete = %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.root, p.Folder, composeFile)); err != nil {
		t.Fatalf("compose file lost: %v", err)
	}
	if list, _ := e.m.Projects(context.Background()); len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	if err := NewService(e.m).Delete(context.Background(), p.Folder, false); err != ErrRunning {
		t.Fatalf("Service.Delete = %v", err)
	}
	e.run.handle = ok("")
	if err := e.m.Delete(context.Background(), p.Folder, false); err != nil {
		t.Fatalf("Delete once stopped = %v", err)
	}
}

func TestDelete_ToolMissingOrBroken_Proceeds_TimeoutRefuses(t *testing.T) {
	e := newEnv(t)
	a, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	e.run.handle = func(context.Context, Command) (Output, error) { return Output{}, ErrRun }
	if err := e.m.Delete(context.Background(), a.Folder, false); err != nil {
		t.Fatalf("Delete with a tool that cannot run = %v", err)
	}
	b, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	if err := os.Remove(filepath.Join(e.bin, exeName("docker"))); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Delete(context.Background(), b.Folder, false); err != nil {
		t.Fatalf("Delete without a tool = %v", err)
	}
	c, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	writeExe(t, e.bin, "docker")
	e.run.handle = func(ctx context.Context, _ Command) (Output, error) { <-ctx.Done(); return Output{}, ctx.Err() }
	e.m.limits.ProbeTimeout = 20 * time.Millisecond
	if err := e.m.Delete(context.Background(), c.Folder, false); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Delete with a probe that times out = %v", err)
	}
	if list, _ := e.m.Projects(context.Background()); len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
}

// cancelAfter is a Files that cancels a context once RemoveTree is called, as
// a request cancelled in the middle of a delete.
type cancelAfter struct {
	Files
	cancel context.CancelFunc
	calls  *[]string
}

func (c cancelAfter) RemoveTree(ctx context.Context, root, rel string) error {
	*c.calls = append(*c.calls, "RemoveTree")
	c.cancel()
	return c.Files.RemoveTree(ctx, root, rel)
}

func (c cancelAfter) WriteFile(ctx context.Context, root, rel string, data []byte) error {
	*c.calls = append(*c.calls, "WriteFile")
	return c.Files.WriteFile(ctx, root, rel, data)
}

func TestDelete_CancelledMidwayNeverLeavesAnEntryWithoutItsFile(t *testing.T) {
	e := newEnv(t)
	p, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	ctx, cancel := context.WithCancel(context.Background())
	var calls []string
	m := NewManager(cancelAfter{Files: e.files, cancel: cancel, calls: &calls},
		WithConfig(e.cfg), WithRunner(e.run), WithDefaultDirs(noDefaultDirs),
		WithEnviron(func() []string { return e.hostEn }, runtime.GOOS))
	t.Cleanup(m.Shutdown)
	if err := m.Delete(ctx, p.Folder, false); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	if !slices.Equal(calls, []string{"WriteFile", "RemoveTree"}) {
		t.Fatalf("order = %v: the list is written first, then the folder removed", calls)
	}
	if _, err := os.Stat(filepath.Join(e.root, p.Folder)); !os.IsNotExist(err) {
		t.Fatalf("folder left although it was cancelled during removal: %v", err)
	}
	if list, _ := e.m.Projects(context.Background()); len(list) != 0 {
		t.Fatalf("list = %+v", list)
	}
}

func TestDelete_CancelledBeforeWriting_ChangesNothing(t *testing.T) {
	e := newEnv(t)
	p, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	ctx, cancel := context.WithCancel(context.Background())
	e.run.handle = func(c context.Context, _ Command) (Output, error) {
		cancel()
		<-c.Done()
		return Output{}, c.Err()
	}
	if err := e.m.Delete(ctx, p.Folder, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete = %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.root, p.Folder, composeFile)); err != nil {
		t.Fatalf("compose file gone: %v", err)
	}
	if list, _ := e.m.Projects(context.Background()); len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
}

func TestShutdown_OnlyTouchedProjects(t *testing.T) {
	e := newEnv(t)
	a, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1}) // never touched
	b, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1}) // started
	c, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1}) // seen running
	d, _ := e.m.Create(context.Background(), CreateRequest{Nodes: 1}) // started, then stopped
	if _, err := e.m.Start(context.Background(), b.Folder); err != nil {
		t.Fatal(err)
	}
	e.run.handle = ok("name\n")
	if running, err := e.m.IsRunning(context.Background(), c.Folder); err != nil || !running {
		t.Fatalf("IsRunning = %v, %v", running, err)
	}
	e.run.handle = nil
	if _, err := e.m.Start(context.Background(), d.Folder); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Stop(context.Background(), d.Folder); err != nil {
		t.Fatal(err)
	}
	before := len(e.run.commands())
	e.m.Shutdown()
	var downs []string
	for _, cmd := range e.run.commands()[before:] {
		if slices.Contains(cmd.Args, "down") {
			downs = append(downs, cmd.Args[slices.Index(cmd.Args, "-p")+1])
		}
	}
	slices.Sort(downs)
	want := []string{"cassandra_" + b.Folder, "cassandra_" + c.Folder}
	slices.Sort(want)
	if !slices.Equal(downs, want) {
		t.Fatalf("downs = %v, want %v (never touched %s, stopped %s)", downs, want, a.Folder, d.Folder)
	}
}
