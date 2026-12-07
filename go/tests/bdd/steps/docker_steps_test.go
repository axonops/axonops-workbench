//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/docker"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// dockerRunner is the stand-in for the containers tool. It records every
// command and answers as the scenario scripted; it never starts a process.
type dockerRunner struct {
	mu        sync.Mutex
	cmds      []docker.Command
	out       []byte
	exit      int
	block     bool          // wait for the context to end
	fail      error         // the tool cannot be started
	cancelled int           // calls that ended because their context did
	cur       int           // stops in flight
	gate      chan struct{} // when set, every stop waits for it to be closed
	twoStops  chan struct{} // closed when two stops are in flight
	twoOnce   sync.Once
	entered   chan struct{}
}

func newDockerRunner() *dockerRunner {
	return &dockerRunner{entered: make(chan struct{}, 64)}
}

func (r *dockerRunner) Run(ctx context.Context, c docker.Command) (docker.Output, error) {
	r.mu.Lock()
	r.cmds = append(r.cmds, c)
	// Only a start hangs; stopping always ends, as it does in practice.
	out, exit, block, fail := r.out, r.exit, r.block && slices.Contains(c.Args, "up"), r.fail
	down := slices.Contains(c.Args, "down")
	gate := r.gate
	if down {
		r.cur++
		if r.cur == 2 && r.twoStops != nil {
			r.twoOnce.Do(func() { close(r.twoStops) })
		}
	}
	r.mu.Unlock()
	select {
	case r.entered <- struct{}{}:
	default:
	}
	if down {
		defer func() {
			r.mu.Lock()
			r.cur--
			r.mu.Unlock()
		}()
		if gate != nil {
			<-gate
		}
	}
	if fail != nil {
		return docker.Output{}, fail
	}
	if block {
		<-ctx.Done()
		r.mu.Lock()
		r.cancelled++
		r.mu.Unlock()
		return docker.Output{}, ctx.Err()
	}
	return docker.Output{Data: out, ExitCode: exit}, nil
}

func (r *dockerRunner) commands() []docker.Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]docker.Command(nil), r.cmds...)
}

// pendingDockerCall is a call still waiting for the stand-in tool.
type pendingDockerCall struct {
	done chan struct{}
	err  error
}

type dockerState struct {
	ready      bool
	root       string // the localclusters root
	binDir     string
	files      *files.Manager
	runner     *dockerRunner
	cfg        sshConfigMap
	log        *sshLog
	hostEnv    []string
	groupOK    bool
	limits     docker.Limits
	mgr        *docker.Manager
	svc        *docker.Service
	list       []map[string]any // entries the Given steps put in the project list
	pending    *pendingDockerCall
	shutdown   chan struct{} // closed when a shutdown started by a step returns
	release    func()
	created    []docker.Project
	listed     []docker.Project
	result     docker.Result
	running    bool
	ports      docker.Ports
	check      docker.CheckResult
	cancelHit  bool
	damaged    string
	addedDir   string
	oldCompose string
}

const dockerSeedCompose = "services:\n  axon-dash:\n    image: x\n    ports:\n      - '33787:3000'\n  cassandra-0:\n    image: y\n    ports:\n      - '41773:41773'\n"

const dockerOldCompose = "services:\n  axon-dash:\n    image: x\n    command: >\n      /bin/sh -c \"sed -i 's|private_endpoints:.*|private_endpoints: http://axon-server:8080|' /etc/axonops/axon-dash.yml && run\"\n  cassandra-0:\n    image: y\n"

func dockerExe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (w *world) writeDockerExe(dir, name string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, dockerExe(name))
	return p, os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755)
}

func (w *world) theContainersToolDockerIsInstalled() error {
	d := &w.dk
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	d.root = filepath.Join(w.dir, "localclusters")
	if err := os.MkdirAll(d.root, 0o700); err != nil {
		return err
	}
	m, err := files.NewManager([]files.RootSpec{{Name: files.RootLocalClusters, Dir: d.root}})
	if err != nil {
		return err
	}
	d.files = m
	d.runner = newDockerRunner()
	d.cfg = sshConfigMap{}
	d.log = &sshLog{}
	d.groupOK = true
	d.binDir = filepath.Join(w.dir, "bin")
	if _, err := w.writeDockerExe(d.binDir, "docker"); err != nil {
		return err
	}
	d.hostEnv = []string{"PATH=" + d.binDir, "HOME=" + w.dir}
	d.ready = true
	w.onCleanup(func() {
		if d.mgr != nil {
			d.mgr.Shutdown()
		}
		if d.pending != nil {
			<-d.pending.done
		}
	})
	return nil
}

// service builds the manager on first use, so Given steps can still set the
// limits and the environment.
func (w *world) dockerService() (*docker.Service, error) {
	d := &w.dk
	if !d.ready {
		return nil, errors.New("the containers tool must be set up first")
	}
	if d.svc == nil {
		d.mgr = docker.NewManager(d.files,
			docker.WithConfig(d.cfg),
			docker.WithLogger(d.log),
			docker.WithRunner(d.runner),
			docker.WithLimits(d.limits),
			docker.WithEnviron(func() []string { return d.hostEnv }, runtime.GOOS),
			docker.WithGroupCheck(func() bool { return d.groupOK }),
			docker.WithDefaultDirs(func(string, string, func(string) string) []string { return nil }),
			docker.WithClock(func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.Local) }),
		)
		d.svc = docker.NewService(d.mgr)
	}
	return d.svc, nil
}

func (w *world) beforeDockerFirstUse(what string) error {
	if w.dk.svc != nil {
		return fmt.Errorf("%s must be set before the first request", what)
	}
	return nil
}

// ---- set-up ----

