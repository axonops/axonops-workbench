// Package scripts runs the programs a person approved to run before a saved
// connection connects and after it disconnects.
//
// The Electron app ran each path of the [preconnect] and [postconnect]
// sections of cqlsh.rc through a shell. That file is written by the page, so
// here those paths are not used. A program is picked in an open-file dialog,
// which gives the page a grant and no path; this package redeems the grant,
// checks the file and keeps its path and SHA-256 in a file of the config folder
// that only Go writes. The page names a program with an ID this package made
// and a connection with its workspace and connection IDs.
//
// A connection's programs run only while it is enabled, and enabling needs a
// native confirmation built here, so a page cannot switch it on by itself. A
// new program, a removal or a changed list switches it off. At every run the
// file is checked again (still the one that was approved, a regular
// executable file outside the folders the webview can write to) and is run
// directly with no arguments and no shell, with a minimal environment, a
// time limit and a limit on its output. Nothing a program prints is kept, and
// no error carries a path.
package scripts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Phases.
const (
	Pre  = "pre"
	Post = "post"
)

const (
	// MaxPerPhase is the most programs one connection runs in a phase.
	MaxPerPhase = 8
	// MaxConnections is the most connections that have a record.
	MaxConnections = 512
	// MaxFileBytes is the largest program file; it is read to hash it.
	MaxFileBytes = 1 << 20
	// DefaultTimeout is how long one program may run.
	DefaultTimeout = 60 * time.Second
	// DefaultTotal is how long all the programs of one run may take.
	DefaultTotal = 10 * time.Minute
	// DefaultMaxOutput is the most a program may print, both streams together.
	DefaultMaxOutput = 64 << 10

	storeFile = "connection-scripts.json"
	maxName   = 80
	waitDelay = 2 * time.Second
)

// Status says whether a program can be run now.
type Status string

const (
	StatusOK      Status = "ok"
	StatusMissing Status = "missing"
	StatusChanged Status = "changed"
	StatusRefused Status = "refused"
)

// Errors. None carries a path, an argument or program output.
var (
	// ErrInvalidInput means an ID, a phase or a grant is not well formed.
	ErrInvalidInput = errors.New("scripts: invalid input")
	// ErrGrant means the grant is unknown, used, expired or not a file's.
	ErrGrant = errors.New("scripts: invalid grant")
	// ErrNotFound means no program has that ID.
	ErrNotFound = errors.New("scripts: not found")
	// ErrRefused means the file may not be run: not a regular executable file,
	// too large, a link, or inside a folder the webview can write to.
	ErrRefused = errors.New("scripts: file refused")
	// ErrTooMany means the limit of programs or connections is reached.
	ErrTooMany = errors.New("scripts: too many")
	// ErrUnavailable means the store or the grants are missing, or the store
	// could not be read or written.
	ErrUnavailable = errors.New("scripts: unavailable")
	// ErrDisabled means the connection's programs are not enabled.
	ErrDisabled = errors.New("scripts: not enabled")
	// ErrMissing means an approved file is gone.
	ErrMissing = errors.New("scripts: file missing")
	// ErrChanged means an approved file is not the one that was approved.
	ErrChanged = errors.New("scripts: file changed")
	// ErrStart means the program could not be started.
	ErrStart = errors.New("scripts: could not start")
	// ErrFailed means the program ended with a status other than 0.
	ErrFailed = errors.New("scripts: failed")
	// ErrTimeout means the program ran past its time limit.
	ErrTimeout = errors.New("scripts: timed out")
	// ErrOutputTooLarge means the program printed more than the limit.
	ErrOutputTooLarge = errors.New("scripts: too much output")
	// ErrBusy means the connection's programs are already running.
	ErrBusy = errors.New("scripts: busy")
)

// RunError says which program of a run failed. Err is one of the errors
// above; Status is the exit status for ErrFailed (-1 when it was killed by a
// signal) and 0 otherwise. Its text is that of Err.
type RunError struct {
	Err    error
	Index  int // 1-based
	Count  int
	Status int
}

func (e *RunError) Error() string { return e.Err.Error() }
func (e *RunError) Unwrap() error { return e.Err }

// Files redeems an open-file grant. files.Manager implements it.
type Files interface {
	TakeFile(ctx context.Context, token string) (string, error)
}

