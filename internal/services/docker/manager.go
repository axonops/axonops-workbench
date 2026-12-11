package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/internal/services/files"
)

// Files is the part of the files service the manager uses, always inside the
// localclusters root. *files.Manager implements it.
type Files interface {
	RootDir(name string) (string, bool)
	// RootDirs lists every root folder of the files service, read on each
	// search for the tool (roots can be added later).
	RootDirs() []string
	Stat(ctx context.Context, root, rel string) (files.Info, error)
	ReadFile(ctx context.Context, root, rel string) ([]byte, error)
	WriteFile(ctx context.Context, root, rel string, data []byte) error
	Mkdir(ctx context.Context, root, rel string) error
	RemoveTree(ctx context.Context, root, rel string) error
}

// ConfigSource reads the app config. config.Store implements it.
type ConfigSource interface {
	Get(ctx context.Context, section, key string) (value string, found bool, err error)
}

// Logger receives session log lines. logging.Manager implements it. Lines
// never carry paths, command output or secrets.
type Logger interface {
	AddLog(ctx context.Context, logType, message string) error
}

// Limits bound what the manager can do. Zero fields take the defaults.
type Limits struct {
	// MaxProjects caps saved projects.
	MaxProjects int
	// MaxConcurrent caps project operations (start, delete) running at once,
	// and separately the quick probes (Check, IsRunning).
	MaxConcurrent int
	// MaxStops caps stops running at once. It is separate from
	// MaxConcurrent so that a full set of starts cannot refuse a stop; a
	// stop over the cap waits for a slot (or its context) instead of
	// failing.
	MaxStops int
	// MaxOutput caps the output kept from one command, in bytes.
	MaxOutput int
	// StartTimeout bounds `up`, which may pull images; StopTimeout bounds
	// `down`; ProbeTimeout bounds the quick probes.
	StartTimeout time.Duration
	StopTimeout  time.Duration
	ProbeTimeout time.Duration
	// ShutdownTimeout bounds the whole stop of every project at exit, and
	// ShutdownParallel is how many run at once.
	ShutdownTimeout  time.Duration
	ShutdownParallel int
}

// DefaultLimits are the caps used when a field of Limits is zero.
var DefaultLimits = Limits{
	MaxProjects:      64,
	MaxConcurrent:    4,
	MaxStops:         4,
	MaxOutput:        64 << 10,
	StartTimeout:     30 * time.Minute,
	StopTimeout:      10 * time.Minute,
	ProbeTimeout:     30 * time.Second,
	ShutdownTimeout:  60 * time.Second,
	ShutdownParallel: 2,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxProjects > 0 {
		d.MaxProjects = l.MaxProjects
	}
	if l.MaxConcurrent > 0 {
		d.MaxConcurrent = l.MaxConcurrent
	}
	if l.MaxStops > 0 {
		d.MaxStops = l.MaxStops
	}
	if l.MaxOutput > 0 {
		d.MaxOutput = l.MaxOutput
	}
	if l.StartTimeout > 0 {
		d.StartTimeout = l.StartTimeout
	}
	if l.StopTimeout > 0 {
		d.StopTimeout = l.StopTimeout
	}
	if l.ProbeTimeout > 0 {
		d.ProbeTimeout = l.ProbeTimeout
	}
	if l.ShutdownTimeout > 0 {
		d.ShutdownTimeout = l.ShutdownTimeout
	}
	if l.ShutdownParallel > 0 {
		d.ShutdownParallel = l.ShutdownParallel
	}
	return d
}

// Caps and defaults on request fields.
const (
	rootName = files.RootLocalClusters

	maxNameBytes   = 128
	minNodes       = 1
	maxNodes       = 20
	defaultNodes   = 3
	defaultVersion = "5.0"
	folderIDBytes  = 5

	projectPrefix = "cassandra_"
)

// cassandraVersions are the versions a project can be created with: the
// ones the create dialog offers, each a tag of the AxonOps Cassandra image.
var cassandraVersions = []string{"4.0", "4.1", "5.0"}