func (w *world) theContainersToolIsNotInstalled() error {
	d := &w.dk
	for _, n := range []string{"docker", "podman"} {
		if err := os.Remove(filepath.Join(d.binDir, dockerExe(n))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (w *world) theSelectedContainersToolIsPodman() error {
	d := &w.dk
	if _, err := w.writeDockerExe(d.binDir, "podman"); err != nil {
		return err
	}
	d.cfg["features.containersManagementTool"] = "podman"
	return nil
}

func (w *world) theUserIsNotInTheDockerGroup() error {
	w.dk.groupOK = false
	return nil
}

func (w *world) theToolPrints(out string, status int) error {
	r := w.dk.runner
	r.mu.Lock()
	r.out, r.exit = []byte(out), status
	r.mu.Unlock()
	return nil
}

func (w *world) theToolPrintsColored(tail string, status int) error {
	return w.theToolPrints("\x1b[32mpulling\x1b[0m\r\n\x1b[1;31mfailed\x1b[0m "+tail+"\n", status)
}

func (w *world) theToolAnswersAVersionRequest() error {
	return w.theToolPrints("Docker Compose version v2.20.0", 0)
}

func (w *world) theToolListsContainers(names string) error { return w.theToolPrints(names+"\n", 0) }
func (w *world) theToolListsNoContainers() error           { return w.theToolPrints("", 0) }

func (w *world) theToolCannotBeStarted() error {
	w.dk.runner.mu.Lock()
	w.dk.runner.fail = errors.New("fork/exec " + w.dk.binDir + "/docker: permission denied")
	w.dk.runner.mu.Unlock()
	return nil
}

func (w *world) theToolNeverFinishes() error {
	w.dk.runner.mu.Lock()
	w.dk.runner.block = true
	w.dk.runner.mu.Unlock()
	return nil
}

func (w *world) aStartMayTakeAtMost(ms int) error {
	if err := w.beforeDockerFirstUse("the start limit"); err != nil {
		return err
	}
	w.dk.limits.StartTimeout = time.Duration(ms) * time.Millisecond
	return nil
}

func (w *world) atMostLocalClustersMayBeSaved(n int) error {
	if err := w.beforeDockerFirstUse("the project cap"); err != nil {
		return err
	}
	w.dk.limits.MaxProjects = n
	return nil
}

func (w *world) atMostOperationsMayRun(n int) error {
	if err := w.beforeDockerFirstUse("the operation cap"); err != nil {
		return err
	}
	w.dk.limits.MaxConcurrent = n
	return nil
}

func (w *world) theAppEnvironmentHolds(name, value string) error {
	d := &w.dk
	d.hostEnv = append(d.hostEnv, name+"="+value)
	return nil
}

func (w *world) theSettingsAddFolders(add, relative string) error {
	d := &w.dk
	dir := filepath.Join(w.dir, add)
	if _, err := w.writeDockerExe(dir, "docker"); err != nil {
		return err
	}
	if err := w.theContainersToolIsNotInstalled(); err != nil {
		return err
	}
	d.addedDir = dir
	d.cfg["containersManagementToolsPaths.docker"] = dir + "|" + relative
	return nil
}

func (w *world) writeProjectList() error {
	d := &w.dk
	data, err := json.MarshalIndent(d.list, "", "  ")
	if err != nil {
		return err
	}
	return d.files.WriteFile(context.Background(), files.RootLocalClusters, "localclusters.json", data)
}

func (w *world) seedCluster(folder, compose string) error {
	d := &w.dk
	ctx := context.Background()
	if err := d.files.Mkdir(ctx, files.RootLocalClusters, folder); err != nil {
		return err
	}
	if err := d.files.WriteFile(ctx, files.RootLocalClusters, folder+"/docker-compose.yml", []byte(compose)); err != nil {
		return err
	}
	d.list = append(d.list, map[string]any{
		"folder": folder, "cassandraVersion": "5.0", "nodes": 1, "axonops": true,
		"ports": map[string]int{"axonops": 33787, "cassandra": 41773},
	})
	return w.writeProjectList()
}

func (w *world) aSavedLocalCluster(folder string) error {
	return w.seedCluster(folder, dockerSeedCompose)
}

func (w *world) aSavedLocalClusterWithOldCompose(folder string) error {
	w.dk.oldCompose = dockerOldCompose
	return w.seedCluster(folder, dockerOldCompose)
}

func (w *world) aSavedLocalClusterWithPorts(folder string, axonops, cassandra int) error {
	return w.seedCluster(folder, fmt.Sprintf("services:\n  axon-dash:\n    ports:\n      - '%d:3000'\n  cassandra-0:\n    ports:\n      - '%d:%d'\n", axonops, cassandra, cassandra))
}

func (w *world) aSavedLocalClusterBehindALink(folder string) error {
	d := &w.dk
	outside := filepath.Join(w.dir, "elsewhere")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outside, "docker-compose.yml"), []byte(dockerSeedCompose), 0o600); err != nil {
		return err
	}
	if err := os.Symlink(outside, filepath.Join(d.root, folder)); err != nil {
		return godog.ErrSkip
	}
	d.list = append(d.list, map[string]any{"folder": folder, "cassandraVersion": "5.0", "nodes": 1})
	return w.writeProjectList()
}

func (w *world) aListFromThePreviousVersion(folder string) error {
	d := &w.dk
	raw := `[{"ports":{"axonops":54542,"cassandra":54543},"axonops":true,"folder":"` + folder + `","cassandraVersion":"5.0","nodes":1}]`
	if err := json.Unmarshal([]byte(raw), &d.list); err != nil {
		return err
	}
	return w.writeProjectList()
}

func (w *world) aListWithAHostileEntry(hostile, folder string) error {
	d := &w.dk
	d.list = []map[string]any{{"folder": hostile, "future": "keep"}, {"folder": folder, "cassandraVersion": "5.0", "nodes": 1, "ports": map[string]int{"cassandra": 54543}}}
	return w.writeProjectList()
}

func (w *world) theSavedListIsDamaged() error {
	d := &w.dk
	d.damaged = "{not json"
	return d.files.WriteFile(context.Background(), files.RootLocalClusters, "localclusters.json", []byte(d.damaged))
}

func (w *world) aStartIsInProgress(folder string) error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	d := &w.dk
	p := &pendingDockerCall{done: make(chan struct{})}
	d.pending = p
	go func() {
		defer close(p.done)
		_, p.err = svc.Start(context.Background(), folder)
	}()
	return eventually("the start to reach the containers tool", func() bool { return len(d.runner.entered) > 0 })
}

// ---- actions ----

func (w *world) dockerCall(f func(svc *docker.Service) error) error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	return w.record(f(svc))
}

func (w *world) create(ctx context.Context, req docker.CreateRequest) error {
	return w.dockerCall(func(s *docker.Service) error {
		p, err := s.Create(ctx, req)
		if err == nil {
			w.dk.created = append(w.dk.created, p)
		}
		return err
	})
}

func (w *world) iCreateALocalCluster() error {
	return w.create(context.Background(), docker.CreateRequest{})
}

func (w *world) iCreateAnotherLocalCluster() error { return w.iCreateALocalCluster() }

func (w *world) iCreateWithNodes(n int) error {
	return w.create(context.Background(), docker.CreateRequest{Nodes: n})
}

func (w *world) iCreateWithAllChoices(name, version string, nodes int) error {
	return w.create(context.Background(), docker.CreateRequest{Name: name, CassandraVersion: version, Nodes: nodes})
}