// Prompt is what a person is asked before a connection's programs are
// enabled. The text is made here; nothing in it comes from the page.
type Prompt struct {
	Title   string
	Message string
	Allow   string
	Cancel  string
}

// Confirmer asks the person. Anything but a clear yes is a no.
type Confirmer interface {
	Confirm(ctx context.Context, window string, p Prompt) (bool, error)
}

// Logger takes the one line written for each program that ran.
type Logger interface {
	AddLog(ctx context.Context, level, message string) error
}

// Item is a program as the page sees it.
type Item struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status Status `json:"status"`
}

// Config is what the page sees of a connection.
type Config struct {
	Enabled bool   `json:"enabled"`
	Pre     []Item `json:"pre"`
	Post    []Item `json:"post"`
}

// RunResult is the answer to a run that went through.
type RunResult struct {
	Ran int `json:"ran"`
}

// Option configures a Manager.
type Option func(*Manager)

// WithDir sets the folder the store is kept in (the config folder).
func WithDir(dir string) Option { return func(m *Manager) { m.dir = dir } }

// WithFiles sets how grants are redeemed.
func WithFiles(f Files) Option { return func(m *Manager) { m.files = f } }

// WithGuard sets the check that refuses a folder (it gets the folder with
// symlinks resolved): the places the webview can write to.
func WithGuard(refuse func(dir string) bool) Option { return func(m *Manager) { m.refuse = refuse } }

// WithConfirm sets how a person is asked before programs are enabled.
func WithConfirm(c Confirmer) Option { return func(m *Manager) { m.confirm = c } }

// WithLogger sets where the one line per program is written.
func WithLogger(l Logger) Option { return func(m *Manager) { m.log = l } }

// WithLimits sets the time limit of a program, of a whole run and the output
// limit. A value of zero or less keeps the default.
func WithLimits(timeout, total time.Duration, maxOutput int64) Option {
	return func(m *Manager) {
		if timeout > 0 {
			m.timeout = timeout
		}
		if total > 0 {
			m.total = total
		}
		if maxOutput > 0 {
			m.maxOutput = maxOutput
		}
	}
}

// WithGOOS sets the platform's rules. It is for tests.
func WithGOOS(goos string) Option { return func(m *Manager) { m.goos = goos } }

// WithEnviron sets where the environment is read from. It is for tests.
func WithEnviron(f func() []string) Option { return func(m *Manager) { m.environ = f } }

// Manager keeps the programs and runs them. Its methods are for Go code.
type Manager struct {
	dir     string
	files   Files
	refuse  func(dir string) bool
	confirm Confirmer
	log     Logger
	goos    string
	environ func() []string

	timeout   time.Duration
	total     time.Duration
	maxOutput int64

	// mu makes a change (read, edit, write) one step and guards running.
	mu      sync.Mutex
	running map[string]bool
}