var (
	reFolder = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// Option customises a Manager.
type Option func(*Manager)

// WithConfig sets where the selected tool and its extra folders are read.
func WithConfig(c ConfigSource) Option { return func(m *Manager) { m.cfg = c } }

// WithLogger sets the session log.
func WithLogger(l Logger) Option { return func(m *Manager) { m.log = l } }

// WithLimits replaces the default caps.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithRunner replaces the process runner (tests).
func WithRunner(r Runner) Option { return func(m *Manager) { m.run = r } }

// WithClock replaces the clock used for backup names (tests).
func WithClock(now func() time.Time) Option { return func(m *Manager) { m.now = now } }

// WithPortPicker replaces how free host ports are found (tests).
func WithPortPicker(p func() (int, error)) Option { return func(m *Manager) { m.pickPort = p } }

// WithEnviron replaces the process environment the tools' one is built from,
// and the operating system name used for defaults (tests).
func WithEnviron(environ func() []string, goos string) Option {
	return func(m *Manager) {
		m.environ = environ
		if goos != "" {
			m.goos = goos
		}
	}
}

// WithGroupCheck replaces the check that the user is in the docker group
// (tests).
func WithGroupCheck(f func() bool) Option { return func(m *Manager) { m.inDockerGroup = f } }

// WithDefaultDirs replaces the usual install folders searched after the PATH
// (tests: a runner with docker in /usr/bin would otherwise find it).
func WithDefaultDirs(f func(goos, tool string, getenv func(string) string) []string) Option {
	return func(m *Manager) { m.defaultDirs = f }
}

// Manager runs the local-cluster projects: a folder with a compose file,
// started and stopped by the docker or podman CLI. It never uses a shell.
type Manager struct {
	files  Files
	cfg    ConfigSource
	log    Logger
	run    Runner
	limits Limits

	now           func() time.Time
	pickPort      func() (int, error)
	environ       func() []string
	goos          string
	inDockerGroup func() bool
	defaultDirs   func(goos, tool string, getenv func(string) string) []string

	// storeMu serialises read-modify-write of the project list.
	storeMu sync.Mutex

	// mu guards ops, touched and closed. ops holds the operation running on
	// each project; sem, stopSem and probe cap running processes. touched
	// holds the projects this process started or saw with containers: the
	// only ones Shutdown takes down.
	mu      sync.Mutex
	ops     map[string]*op
	touched map[string]struct{}
	closed  bool
	sem     chan struct{}
	stopSem chan struct{}
	probe   chan struct{}

	shutdown sync.Once
}

type op struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// NewManager returns a Manager that keeps projects in the localclusters root
// of files.
func NewManager(files Files, opts ...Option) *Manager {
	m := &Manager{
		files:         files,
		run:           ExecRunner{},
		limits:        DefaultLimits,
		now:           time.Now,
		pickPort:      freePort,
		environ:       os.Environ,
		goos:          runtime.GOOS,
		inDockerGroup: userInDockerGroup,
		defaultDirs:   defaultDirs,
		ops:           map[string]*op{},
		touched:       map[string]struct{}{},
	}
	for _, o := range opts {
		o(m)
	}
	m.sem = make(chan struct{}, m.limits.MaxConcurrent)
	m.stopSem = make(chan struct{}, m.limits.MaxStops)
	m.probe = make(chan struct{}, m.limits.MaxConcurrent)
	return m
}

func (m *Manager) logf(ctx context.Context, msg string) {
	if m.log != nil {
		_ = m.log.AddLog(context.WithoutCancel(ctx), "process", msg)
	}
}

func validFolder(f string) bool { return reFolder.MatchString(f) }

func composeProject(folder string) string { return projectPrefix + folder }

// cleanName reports whether s is a display name that can be stored: valid
// text of bounded size without control characters.
func cleanName(s string) bool {
	if len(s) > maxNameBytes || !utf8.ValidString(s) {
		return false
	}
	return !hasControl(s)
}

func newFolderID() (string, error) {
	b := make([]byte, folderIDBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b)[:folderIDBytes], nil
}

// freePort asks the OS for a free TCP port on the loopback address.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// userInDockerGroup reports whether the process belongs to the docker group,
// as the Electron app asked `groups`. Where there is no such group it is
// false.
func userInDockerGroup() bool {
	return inGroup("docker")
}

// begin registers an operation on folder and returns its context. With
// takeover set (a stop), an operation already running on the folder is
// cancelled and waited for, and the call then waits for a stop slot, until
// ctx or Cancel ends it; otherwise a running operation is ErrBusy and so is a
// full set of operation slots. release must be called once.
func (m *Manager) begin(ctx context.Context, folder string, takeover bool) (context.Context, func(), error) {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, nil, ErrClosed
		}
		cur := m.ops[folder]
		if cur == nil {
			break
		}
		if !takeover {
			m.mu.Unlock()
			return nil, nil, ErrBusy
		}
		cur.cancel()
		done := cur.done
		m.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	// A stop does not take an operation slot: it frees what a start holds,
	// and refusing it after it cancelled that start would leave the
	// containers up. It has slots of its own, below.
	counted := !takeover
	if counted {
		select {
		case m.sem <- struct{}{}:
		default:
			m.mu.Unlock()
			return nil, nil, ErrBusy
		}
	}
	octx, cancel := context.WithCancel(ctx)
	o := &op{cancel: cancel, done: make(chan struct{})}
	m.ops[folder] = o
	m.mu.Unlock()

	stopHeld := false
	release := func() {
		m.mu.Lock()
		delete(m.ops, folder)
		m.mu.Unlock()
		if counted {
			<-m.sem
		}
		if stopHeld {
			<-m.stopSem
		}
		cancel()
		close(o.done)
	}
	if takeover {
		// The operation is registered, so Cancel and Shutdown reach a stop
		// that is waiting here.
		select {
		case m.stopSem <- struct{}{}:
			stopHeld = true
		case <-octx.Done():
			release()
			return nil, nil, octx.Err()
		}
	}
	return octx, release, nil
}