func (w *world) iCreateWithoutAxonOps() error {
	off := false
	return w.create(context.Background(), docker.CreateRequest{InstallAxonOps: &off})
}

func (w *world) iCreateAfterTheRequestWasCancelled() error {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return w.create(ctx, docker.CreateRequest{})
}

var (
	reAskNodes   = regexp.MustCompile(`^(-?\d+) nodes$`)
	reAskVersion = regexp.MustCompile(`^the version "(.*)"$`)
	reAskLong    = regexp.MustCompile(`^a name of (\d+) characters$`)
)

func (w *world) iCreateThatAsksFor(what string) error {
	var req docker.CreateRequest
	switch {
	case reAskNodes.MatchString(what):
		n, _ := strconv.Atoi(reAskNodes.FindStringSubmatch(what)[1])
		req.Nodes = n
	case reAskVersion.MatchString(what):
		req.CassandraVersion = reAskVersion.FindStringSubmatch(what)[1]
	case reAskLong.MatchString(what):
		n, _ := strconv.Atoi(reAskLong.FindStringSubmatch(what)[1])
		req.Name = strings.Repeat("n", n)
	case what == "a name with a line break":
		req.Name = "first\nsecond"
	case what == "a name with a NUL byte":
		req.Name = "first\x00second"
	default:
		return fmt.Errorf("unknown request %q", what)
	}
	return w.create(context.Background(), req)
}

func (w *world) iStart(folder string) error {
	return w.dockerCall(func(s *docker.Service) error {
		r, err := s.Start(context.Background(), folder)
		w.dk.result = r
		return err
	})
}

func (w *world) iStop(folder string) error {
	return w.dockerCall(func(s *docker.Service) error {
		r, err := s.Stop(context.Background(), folder)
		w.dk.result = r
		return err
	})
}

func (w *world) iStartAndCancelTheContext(folder string) error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &w.dk
	done := make(chan error, 1)
	go func() {
		_, err := svc.Start(ctx, folder)
		done <- err
	}()
	if err := eventually("the start to reach the containers tool", func() bool { return len(d.runner.entered) > 0 }); err != nil {
		return err
	}
	cancel()
	select {
	case err := <-done:
		return w.record(err)
	case <-time.After(10 * time.Second):
		return errors.New("the start did not end after its context was cancelled")
	}
}

func (w *world) iCancel(folder string) error {
	return w.dockerCall(func(s *docker.Service) error {
		found, err := s.Cancel(context.Background(), folder)
		w.dk.cancelHit = found
		return err
	})
}

func (w *world) iAskWhetherRunning(folder string) error {
	return w.dockerCall(func(s *docker.Service) error {
		r, err := s.IsRunning(context.Background(), folder)
		w.dk.running = r
		return err
	})
}

func (w *world) iAskForPorts(folder string) error {
	return w.dockerCall(func(s *docker.Service) error {
		r, err := s.Ports(context.Background(), folder)
		w.dk.ports = r
		return err
	})
}

func (w *world) iDelete(folder string) error {
	return w.dockerCall(func(s *docker.Service) error { return s.Delete(context.Background(), folder, false) })
}

func (w *world) iDeleteKeepingFiles(folder string) error {
	return w.dockerCall(func(s *docker.Service) error { return s.Delete(context.Background(), folder, true) })
}

func (w *world) iListLocalClusters() error {
	return w.dockerCall(func(s *docker.Service) error {
		r, err := s.Projects(context.Background())
		w.dk.listed = r
		return err
	})
}

func (w *world) iCheckTheTool() error {
	return w.dockerCall(func(s *docker.Service) error {
		r, err := s.Check(context.Background())
		w.dk.check = r
		return err
	})
}

// aClusterWasStartedInThisRun starts the cluster through the service, as the
// webview would, so the shutdown has something it started to take down.
func (w *world) aClusterWasStartedInThisRun(folder string) error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	_, err = svc.Start(context.Background(), folder)
	return err
}

// aClusterWasSeenRunning asks the service whether the cluster is running while
// the stand-in tool lists a container, then goes back to listing none.
func (w *world) aClusterWasSeenRunning(folder string) error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	if err := w.theToolListsContainers("cassandra_" + folder + "-cassandra-0-1"); err != nil {
		return err
	}
	running, err := svc.IsRunning(context.Background(), folder)
	if err != nil {
		return err
	}
	if !running {
		return errors.New("the cluster was not reported as running")
	}
	return w.theToolListsNoContainers()
}

func (w *world) theToolWasOnlyAskedForContainers() error {
	cmds := w.dk.runner.commands()
	if len(cmds) == 0 {
		return errors.New("the containers tool was never run")
	}
	for _, c := range cmds {
		if len(c.Args) == 0 || c.Args[0] != "ps" {
			return fmt.Errorf("the containers tool was run with %v", c.Args)
		}
	}
	return nil
}

// theSettingsAddAFolderInsideTheFiles puts a containers tool in a folder of
// the localclusters root, which the webview can write to, and makes it the
// only place the tool could come from.
func (w *world) theSettingsAddAFolderInsideTheFiles() error {
	d := &w.dk
	dir := filepath.Join(d.root, "tools")
	if _, err := w.writeDockerExe(dir, "docker"); err != nil {
		return err
	}
	if err := w.theContainersToolIsNotInstalled(); err != nil {
		return err
	}
	d.cfg["containersManagementToolsPaths.docker"] = dir
	d.hostEnv = []string{"PATH=" + dir + string(os.PathListSeparator) + d.binDir, "HOME=" + w.dir}
	return nil
}

func (w *world) everyPublishedPortIsOnLoopback() error {
	text, err := w.newComposeFile()
	if err != nil {
		return err
	}
	published := 0
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if len(t) > 3 && strings.HasPrefix(t, "- '") && t[3] >= '0' && t[3] <= '9' && strings.Contains(t, ":") && !strings.HasPrefix(t, "- '127.0.0.1:") {
			return fmt.Errorf("a published port has no address: %s", t)
		}
		if strings.HasPrefix(t, "- '127.0.0.1:") {
			published++
		}
	}
	if published == 0 {
		return errors.New("no published port was found")
	}
	return nil
}

func (w *world) theToolPathHasNoFilesFolder() error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	for _, p := range envPath(c) {
		if strings.HasPrefix(p, w.dk.root) {
			return fmt.Errorf("PATH holds a folder of the app's files: %q", p)
		}
	}
	return nil
}

func (w *world) theAppShutsDown() error {
	if _, err := w.dockerService(); err != nil {
		return err
	}
	w.dk.mgr.Shutdown()
	return nil
}

