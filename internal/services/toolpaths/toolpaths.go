// Package toolpaths keeps the extra folders a person adds for the containers
// tool (docker or podman) in Settings.
//
// The Electron renderer took the folders as typed text and checked them with
// fs.accessSync. Here a folder is picked in a native dialog, which gives the
// page a grant and no path; this package redeems the grant, checks the folder
// and stores it in the containersManagementToolsPaths section of the config.
// The docker service reads that section when it looks for the tool. The page
// can neither write the section (the config service refuses it) nor name a
// path to this package: it adds with a grant and removes with an ID that this
// package made.
//
// A folder is usable when it is absolute, exists, is a folder, is not inside a
// place the webview can write to (a files root, the folder of the config), and
// holds the tool as an executable regular file. The same check runs when a
// folder is added and when the list is read, so a folder that was fine and
// then went away, or was replaced by a link into a files root, shows up as
// refused. Folders already in the config (typed by an older version) are
// listed the same way and can be removed.
package toolpaths

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// Tools that have a list of folders.
const (
	Docker = "docker"
	Podman = "podman"
)

const (
	section = "containersManagementToolsPaths"

	// MaxFolders is the most folders kept for one tool. The docker service
	// searches at most 16 in all.
	MaxFolders = 16
	maxPathLen = 1024
	maxListLen = 4096
)

// Status says whether a folder can be used. Anything but StatusOK carries a
// reason the page shows.
type Status string

const (
	StatusOK            Status = "ok"
	StatusMissing       Status = "missing"
	StatusNotFolder     Status = "not-folder"
	StatusNotAccessible Status = "not-accessible"
	StatusRelative      Status = "relative"
	StatusProtected     Status = "protected"
	// StatusNoTool: the folder has no executable file for the tool.
	StatusNoTool Status = "no-tool"
	// StatusInvalid: the text cannot be a folder here (control characters, a
	// separator, a quote or a shell character, or too long).
	StatusInvalid Status = "invalid"
	// StatusDuplicate and StatusTooMany only come back from Add.
	StatusDuplicate Status = "duplicate"
	StatusTooMany   Status = "too-many"
)

// Errors. None carries a path or a token.
var (
	// ErrInvalidInput means the tool or the ID is not one this package knows.
	ErrInvalidInput = errors.New("toolpaths: invalid input")
	// ErrGrant means the grant is unknown, used, expired or not a folder's.
	ErrGrant = errors.New("toolpaths: invalid grant")
	// ErrNotFound means no folder has that ID.
	ErrNotFound = errors.New("toolpaths: not found")
	// ErrUnavailable means the config or the grants are missing, or the config
	// could not be read or written.
	ErrUnavailable = errors.New("toolpaths: unavailable")
)

// Config is the config store. config.Store implements it.
type Config interface {
	Get(ctx context.Context, section, key string) (value string, found bool, err error)
	Set(ctx context.Context, section, key, value string) error
}

// Folders redeems a folder grant. files.Manager implements it.
type Folders interface {
	TakeFolder(ctx context.Context, token string) (string, error)
}

// Entry is one folder of a list. ID is made here from the path; the page sends
// it back to remove the folder.
type Entry struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Status Status `json:"status"`
}

// Tool is the list of one tool.
type Tool struct {
	Tool    string  `json:"tool"`
	Folders []Entry `json:"folders"`
}

// AddResult is the answer to Add. Status is StatusOK when the folder was
// stored; otherwise nothing was written and it says why. Tools is the lists
// after the call.
type AddResult struct {
	Status Status `json:"status"`
	Tools  []Tool `json:"tools"`
}

// Option configures a Manager.
type Option func(*Manager)

// WithConfig sets where the lists are kept.
func WithConfig(c Config) Option { return func(m *Manager) { m.cfg = c } }

// WithFolders sets how folder grants are redeemed.
func WithFolders(f Folders) Option { return func(m *Manager) { m.folders = f } }

// WithGuard sets the check that refuses a folder (it gets the folder with
// symlinks resolved): the places the webview can write to.
func WithGuard(refuse func(dir string) bool) Option { return func(m *Manager) { m.refuse = refuse } }

// WithGOOS sets the platform's rules (the .exe suffix and the executable bit).
// It is for tests.
func WithGOOS(goos string) Option { return func(m *Manager) { m.goos = goos } }

// Manager keeps the lists. Its methods are for Go code.
type Manager struct {
	cfg     Config
	folders Folders
	refuse  func(dir string) bool
	goos    string

	// mu makes a change (read, edit, write) one step.
	mu sync.Mutex
}

// NewManager returns a Manager.
func NewManager(opts ...Option) *Manager {
	m := &Manager{goos: runtime.GOOS}
	for _, o := range opts {
		o(m)
	}
	return m
}

func validTool(t string) bool { return t == Docker || t == Podman }

// List returns the folders of both tools with their status.
func (m *Manager) List(ctx context.Context) ([]Tool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked(ctx)
}