// touch records that the project may have containers started by this
// process, or seen running by it.
func (m *Manager) touch(folder string) {
	m.mu.Lock()
	m.touched[folder] = struct{}{}
	m.mu.Unlock()
}

func (m *Manager) untouch(folder string) {
	m.mu.Lock()
	delete(m.touched, folder)
	m.mu.Unlock()
}

// Cancel aborts the operation running on the project, killing its process
// tree, and reports whether there was one. The operation's own call returns
// context.Canceled.
func (m *Manager) Cancel(ctx context.Context, folder string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !validFolder(folder) {
		return false, ErrInvalidRequest
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.ops[folder]
	if o == nil {
		return false, nil
	}
	o.cancel()
	return true, nil
}

// acquireProbe takes a probe slot or fails with ErrBusy.
func (m *Manager) acquireProbe() (func(), error) {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	select {
	case m.probe <- struct{}{}:
		return func() { <-m.probe }, nil
	default:
		return nil, ErrBusy
	}
}

// exec runs one tool command with a timeout and maps the failure modes: the
// caller's cancellation is returned as it is, our own timeout is ErrTimeout.
func (m *Manager) exec(ctx context.Context, t toolSpec, dir string, timeout time.Duration, args ...string) (Output, error) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := m.run.Run(tctx, Command{Path: t.bin, Args: args, Dir: dir, Env: t.env, MaxOutput: m.limits.MaxOutput})
	if e := ctx.Err(); e != nil {
		return Output{}, e
	}
	if errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return Output{}, ErrTimeout
	}
	if err != nil {
		return Output{}, ErrRun
	}
	return out, nil
}

// composeArgs builds `compose -f <file> -p <project> <verb...>`.
func composeArgs(folder string, verb ...string) []string {
	return append([]string{"compose", "-f", composeFile, "-p", composeProject(folder)}, verb...)
}