var reHostile = regexp.MustCompile(`^(?:"(.*)"|empty|of (\d+) characters|with a NUL byte)$`)

func hostileID(spec string) (string, error) {
	m := reHostile.FindStringSubmatch(spec)
	if m == nil {
		return "", fmt.Errorf("unknown cluster ID description %q", spec)
	}
	switch {
	case spec == "empty":
		return "", nil
	case spec == "with a NUL byte":
		return "abc\x0012", nil
	case m[2] != "":
		n, _ := strconv.Atoi(m[2])
		return strings.Repeat("a", n), nil
	}
	return m[1], nil
}

func (w *world) iUseHostileID(op, spec string) error {
	id, err := hostileID(spec)
	if err != nil {
		return err
	}
	switch op {
	case "start":
		return w.iStart(id)
	case "stop":
		return w.iStop(id)
	case "ask the ports of":
		return w.iAskForPorts(id)
	case "ask if running":
		return w.iAskWhetherRunning(id)
	case "delete":
		return w.iDelete(id)
	case "cancel":
		return w.iCancel(id)
	}
	return fmt.Errorf("unknown operation %q", op)
}

// ---- expectations ----

func (w *world) theNewLocalClusterIsSaved(nodes int, version string) error {
	return w.theNewLocalClusterIsSavedAs("", nodes, version)
}

func (w *world) theNewLocalClusterIsSavedAs(name string, nodes int, version string) error {
	d := &w.dk
	if len(d.created) == 0 {
		return errors.New("no cluster was created")
	}
	p := d.created[len(d.created)-1]
	if p.Name != name || p.Nodes != nodes || p.CassandraVersion != version || p.Folder == "" {
		return fmt.Errorf("created cluster is %+v", p)
	}
	svc, _ := w.dockerService()
	list, err := svc.Projects(context.Background())
	if err != nil {
		return err
	}
	if !slices.Contains(list, p) {
		return fmt.Errorf("the project list %+v does not hold %+v", list, p)
	}
	return nil
}

func (w *world) newComposeFile() (string, error) {
	d := &w.dk
	if len(d.created) == 0 {
		return "", errors.New("no cluster was created")
	}
	b, err := d.files.ReadFile(context.Background(), files.RootLocalClusters, d.created[len(d.created)-1].Folder+"/docker-compose.yml")
	return string(b), err
}

var (
	reNode      = regexp.MustCompile(`(?m)^    hostname: cassandra-\d+$`)
	reNativePrt = regexp.MustCompile(`CASSANDRA_NATIVE_TRANSPORT_PORT=(\d+)`)
)

func (w *world) itsComposeDefinesNodes(n int) error {
	text, err := w.newComposeFile()
	if err != nil {
		return err
	}
	if got := len(reNode.FindAllString(text, -1)); got != n {
		return fmt.Errorf("compose file defines %d Cassandra nodes, want %d", got, n)
	}
	return nil
}

func (w *world) itsComposeDefinesAxonOps() error {
	text, err := w.newComposeFile()
	if err != nil {
		return err
	}
	for _, s := range []string{"\n  axon-dash:\n", "\n  axon-server:\n", "\n  opensearch:\n"} {
		if !strings.Contains(text, s) {
			return fmt.Errorf("compose file lacks %q", strings.TrimSpace(s))
		}
	}
	return nil
}

func (w *world) itsComposeHasNoAxonOps() error {
	text, err := w.newComposeFile()
	if err != nil {
		return err
	}
	for _, s := range []string{"\n  axon-dash:\n", "\n  axon-server:\n"} {
		if strings.Contains(text, s) {
			return fmt.Errorf("compose file still has %q", strings.TrimSpace(s))
		}
	}
	return nil
}

func nativePorts(text string) []string {
	var ports []string
	for _, m := range reNativePrt.FindAllStringSubmatch(text, -1) {
		ports = append(ports, m[1])
	}
	return ports
}

func (w *world) everyNodeHasItsOwnPort() error {
	text, err := w.newComposeFile()
	if err != nil {
		return err
	}
	ports := nativePorts(text)
	if len(ports) == 0 {
		return errors.New("no Cassandra port found")
	}
	seen := map[string]bool{}
	for _, p := range ports {
		if seen[p] {
			return fmt.Errorf("port %s is used twice", p)
		}
		seen[p] = true
		if !strings.Contains(text, "'127.0.0.1:"+p+":"+p+"'") {
			return fmt.Errorf("port %s is not published", p)
		}
	}
	return nil
}

func (w *world) theTwoClustersDiffer() error {
	d := &w.dk
	if len(d.created) < 2 {
		return errors.New("two clusters were not created")
	}
	a, b := d.created[len(d.created)-2], d.created[len(d.created)-1]
	if a.Folder == b.Folder {
		return errors.New("both clusters share a folder")
	}
	read := func(p docker.Project) ([]string, error) {
		bs, err := d.files.ReadFile(context.Background(), files.RootLocalClusters, p.Folder+"/docker-compose.yml")
		return nativePorts(string(bs)), err
	}
	pa, err := read(a)
	if err != nil {
		return err
	}
	pb, err := read(b)
	if err != nil {
		return err
	}
	for _, p := range pa {
		if slices.Contains(pb, p) {
			return fmt.Errorf("both clusters use port %s", p)
		}
	}
	return nil
}

func (w *world) theProjectListHas(n int) error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	list, err := svc.Projects(context.Background())
	if err != nil {
		return err
	}
	if len(list) != n {
		return fmt.Errorf("the project list has %d clusters, want %d", len(list), n)
	}
	return nil
}

func (w *world) noClusterFolderLeftBehind() error {
	entries, err := os.ReadDir(w.dk.root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			return fmt.Errorf("folder %q was left behind", e.Name())
		}
	}
	return nil
}

func (w *world) theListFileStillHoldsTheDamagedText() error {
	b, err := w.dk.files.ReadFile(context.Background(), files.RootLocalClusters, "localclusters.json")
	if err != nil {
		return err
	}
	if string(b) != w.dk.damaged {
		return errors.New("the damaged project list was replaced")
	}
	return nil
}

func (w *world) theListFileStillHoldsTheEntry(folder string) error {
	b, err := w.dk.files.ReadFile(context.Background(), files.RootLocalClusters, "localclusters.json")
	if err != nil {
		return err
	}
	if !strings.Contains(string(b), `"`+folder+`"`) || !strings.Contains(string(b), `"future": "keep"`) {
		return fmt.Errorf("the entry for %q was lost:\n%s", folder, b)
	}
	return nil
}

func folderNames(list []docker.Project) []string {
	var out []string
	for _, p := range list {
		out = append(out, p.Folder)
	}
	return out
}