// NewManager returns a Manager.
func NewManager(opts ...Option) *Manager {
	m := &Manager{
		goos: runtime.GOOS, environ: os.Environ,
		timeout: DefaultTimeout, total: DefaultTotal, maxOutput: DefaultMaxOutput,
		running: map[string]bool{},
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func keyOf(workspace, connection string) (string, error) {
	if !idRe.MatchString(workspace) || !idRe.MatchString(connection) {
		return "", ErrInvalidInput
	}
	return workspace + "/" + connection, nil
}

func validPhase(p string) bool { return p == Pre || p == Post }

// ---- store ----

type entry struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type connRecord struct {
	Enabled bool    `json:"enabled"`
	Pre     []entry `json:"pre,omitempty"`
	Post    []entry `json:"post,omitempty"`
}

func (r *connRecord) list(phase string) *[]entry {
	if phase == Pre {
		return &r.Pre
	}
	return &r.Post
}

type store struct {
	Version     int                    `json:"version"`
	Connections map[string]*connRecord `json:"connections"`
}

// load reads the store. A missing file is an empty store. The caller holds mu.
func (m *Manager) load() (*store, error) {
	if m.dir == "" {
		return nil, ErrUnavailable
	}
	s := &store{Version: 1, Connections: map[string]*connRecord{}}
	f, err := os.Open(filepath.Join(m.dir, storeFile))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil, ErrUnavailable
	}
	if err := json.Unmarshal(data, s); err != nil || s.Version != 1 {
		return nil, ErrUnavailable
	}
	if s.Connections == nil {
		s.Connections = map[string]*connRecord{}
	}
	return s, nil
}

// save writes the store through a temporary file and a rename, mode 0600.
// The caller holds mu.
func (m *Manager) save(s *store) error {
	data, err := json.Marshal(s)
	if err != nil {
		return ErrUnavailable
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return ErrUnavailable
	}
	tmp, err := os.CreateTemp(m.dir, storeFile+".*.tmp")
	if err != nil {
		return ErrUnavailable
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return ErrUnavailable
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return ErrUnavailable
	}
	if err := tmp.Close(); err != nil {
		return ErrUnavailable
	}
	if err := os.Rename(name, filepath.Join(m.dir, storeFile)); err != nil {
		return ErrUnavailable
	}
	ok = true
	return nil
}

// ---- checks ----

// inspect checks a file as it is now and returns its SHA-256.
func (m *Manager) inspect(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return "", ErrRefused
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrMissing
		}
		return "", ErrRefused
	}
	// A link anywhere on the way would let the target be swapped.
	if real != path {
		return "", ErrRefused
	}
	if m.refuse != nil && m.refuse(filepath.Dir(real)) {
		return "", ErrRefused
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrMissing
		}
		return "", ErrRefused
	}
	if !fi.Mode().IsRegular() || fi.Size() > MaxFileBytes {
		return "", ErrRefused
	}
	if !m.runnable(path, fi.Mode()) {
		return "", ErrRefused
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ErrRefused
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxFileBytes+1))
	if err != nil || n > MaxFileBytes {
		return "", ErrRefused
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// runnable says whether the platform runs the file directly. On Windows only
// programs are: .bat and .cmd files go through cmd.exe, a shell.
func (m *Manager) runnable(path string, mode os.FileMode) bool {
	if m.goos == "windows" {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".exe", ".com":
			return true
		}
		return false
	}
	return mode.Perm()&0o111 != 0
}

func (m *Manager) statusOf(e entry) Status {
	sum, err := m.inspect(e.Path)
	switch {
	case err == nil && sum == e.SHA256:
		return StatusOK
	case err == nil:
		return StatusChanged
	case errors.Is(err, ErrMissing):
		return StatusMissing
	}
	return StatusRefused
}

func (m *Manager) view(r *connRecord) Config {
	c := Config{Pre: []Item{}, Post: []Item{}}
	if r == nil {
		return c
	}
	c.Enabled = r.Enabled
	for _, e := range r.Pre {
		c.Pre = append(c.Pre, Item{ID: e.ID, Name: e.Name, Status: m.statusOf(e)})
	}
	for _, e := range r.Post {
		c.Post = append(c.Post, Item{ID: e.ID, Name: e.Name, Status: m.statusOf(e)})
	}
	return c
}

// ---- operations ----

// List returns the programs of a connection and whether they are enabled.
func (m *Manager) List(ctx context.Context, workspace, connection string) (Config, error) {
	key, err := keyOf(workspace, connection)
	if err != nil {
		return Config{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load()
	if err != nil {
		return Config{}, err
	}
	return m.view(s.Connections[key]), nil
}

// Add redeems an open-file grant and adds the file to a phase of the
// connection, if it passes the checks. The connection is switched off. The
// grant is used up either way.
func (m *Manager) Add(ctx context.Context, workspace, connection, phase, grant string) (Config, error) {
	key, err := keyOf(workspace, connection)
	if err != nil || !validPhase(phase) || grant == "" || len(grant) > 128 {
		return Config{}, ErrInvalidInput
	}
	if m.files == nil || m.dir == "" {
		return Config{}, ErrUnavailable
	}
	path, err := m.files.TakeFile(ctx, grant)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return Config{}, cerr
		}
		return Config{}, ErrGrant
	}
	sum, err := m.inspect(path)
	if err != nil {
		if errors.Is(err, ErrMissing) {
			return Config{}, ErrGrant
		}
		return Config{}, err
	}
	var idb [8]byte
	if _, err := rand.Read(idb[:]); err != nil {
		return Config{}, ErrUnavailable
	}
	e := entry{ID: hex.EncodeToString(idb[:]), Path: path, Name: displayName(filepath.Base(path)), SHA256: sum}

	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load()
	if err != nil {
		return Config{}, err
	}
	r := s.Connections[key]
	if r == nil {
		if len(s.Connections) >= MaxConnections {
			return Config{}, ErrTooMany
		}
		r = &connRecord{}
		s.Connections[key] = r
	}
	list := r.list(phase)
	if len(*list) >= MaxPerPhase {
		return Config{}, ErrTooMany
	}
	*list = append(*list, e)
	r.Enabled = false
	if err := m.save(s); err != nil {
		return Config{}, err
	}
	return m.view(r), nil
}