func (m *Manager) listLocked(ctx context.Context) ([]Tool, error) {
	out := make([]Tool, 0, 2)
	for _, t := range []string{Docker, Podman} {
		paths, err := m.read(ctx, t)
		if err != nil {
			return nil, err
		}
		tool := Tool{Tool: t, Folders: make([]Entry, 0, len(paths))}
		for _, p := range paths {
			tool.Folders = append(tool.Folders, Entry{ID: idOf(p), Path: p, Status: m.check(t, p)})
		}
		out = append(out, tool)
	}
	return out, nil
}

// Add redeems a folder grant and stores the folder for the tool if it passes
// the check. A folder that does not is reported in the result, not as an
// error, and the grant is used up either way.
func (m *Manager) Add(ctx context.Context, tool, grant string) (AddResult, error) {
	if !validTool(tool) || grant == "" {
		return AddResult{}, ErrInvalidInput
	}
	if m.cfg == nil || m.folders == nil {
		return AddResult{}, ErrUnavailable
	}
	dir, err := m.folders.TakeFolder(ctx, grant)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return AddResult{}, cerr
		}
		return AddResult{}, ErrGrant
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	paths, err := m.read(ctx, tool)
	if err != nil {
		return AddResult{}, err
	}
	status := m.check(tool, dir)
	switch {
	case status != StatusOK:
	case containsPath(m.goos, paths, dir):
		status = StatusDuplicate
	case len(paths) >= MaxFolders:
		status = StatusTooMany
	}
	if status == StatusOK {
		if err := m.write(ctx, tool, append(paths, dir)); err != nil {
			return AddResult{}, err
		}
	}
	tools, err := m.listLocked(ctx)
	if err != nil {
		return AddResult{}, err
	}
	return AddResult{Status: status, Tools: tools}, nil
}

// Remove deletes the folder with the ID (all folders with it, when an old
// config repeats one) from the tool's list and returns the lists. A folder
// that is refused can be removed too.
func (m *Manager) Remove(ctx context.Context, tool, id string) ([]Tool, error) {
	if !validTool(tool) || len(id) != idLen {
		return nil, ErrInvalidInput
	}
	if m.cfg == nil {
		return nil, ErrUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	paths, err := m.read(ctx, tool)
	if err != nil {
		return nil, err
	}
	kept := make([]string, 0, len(paths))
	for _, p := range paths {
		if idOf(p) != id {
			kept = append(kept, p)
		}
	}
	if len(kept) == len(paths) {
		return nil, ErrNotFound
	}
	if err := m.write(ctx, tool, kept); err != nil {
		return nil, err
	}
	return m.listLocked(ctx)
}

// read returns the folders of a tool as stored: the '|'-separated list, with
// empty items dropped.
func (m *Manager) read(ctx context.Context, tool string) ([]string, error) {
	if m.cfg == nil {
		return nil, ErrUnavailable
	}
	v, found, err := m.cfg.Get(ctx, section, tool)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return nil, ErrUnavailable
	}
	if !found {
		return nil, nil
	}
	var out []string
	for _, p := range strings.Split(v, "|") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *Manager) write(ctx context.Context, tool string, paths []string) error {
	v := strings.Join(paths, "|")
	if len(v) > maxListLen {
		return ErrInvalidInput
	}
	if err := m.cfg.Set(ctx, section, tool, v); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return ErrUnavailable
	}
	return nil
}

const idLen = 16

func idOf(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])[:idLen]
}

func containsPath(goos string, paths []string, dir string) bool {
	for _, p := range paths {
		if samePath(goos, p, dir) {
			return true
		}
	}
	return false
}

func samePath(goos, a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if goos == "windows" || goos == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// check says whether dir can be used as a folder to look for the tool in.
// It looks at the file system now.
func (m *Manager) check(tool, dir string) Status {
	if dir == "" || len(dir) > maxPathLen || !utf8.ValidString(dir) ||
		strings.ContainsAny(dir, "|\"'`$") || strings.ContainsFunc(dir, unicode.IsControl) {
		return StatusInvalid
	}
	if !filepath.IsAbs(dir) {
		return StatusRelative
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return statusOf(err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return statusOf(err)
	}
	if !fi.IsDir() {
		return StatusNotFolder
	}
	if m.refuse != nil && (m.refuse(real) || m.refuse(dir)) {
		return StatusProtected
	}
	file := tool
	if m.goos == "windows" {
		file += ".exe"
	}
	bin := filepath.Join(real, file)
	bi, err := os.Stat(bin)
	if err != nil || !bi.Mode().IsRegular() {
		return StatusNoTool
	}
	if m.goos != "windows" && bi.Mode().Perm()&0o111 == 0 {
		return StatusNoTool
	}
	// A tool that is a link into a files root is code the webview could have
	// written.
	if target, err := filepath.EvalSymlinks(bin); err == nil && m.refuse != nil && m.refuse(target) {
		return StatusProtected
	}
	return StatusOK
}

func statusOf(err error) Status {
	if errors.Is(err, syscall.ENOTDIR) {
		return StatusNotFolder
	}
	if errors.Is(err, os.ErrNotExist) {
		return StatusMissing
	}
	return StatusNotAccessible
}