func (w *world) theListedAre(folders string) error {
	if got := strings.Join(folderNames(w.dk.listed), ", "); got != folders {
		return fmt.Errorf("listed clusters are [%s], want [%s]", got, folders)
	}
	return nil
}

func (w *world) theListedAreNone() error {
	if len(w.dk.listed) != 0 {
		return fmt.Errorf("listed clusters are %v, want none", folderNames(w.dk.listed))
	}
	return nil
}

func (w *world) theListedAfterTheChangeAre(folders string) error {
	if err := w.iListLocalClusters(); err != nil {
		return err
	}
	if folders == "" {
		return w.theListedAreNone()
	}
	return w.theListedAre(folders)
}

func (w *world) theListedAfterTheChangeAreNone() error { return w.theListedAfterTheChangeAre("") }

func (w *world) isListedWith(folder string, port, nodes int) error {
	for _, p := range w.dk.listed {
		if p.Folder == folder {
			if p.Ports.Cassandra != port || p.Nodes != nodes {
				return fmt.Errorf("%+v", p)
			}
			return nil
		}
	}
	return fmt.Errorf("%q is not listed", folder)
}

func (w *world) thePortsAre(axonops, cassandra int) error {
	if p := w.dk.ports; p.AxonOps != axonops || p.Cassandra != cassandra {
		return fmt.Errorf("ports are %+v", p)
	}
	return nil
}

func (w *world) theClusterIsReported(running bool) error {
	if w.dk.running != running {
		return fmt.Errorf("running = %v, want %v", w.dk.running, running)
	}
	return nil
}

func (w *world) theFolderExists(folder string, want bool) error {
	_, err := os.Stat(filepath.Join(w.dk.root, folder))
	if exists := err == nil; exists != want {
		return fmt.Errorf("folder %q exists = %v, want %v", folder, exists, want)
	}
	return nil
}

func (w *world) theResultIsASuccess() error {
	if !w.dk.result.OK {
		return fmt.Errorf("the result is a failure: %q", w.dk.result.Output)
	}
	return nil
}

func (w *world) theResultIsASuccessShowing(text string) error {
	if err := w.theResultIsASuccess(); err != nil {
		return err
	}
	if !strings.Contains(w.dk.result.Output, text) {
		return fmt.Errorf("output %q does not show %q", w.dk.result.Output, text)
	}
	return nil
}

func (w *world) theResultIsAFailureShowing(text string) error {
	if w.dk.result.OK {
		return errors.New("the result is a success")
	}
	if !strings.Contains(w.dk.result.Output, text) {
		return fmt.Errorf("output %q does not show %q", w.dk.result.Output, text)
	}
	return nil
}

func (w *world) theOutputHasNoEscape() error {
	if strings.ContainsAny(w.dk.result.Output, "\x1b\x00\r") {
		return fmt.Errorf("output %q holds control characters", w.dk.result.Output)
	}
	return nil
}

func (w *world) lastCommand() (docker.Command, error) {
	c := w.dk.runner.commands()
	if len(c) == 0 {
		return docker.Command{}, errors.New("the containers tool was never run")
	}
	return c[len(c)-1], nil
}

func (w *world) lastArgs() ([]string, error) {
	c, err := w.lastCommand()
	return c.Args, err
}

func (w *world) theToolWasAskedTo(verb, folder string) error {
	args, err := w.lastArgs()
	if err != nil {
		return err
	}
	var want []string
	switch verb {
	case "bring up":
		want = []string{"compose", "-f", "docker-compose.yml", "-p", "cassandra_" + folder, "up", "-d"}
	case "take down":
		want = []string{"compose", "-f", "docker-compose.yml", "-p", "cassandra_" + folder, "down"}
	case "list the containers of":
		want = []string{"ps", "-a", "--filter", "label=com.docker.compose.project=cassandra_" + folder, "--format", "{{.Names}}"}
	}
	if !slices.Equal(args, want) {
		return fmt.Errorf("the containers tool was run with %v, want %v", args, want)
	}
	return nil
}

func (w *world) theToolWasAskedForItsVersion() error {
	args, err := w.lastArgs()
	if err != nil {
		return err
	}
	if !slices.Equal(args, []string{"compose", "version"}) && !slices.Equal(args, []string{"compose", "--version"}) {
		return fmt.Errorf("the containers tool was run with %v", args)
	}
	return nil
}

func (w *world) theToolRanInTheFolderOf(folder string) error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	if c.Dir != filepath.Join(w.dk.root, folder) {
		return errors.New("the containers tool did not run in the folder of the cluster")
	}
	return nil
}

func (w *world) theToolWasNeverRun() error {
	if n := len(w.dk.runner.commands()); n != 0 {
		return fmt.Errorf("the containers tool was run %d times", n)
	}
	return nil
}

func (w *world) noCommandWentThroughAShell() error {
	for _, c := range w.dk.runner.commands() {
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(c.Path)), ".exe")
		if base != "docker" && base != "podman" {
			return fmt.Errorf("the program run was %q", base)
		}
		if len(c.Args) == 0 || c.Args[0] != "compose" && c.Args[0] != "ps" {
			return fmt.Errorf("unexpected arguments %v", c.Args)
		}
		for _, a := range c.Args {
			if a == "-c" || a == "/c" || a == "sh" || a == "cmd" {
				return fmt.Errorf("arguments look like a shell call: %v", c.Args)
			}
		}
	}
	return nil
}

func (w *world) theToolThatRanWas(name string) error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	if base := strings.TrimSuffix(strings.ToLower(filepath.Base(c.Path)), ".exe"); base != name {
		return fmt.Errorf("the tool that ran was %q", base)
	}
	return nil
}