// Remove deletes a program by the ID List gave. The connection is switched
// off.
func (m *Manager) Remove(ctx context.Context, workspace, connection, phase, id string) (Config, error) {
	key, err := keyOf(workspace, connection)
	if err != nil || !validPhase(phase) || id == "" || len(id) > 64 {
		return Config{}, ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load()
	if err != nil {
		return Config{}, err
	}
	r := s.Connections[key]
	if r == nil {
		return Config{}, ErrNotFound
	}
	list := r.list(phase)
	for i, e := range *list {
		if e.ID != id {
			continue
		}
		*list = append((*list)[:i:i], (*list)[i+1:]...)
		r.Enabled = false
		if len(r.Pre) == 0 && len(r.Post) == 0 {
			delete(s.Connections, key)
			r = nil
		}
		if err := m.save(s); err != nil {
			return Config{}, err
		}
		return m.view(r), nil
	}
	return Config{}, ErrNotFound
}

// SetEnabled switches a connection's programs on or off. Switching on asks the
// person, naming the programs; anything but a yes leaves them off and returns
// the state with no error. The window is the one the call came from.
func (m *Manager) SetEnabled(ctx context.Context, window, workspace, connection string, on bool) (Config, error) {
	key, err := keyOf(workspace, connection)
	if err != nil {
		return Config{}, err
	}
	m.mu.Lock()
	s, err := m.load()
	if err != nil {
		m.mu.Unlock()
		return Config{}, err
	}
	r := s.Connections[key]
	if r == nil || len(r.Pre)+len(r.Post) == 0 {
		m.mu.Unlock()
		return Config{}, ErrNotFound
	}
	if !on {
		r.Enabled = false
		err := m.save(s)
		cfg := m.view(r)
		m.mu.Unlock()
		return cfg, err
	}
	snapshot := *r
	m.mu.Unlock()

	if m.confirm == nil {
		return Config{}, ErrUnavailable
	}
	yes, err := m.confirm.Confirm(ctx, window, promptFor(snapshot))
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return Config{}, cerr
		}
		return Config{}, ErrUnavailable
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	s, err = m.load()
	if err != nil {
		return Config{}, err
	}
	r = s.Connections[key]
	if r == nil {
		return Config{}, ErrNotFound
	}
	// What was shown must be what is enabled: a change meanwhile means no.
	if yes && sameList(snapshot, *r) {
		r.Enabled = true
		if err := m.save(s); err != nil {
			return Config{}, err
		}
	}
	return m.view(r), nil
}

func sameList(a, b connRecord) bool {
	same := func(x, y []entry) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i].ID != y[i].ID || x[i].SHA256 != y[i].SHA256 {
				return false
			}
		}
		return true
	}
	return same(a.Pre, b.Pre) && same(a.Post, b.Post)
}

func promptFor(r connRecord) Prompt {
	names := func(es []entry) string {
		out := make([]string, 0, len(es))
		for _, e := range es {
			out = append(out, e.Name)
		}
		return strings.Join(out, ", ")
	}
	var b strings.Builder
	b.WriteString("This connection will run the programs below with your user rights, without further questions.\n\n")
	if len(r.Pre) > 0 {
		b.WriteString("Before connecting: " + names(r.Pre) + "\n")
	}
	if len(r.Post) > 0 {
		b.WriteString("After disconnecting: " + names(r.Post) + "\n")
	}
	b.WriteString("\nAllow only programs you trust.")
	return Prompt{Title: "Run programs with this connection", Message: b.String(), Allow: "Allow", Cancel: "Cancel"}
}

// displayName makes a file name safe to show: no control or format
// characters, valid text, at most maxName characters.
func displayName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			r = '?'
		}
		if n++; n > maxName {
			b.WriteString("...")
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