// Result is the outcome of a command that ran.
type Result struct {
	// OK is true when the command succeeded.
	OK bool `json:"ok"`
	// Output is what the command printed (stdout and stderr), cleaned of
	// escape sequences and capped; the last part when it was longer.
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}

var reANSI = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// cleanOutput makes tool output safe to show: invalid UTF-8, escape
// sequences, C0 and C1 control characters and bidirectional overrides are
// removed, and every spelling in scrub (the project root) is replaced by a
// placeholder.
func cleanOutput(b []byte, scrub *regexp.Regexp) string {
	s := strings.ToValidUTF8(string(b), "\uFFFD")
	s = reANSI.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return '\n'
		case r < 0x20 || r == 0x7f, r >= 0x80 && r <= 0x9f:
			return -1
		case r == 0x061c, r == 0x200e, r == 0x200f,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
	if scrub != nil {
		s = scrub.ReplaceAllString(s, rootPlaceholder)
	}
	return s
}

const rootPlaceholder = "<localclusters>"

// rootScrubber matches the localclusters folder as the tool may print it:
// as given, with links resolved, and with forward slashes, ignoring case
// where the file system does.
func (m *Manager) rootScrubber() *regexp.Regexp {
	dir, ok := m.files.RootDir(rootName)
	if !ok || dir == "" {
		return nil
	}
	var forms []string
	add := func(p string) {
		for _, f := range []string{p, filepath.ToSlash(p)} {
			if f != "" && !slices.Contains(forms, f) {
				forms = append(forms, f)
			}
		}
	}
	add(filepath.Clean(dir))
	if real, ok := realPath(dir); ok {
		add(real)
	}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	quoted := make([]string, len(forms))
	for i, f := range forms {
		quoted[i] = regexp.QuoteMeta(f)
	}
	pat := strings.Join(quoted, "|")
	if m.goos == "windows" || m.goos == "darwin" {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil
	}
	return re
}

func (m *Manager) resultOf(out Output, ok bool) Result {
	return Result{OK: ok, Output: cleanOutput(out.Data, m.rootScrubber()), Truncated: out.Truncated}
}

// Shutdown cancels every running operation and then stops the saved projects
// this process started or saw with containers, with bounded parallelism and
// time. (The Electron app stopped every saved project.) It is safe to call more than once; later operations fail with
// ErrClosed.
func (m *Manager) Shutdown() {
	m.shutdown.Do(func() {
		m.mu.Lock()
		m.closed = true
		var waits []chan struct{}
		for _, o := range m.ops {
			o.cancel()
			waits = append(waits, o.done)
		}
		m.mu.Unlock()
		for _, d := range waits {
			<-d
		}

		ctx, cancel := context.WithTimeout(context.Background(), m.limits.ShutdownTimeout)
		defer cancel()
		saved, err := m.loadProjects(ctx)
		if err != nil {
			return
		}
		// Only projects this process started or saw with containers are
		// taken down, so a second run of the app (or an early exit) does
		// not stop clusters it never touched.
		m.mu.Lock()
		var projects []Project
		for _, p := range saved {
			if _, ok := m.touched[p.Folder]; ok {
				projects = append(projects, p)
			}
		}
		m.mu.Unlock()
		if len(projects) == 0 {
			return
		}
		t, err := m.resolve(ctx)
		if err != nil {
			return
		}
		var wg sync.WaitGroup
		slots := make(chan struct{}, m.limits.ShutdownParallel)
		for _, p := range projects {
			if ctx.Err() != nil {
				break
			}
			slots <- struct{}{}
			wg.Add(1)
			go func(folder string) {
				defer wg.Done()
				defer func() { <-slots }()
				dir, err := m.projectDir(ctx, folder)
				if err != nil {
					return
				}
				_, _ = m.exec(ctx, t, dir, m.limits.StopTimeout, composeArgs(folder, "down")...)
			}(p.Folder)
		}
		wg.Wait()
	})
}