func (w *world) theErrorNamesNoPath() error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	t := w.err.Error()
	if strings.ContainsAny(t, `/\`) || strings.Contains(t, w.dir) {
		return fmt.Errorf("the error text %q names a path", t)
	}
	return nil
}

func (w *world) theToolProcessWasCancelled() error {
	r := w.dk.runner
	return eventually("the containers tool process to be cancelled", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.cancelled > 0
	})
}

func (w *world) theCancelFound(found bool) error {
	if w.dk.cancelHit != found {
		return fmt.Errorf("cancel found an operation = %v, want %v", w.dk.cancelHit, found)
	}
	return nil
}

func (w *world) thePendingEndsCancelled() error {
	p := w.dk.pending
	if p == nil {
		return errors.New("no start was in progress")
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		return errors.New("the start in progress did not end")
	}
	if !errors.Is(p.err, context.Canceled) {
		return fmt.Errorf("the start ended with %v, want a cancellation", p.err)
	}
	return nil
}

func (w *world) composeOf(folder string) (string, error) {
	b, err := w.dk.files.ReadFile(context.Background(), files.RootLocalClusters, folder+"/docker-compose.yml")
	return string(b), err
}

func (w *world) theComposeSetsEnv(folder string) error {
	t, err := w.composeOf(folder)
	if err != nil {
		return err
	}
	if !strings.Contains(t, "- AXONSERVER_PRIVATE_ENDPOINTS=http://axon-server:8080") {
		return errors.New("the compose file does not set AXONSERVER_PRIVATE_ENDPOINTS")
	}
	return nil
}

func (w *world) theComposeHasNoSed(folder string) error {
	t, err := w.composeOf(folder)
	if err != nil {
		return err
	}
	if strings.Contains(t, "sed -i") {
		return errors.New("the sed command is still there")
	}
	return nil
}

func (w *world) theComposeKeepsTheNextService(folder string) error {
	t, err := w.composeOf(folder)
	if err != nil {
		return err
	}
	if !strings.Contains(t, "\n  cassandra-0:\n    image: y") {
		return fmt.Errorf("the service that followed was lost:\n%s", t)
	}
	return nil
}

func (w *world) aBackupWasKept(folder string) error {
	list, err := w.dk.files.List(context.Background(), files.RootLocalClusters, folder)
	if err != nil {
		return err
	}
	for _, e := range list {
		if strings.HasPrefix(e.Name, "docker-compose.yml.bak.") {
			b, err := w.dk.files.ReadFile(context.Background(), files.RootLocalClusters, folder+"/"+e.Name)
			if err != nil {
				return err
			}
			if string(b) != w.dk.oldCompose {
				return errors.New("the backup differs from the original file")
			}
			return nil
		}
	}
	return errors.New("no backup was kept")
}

func (w *world) theToolIsReported(tool string, installed, allowed bool) error {
	c := w.dk.check
	if c.Tool != tool || c.Installed != installed || c.GroupOK != allowed {
		return fmt.Errorf("check = %+v", c)
	}
	return nil
}

func (w *world) theUserIsRefusedOnlyOnLinux() error {
	c := w.dk.check
	if want := runtime.GOOS != "linux"; c.GroupOK != want {
		return fmt.Errorf("group ok = %v on %s", c.GroupOK, runtime.GOOS)
	}
	return nil
}

func (w *world) theToolDidNotGet(name string) error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	for _, kv := range c.Env {
		if strings.HasPrefix(kv, name+"=") {
			return fmt.Errorf("the variable %s reached the containers tool", name)
		}
	}
	return nil
}

func (w *world) theToolGot(name, value string) error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	if !slices.Contains(c.Env, name+"="+value) {
		return fmt.Errorf("the containers tool did not get %s", name)
	}
	return nil
}

func envPath(c docker.Command) []string {
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			return filepath.SplitList(v)
		}
	}
	return nil
}

func (w *world) theToolGotAPathWithItsFolder() error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	if !slices.Contains(envPath(c), w.dk.binDir) {
		return fmt.Errorf("PATH is %v", envPath(c))
	}
	return nil
}

func (w *world) theToolWasFoundInTheAddedFolder() error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	if filepath.Dir(c.Path) != w.dk.addedDir {
		return errors.New("the containers tool was not taken from the added folder")
	}
	return nil
}

func (w *world) thePathHasNoRelativeFolder() error {
	c, err := w.lastCommand()
	if err != nil {
		return err
	}
	for _, p := range envPath(c) {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("PATH holds the relative folder %q", p)
		}
	}
	return nil
}

func (w *world) theLogNamesTheProject(name string) error {
	if !strings.Contains(strings.Join(w.dk.log.all(), "\n"), name) {
		return fmt.Errorf("the session log does not name %q", name)
	}
	return nil
}

func (w *world) theLogHasNoOutputOrPath() error {
	logs := strings.Join(w.dk.log.all(), "\n")
	if strings.Contains(logs, "hunter2") || strings.Contains(logs, w.dir) {
		return fmt.Errorf("the session log leaks:\n%s", logs)
	}
	return nil
}

func (w *world) theToolTookDown(folders string) error {
	var got []string
	for _, c := range w.dk.runner.commands() {
		if slices.Contains(c.Args, "down") {
			got = append(got, strings.TrimPrefix(c.Args[slices.Index(c.Args, "-p")+1], "cassandra_"))
		}
	}
	slices.Sort(got)
	if g := strings.Join(got, ", "); g != folders {
		return fmt.Errorf("clusters taken down: [%s], want [%s]", g, folders)
	}
	return nil
}

func (w *world) everyStopIsHeld() error {
	r := w.dk.runner
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	r.mu.Lock()
	r.gate = gate
	r.twoStops = make(chan struct{})
	r.mu.Unlock()
	w.dk.release = release
	// Registered now so a scenario that fails early still lets shutdown end.
	w.onCleanup(release)
	return nil
}

func (w *world) theAppStartsShuttingDown() error {
	if _, err := w.dockerService(); err != nil {
		return err
	}
	d := &w.dk
	d.shutdown = make(chan struct{})
	go func() {
		defer close(d.shutdown)
		d.mgr.Shutdown()
	}()
	return nil
}

func (w *world) exactlyTwoAreBeingStopped() error {
	r := w.dk.runner
	select {
	case <-r.twoStops:
	case <-time.After(10 * time.Second):
		return errors.New("two stops never ran at the same time")
	}
	// Quiet period: a third stop would start at once if the limit were not
	// enforced.
	time.Sleep(100 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != 2 {
		return fmt.Errorf("%d clusters are being stopped, want 2", r.cur)
	}
	return nil
}

func (w *world) theHeldStopsAreReleased() error {
	w.dk.release()
	return nil
}

func (w *world) shutdownCompletes() error {
	select {
	case <-w.dk.shutdown:
		return nil
	case <-time.After(10 * time.Second):
		return errors.New("shutdown did not complete")
	}
}

// ---- bound surface ----

func (w *world) theLocalClusterServiceIsCalledOnlyThrough(t *godog.Table) error {
	var want []string
	for _, row := range t.Rows {
		want = append(want, row.Cells[0].Value)
	}
	slices.Sort(want)
	typ := reflect.TypeOf(&docker.Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	return nil
}

func (w *world) everyBoundMethodTakesContextFirstAndErrorLast() error {
	ctxT := reflect.TypeOf((*context.Context)(nil)).Elem()
	errT := reflect.TypeOf((*error)(nil)).Elem()
	typ := reflect.TypeOf(&docker.Service{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		if m.Type.NumIn() < 2 || m.Type.In(1) != ctxT {
			return fmt.Errorf("%s does not take a context first", m.Name)
		}
		if m.Type.Out(m.Type.NumOut()-1) != errT {
			return fmt.Errorf("%s does not return an error last", m.Name)
		}
	}
	return nil
}

func (w *world) theBoundLocalClusterServiceEmbedsNothing() error {
	typ := reflect.TypeOf(docker.Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", typ.Field(i).Type)
		}
	}
	return nil
}

func registerDocker(sc *godog.ScenarioContext, w *world) {
	// set-up
	sc.Step(`^the containers tool docker is installed$`, w.theContainersToolDockerIsInstalled)
	sc.Step(`^the containers tool is not installed$`, w.theContainersToolIsNotInstalled)
	sc.Step(`^the selected containers tool is podman$`, w.theSelectedContainersToolIsPodman)
	sc.Step(`^the user is not in the docker group$`, w.theUserIsNotInTheDockerGroup)
	sc.Step(`^the containers tool prints "([^"]*)" and exits with status (\d+)$`, w.theToolPrints)
	sc.Step(`^the containers tool prints colored output ending with "([^"]*)" and exits with status (\d+)$`, w.theToolPrintsColored)
	sc.Step(`^the containers tool answers a version request$`, w.theToolAnswersAVersionRequest)
	sc.Step(`^the containers tool lists the containers "([^"]*)"$`, w.theToolListsContainers)
	sc.Step(`^the containers tool lists no containers$`, w.theToolListsNoContainers)
	sc.Step(`^the containers tool cannot be started$`, w.theToolCannotBeStarted)
	sc.Step(`^the containers tool never finishes unless it is cancelled$`, w.theToolNeverFinishes)
	sc.Step(`^a start may take at most (\d+) milliseconds$`, w.aStartMayTakeAtMost)
	sc.Step(`^at most (\d+) local clusters? may be saved$`, w.atMostLocalClustersMayBeSaved)
	sc.Step(`^at most (\d+) project operations? may run at once$`, w.atMostOperationsMayRun)
	sc.Step(`^the app environment holds the variable "([^"]*)" with the value "([^"]*)"$`, w.theAppEnvironmentHolds)
	sc.Step(`^the settings add the folder "([^"]*)" for the containers tool and the relative folder "([^"]*)"$`, w.theSettingsAddFolders)
	sc.Step(`^a saved local cluster "([^"]*)"$`, w.aSavedLocalCluster)
	sc.Step(`^a saved local cluster "([^"]*)" with a compose file from an older version$`, w.aSavedLocalClusterWithOldCompose)
	sc.Step(`^a saved local cluster "([^"]*)" whose compose file maps AxonOps to (\d+) and Cassandra to (\d+)$`, w.aSavedLocalClusterWithPorts)
	sc.Step(`^a saved local cluster "([^"]*)" whose folder is a link to somewhere else$`, w.aSavedLocalClusterBehindALink)
	sc.Step(`^a project list written by the previous version holding "([^"]*)"$`, w.aListFromThePreviousVersion)
	sc.Step(`^a project list with an entry whose folder is "([^"]*)" next to the cluster "([^"]*)"$`, w.aListWithAHostileEntry)
	sc.Step(`^the saved project list is damaged$`, w.theSavedListIsDamaged)
	sc.Step(`^a start of local cluster "([^"]*)" is in progress$`, w.aStartIsInProgress)

	// actions
	sc.Step(`^I create a local cluster$`, w.iCreateALocalCluster)
	sc.Step(`^I create another local cluster$`, w.iCreateAnotherLocalCluster)
	sc.Step(`^I create a local cluster with (-?\d+) nodes?$`, w.iCreateWithNodes)
	sc.Step(`^I create another local cluster with (-?\d+) nodes?$`, w.iCreateWithNodes)
	sc.Step(`^I create a local cluster named "([^"]*)" for Cassandra version "([^"]*)" with (\d+) nodes?$`, w.iCreateWithAllChoices)
	sc.Step(`^I create a local cluster without AxonOps$`, w.iCreateWithoutAxonOps)
	sc.Step(`^I create a local cluster after the request was cancelled$`, w.iCreateAfterTheRequestWasCancelled)
	sc.Step(`^I create a local cluster that asks for (.+)$`, w.iCreateThatAsksFor)
	sc.Step(`^I start local cluster "([^"]*)"$`, w.iStart)
	sc.Step(`^I stop local cluster "([^"]*)"$`, w.iStop)
	sc.Step(`^I start local cluster "([^"]*)" and the request is cancelled while it runs$`, w.iStartAndCancelTheContext)
	sc.Step(`^I cancel the operation on local cluster "([^"]*)"$`, w.iCancel)
	sc.Step(`^I ask whether "([^"]*)" is running$`, w.iAskWhetherRunning)
	sc.Step(`^I ask for the ports of "([^"]*)"$`, w.iAskForPorts)
	sc.Step(`^I delete local cluster "([^"]*)"$`, w.iDelete)
	sc.Step(`^I delete local cluster "([^"]*)" keeping its files$`, w.iDeleteKeepingFiles)
	sc.Step(`^I list the local clusters$`, w.iListLocalClusters)
	sc.Step(`^I check the containers tool$`, w.iCheckTheTool)
	sc.Step(`^local cluster "([^"]*)" was started in this run$`, w.aClusterWasStartedInThisRun)
	sc.Step(`^local cluster "([^"]*)" was seen running in this run$`, w.aClusterWasSeenRunning)
	sc.Step(`^the containers tool was only asked to list containers$`, w.theToolWasOnlyAskedForContainers)
	sc.Step(`^the settings add a folder inside the app's files holding a containers tool$`, w.theSettingsAddAFolderInsideTheFiles)
	sc.Step(`^every published port of its compose file is bound to the loopback address$`, w.everyPublishedPortIsOnLoopback)
	sc.Step(`^the PATH of the containers tool holds no folder of the app's files$`, w.theToolPathHasNoFilesFolder)
	sc.Step(`^the containers tool took down no cluster$`, func() error { return w.theToolTookDown("") })
	sc.Step(`^the app shuts down$`, w.theAppShutsDown)
	sc.Step(`^the app shuts down again$`, w.theAppShutsDown)
	sc.Step(`^I (start|stop|ask the ports of|ask if running|delete|cancel) using the cluster ID (.+)$`, w.iUseHostileID)

	// creation
	sc.Step(`^the new local cluster is saved with (\d+) nodes? for Cassandra version "([^"]*)"$`, w.theNewLocalClusterIsSaved)
	sc.Step(`^the new local cluster is saved as "([^"]*)" with (\d+) nodes? for Cassandra version "([^"]*)"$`, w.theNewLocalClusterIsSavedAs)
	sc.Step(`^its compose file (?:still )?defines (\d+) Cassandra nodes?$`, w.itsComposeDefinesNodes)
	sc.Step(`^its compose file defines the AxonOps services$`, w.itsComposeDefinesAxonOps)
	sc.Step(`^its compose file has no AxonOps services$`, w.itsComposeHasNoAxonOps)
	sc.Step(`^every Cassandra node has its own host port$`, w.everyNodeHasItsOwnPort)
	sc.Step(`^the two clusters have different folders and no Cassandra port in common$`, w.theTwoClustersDiffer)
	sc.Step(`^the project list has (\d+) local clusters?$`, w.theProjectListHas)
	sc.Step(`^no cluster folder was left behind$`, w.noClusterFolderLeftBehind)
	sc.Step(`^the project list file still holds the damaged text$`, w.theListFileStillHoldsTheDamagedText)
	sc.Step(`^the project list file still holds the entry whose folder is "([^"]*)"$`, w.theListFileStillHoldsTheEntry)

	// management
	sc.Step(`^the listed local clusters are "([^"]*)"$`, w.theListedAre)
	sc.Step(`^the listed local clusters are none$`, w.theListedAreNone)
	sc.Step(`^the listed local clusters after the change are "([^"]*)"$`, w.theListedAfterTheChangeAre)
	sc.Step(`^the listed local clusters after the change are none$`, w.theListedAfterTheChangeAreNone)
	sc.Step(`^"([^"]*)" is listed with Cassandra port (\d+) and (\d+) nodes?$`, w.isListedWith)
	sc.Step(`^the ports are AxonOps (\d+) and Cassandra (\d+)$`, w.thePortsAre)
	sc.Step(`^the cluster is reported as running$`, func() error { return w.theClusterIsReported(true) })
	sc.Step(`^the cluster is reported as not running$`, func() error { return w.theClusterIsReported(false) })
	sc.Step(`^the folder of "([^"]*)" is gone$`, func(f string) error { return w.theFolderExists(f, false) })
	sc.Step(`^the folder of "([^"]*)" still exists$`, func(f string) error { return w.theFolderExists(f, true) })
	sc.Step(`^the tool is reported as "([^"]*)" and installed and allowed for the user$`, func(t string) error { return w.theToolIsReported(t, true, true) })
	sc.Step(`^the tool is reported as "([^"]*)" and not installed$`, func(t string) error { return w.theToolIsReported(t, false, true) })
	sc.Step(`^the user is refused only on Linux$`, w.theUserIsRefusedOnlyOnLinux)

	// results and process
	sc.Step(`^the result is a success$`, w.theResultIsASuccess)
	sc.Step(`^the result is a success showing "([^"]*)"$`, w.theResultIsASuccessShowing)
	sc.Step(`^the result is a failure showing "([^"]*)"$`, w.theResultIsAFailureShowing)
	sc.Step(`^the output holds no escape sequence$`, w.theOutputHasNoEscape)
	sc.Step(`^the containers tool was asked to (bring up|take down|list the containers of) the project of "([^"]*)"$`, w.theToolWasAskedTo)
	sc.Step(`^the containers tool was asked for its version$`, w.theToolWasAskedForItsVersion)
	sc.Step(`^the containers tool was run in the folder of "([^"]*)"$`, w.theToolRanInTheFolderOf)
	sc.Step(`^the containers tool was never run$`, w.theToolWasNeverRun)
	sc.Step(`^no command line went through a shell$`, w.noCommandWentThroughAShell)
	sc.Step(`^the containers tool that ran was (docker|podman)$`, w.theToolThatRanWas)
	sc.Step(`^the error text names no path$`, w.theErrorNamesNoPath)
	sc.Step(`^the containers tool process was cancelled$`, w.theToolProcessWasCancelled)
	sc.Step(`^the cancel found an operation$`, func() error { return w.theCancelFound(true) })
	sc.Step(`^the cancel found no operation$`, func() error { return w.theCancelFound(false) })
	sc.Step(`^the start that was in progress ends with a cancelled error$`, w.thePendingEndsCancelled)
	sc.Step(`^the compose file of "([^"]*)" sets the AxonOps server through an environment variable$`, w.theComposeSetsEnv)
	sc.Step(`^the compose file of "([^"]*)" no longer has the sed command$`, w.theComposeHasNoSed)
	sc.Step(`^the compose file of "([^"]*)" still defines the service that followed$`, w.theComposeKeepsTheNextService)
	sc.Step(`^a backup of the original compose file of "([^"]*)" was kept$`, w.aBackupWasKept)

	// environment and secrecy
	sc.Step(`^the containers tool did not get the variable "([^"]*)"$`, w.theToolDidNotGet)
	sc.Step(`^the containers tool got the variable "([^"]*)" with the value "([^"]*)"$`, w.theToolGot)
	sc.Step(`^the containers tool got a PATH that holds the folder of the tool$`, w.theToolGotAPathWithItsFolder)
	sc.Step(`^the containers tool was found in the added folder$`, w.theToolWasFoundInTheAddedFolder)
	sc.Step(`^the PATH of the containers tool has no relative folder$`, w.thePathHasNoRelativeFolder)
	sc.Step(`^the session log names the project "([^"]*)"$`, w.theLogNamesTheProject)
	sc.Step(`^the session log holds neither the output of the tool nor a folder path$`, w.theLogHasNoOutputOrPath)

	// shutdown
	sc.Step(`^the containers tool took down the clusters "([^"]*)" once each$`, w.theToolTookDown)
	sc.Step(`^every stop is held until it is released$`, w.everyStopIsHeld)
	sc.Step(`^the app starts shutting down$`, w.theAppStartsShuttingDown)
	sc.Step(`^exactly two clusters are being stopped while the others wait$`, w.exactlyTwoAreBeingStopped)
	sc.Step(`^the held stops are released$`, w.theHeldStopsAreReleased)
	sc.Step(`^shutdown completes$`, w.shutdownCompletes)

	// bound surface
	sc.Step(`^the local cluster service can be called from the web view only through these methods:$`, w.theLocalClusterServiceIsCalledOnlyThrough)
	sc.Step(`^every bound local cluster method takes a context first and returns an error last$`, w.everyBoundMethodTakesContextFirstAndErrorLast)
	sc.Step(`^the bound local cluster service embeds nothing$`, w.theBoundLocalClusterServiceEmbedsNothing)
}
