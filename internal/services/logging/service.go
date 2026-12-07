// Package logging writes the per-session log file the workbench keeps when
// the logging feature is enabled.
//
// There is no level filtering and no rotation: every session gets its own
// file, and the type string (info, error, process, ...) is only a label.
//
// Manager is for Go code (it accepts caller-supplied dates for queue replay
// and exposes the folder). Service is the narrow facade bound to the webview:
// every exported method of a bound service is callable by the renderer.
package logging

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"
)

const (
	// maxPending bounds the pre-Init queue by count; the Electron version was
	// unbounded. maxPendingBytes bounds it by size.
	maxPending      = 10000
	maxPendingBytes = 4 << 20

	// DefaultMaxSessionBytes caps one session file.
	DefaultMaxSessionBytes = 64 << 20

	maxLogBytes  = 8 << 10
	maxTypeBytes = 32

	maxNameAttempts = 1000
)

// Sentinel errors. They carry no paths or log content.
var (
	ErrInvalid = errors.New("logging: invalid input")
	ErrIO      = errors.New("logging: log file unavailable")

	// ErrAlreadyStarted is returned by Service.Init once the renderer has
	// started a session. Go code can still re-Init through Manager.
	ErrAlreadyStarted = fmt.Errorf("%w: session already started", ErrInvalid)
)

var (
	sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	entryTypeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{0,32}$`)
)

// Entry is one log record. Date is never read from JSON: the webview cannot
// back-date entries. A zero Date means "now".
type Entry struct {
	Date time.Time `json:"-"`
	Type string    `json:"type"`
	Log  string    `json:"log"`
}

// InitData identifies a session, like the payload of the `logging:init` event.
type InitData struct {
	ID string `json:"id"`
}

// Info says where the current session is logged. File is empty before Init.
type Info struct {
	Folder string `json:"folder"`
	File   string `json:"file"`
}

// SessionInfo is what the webview learns: the file name only.
type SessionInfo struct {
	File string `json:"file"`
}

// ResolveDir returns the log folder. Packaged builds use the platform log
// directory Electron's app.getPath('logs') returned for "AxonOps Workbench";
// development builds use data/logging in the source tree.
func ResolveDir(goos string, packaged bool, appRoot, homeDir, configDir string) string {
	const app = "AxonOps Workbench"
	if !packaged {
		return filepath.Join(appRoot, "data", "logging")
	}
	if goos == "darwin" {
		return filepath.Join(homeDir, "Library", "Logs", app)
	}
	return filepath.Join(configDir, app, "logs")
}

// Option customises a Manager.
type Option func(*Manager)

// WithLocation sets the zone used for the time-of-day part of timestamps.
func WithLocation(loc *time.Location) Option { return func(m *Manager) { m.loc = loc } }

// WithClock replaces time.Now, for tests.
func WithClock(now func() time.Time) Option { return func(m *Manager) { m.now = now } }

// WithMaxSessionBytes sets the size after which a session file stops growing.
func WithMaxSessionBytes(n int64) Option { return func(m *Manager) { m.maxBytes = n } }

// Manager writes log entries to the current session file. Entries added
// before Init are held and written, with their original dates, by Init. It
// must not be registered as a webview service.
type Manager struct {
	dir      string
	loc      *time.Location
	now      func() time.Time
	eol      string
	maxBytes int64

	mu           sync.Mutex
	file         string
	written      int64
	capped       bool
	pending      []Entry
	pendingBytes int
}

// New returns a Manager logging below dir.
func New(dir string, opts ...Option) *Manager {
	m := &Manager{dir: dir, loc: time.Local, now: time.Now, eol: "\n", maxBytes: DefaultMaxSessionBytes}
	if runtime.GOOS == "windows" {
		m.eol = "\r\n"
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// Init starts a session: it creates the folder (0700) if needed, creates a
// new session file exclusively (0600) and flushes entries queued so far. An
// existing file is never truncated or followed through a symlink; on a name
// collision a numeric suffix is added. Calling Init again starts a new file.
func (m *Manager) Init(ctx context.Context, data InitData) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !sessionIDRe.MatchString(data.ID) {
		return fmt.Errorf("%w: session id", ErrInvalid)
	}
	date := m.now()

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return fmt.Errorf("create log folder: %w", bare(err))
	}
	path, err := m.create(date, data.ID)
	if err != nil {
		return err
	}
	m.file, m.written, m.capped = path, 0, false
	queued := m.pending
	m.pending, m.pendingBytes = nil, 0
	for _, e := range queued {
		if err := m.write(e); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) create(date time.Time, id string) (string, error) {
	for n := 0; n < maxNameAttempts; n++ {
		path := filepath.Join(m.dir, sessionFileName(date, m.loc, id, n))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|noFollow, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create log file: %w", bare(err))
		}
		if err := f.Close(); err != nil {
			return "", fmt.Errorf("create log file: %w", bare(err))
		}
		return path, nil
	}
	return "", fmt.Errorf("create log file: %w", os.ErrExist)
}

// Add records e, or queues it if Init has not run yet. The type must be at
// most 32 bytes of letters, digits, '_' or '-'; control characters in the
// message are escaped and long messages are truncated, so one entry is always
// exactly one line.
func (m *Manager) Add(ctx context.Context, e Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !entryTypeRe.MatchString(e.Type) {
		return fmt.Errorf("%w: entry type", ErrInvalid)
	}
	if e.Date.IsZero() {
		e.Date = m.now()
	}
	e.Log = sanitizeMessage(e.Log)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.file == "" {
		m.pending = append(m.pending, e)
		m.pendingBytes += len(e.Log) + len(e.Type)
		for len(m.pending) > maxPending || m.pendingBytes > maxPendingBytes {
			m.pendingBytes -= len(m.pending[0].Log) + len(m.pending[0].Type)
			m.pending = m.pending[1:]
		}
		return nil
	}
	return m.write(e)
}

// AddLog records a message stamped with the current time.
func (m *Manager) AddLog(ctx context.Context, logType, message string) error {
	return m.Add(ctx, Entry{Type: logType, Log: message})
}

// Info returns the log folder and the current session file name.
func (m *Manager) Info(ctx context.Context) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info := Info{Folder: m.dir}
	if m.file != "" {
		info.File = filepath.Base(m.file)
	}
	return info, nil
}

// write appends one line. The file is reopened each time so a log file that
// was deleted while the app runs is recreated rather than silently lost.
// Once the session reaches its size cap one marker line is written and
// further entries are dropped.
func (m *Manager) write(e Entry) error {
	line := formatLine(e, m.loc, m.eol)
	if m.capped {
		return nil
	}
	if m.written+int64(len(line)) > m.maxBytes {
		m.capped = true
		line = formatLine(Entry{Date: e.Date, Type: "warn", Log: "session log size limit reached; further entries are dropped"}, m.loc, m.eol)
	}
	f, err := os.OpenFile(m.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY|noFollow, 0o600)
	if err != nil {
		return fmt.Errorf("open log file: %w", bare(err))
	}
	n, werr := f.WriteString(line)
	m.written += int64(n)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("write log file: %w", bare(werr))
	}
	return nil
}

// Service is the logging API bound to the webview. It only starts sessions,
// adds entries stamped by the service clock and reports the file name.
//
// Init is one-shot per Service: each session file may grow to the size cap, so
// the renderer must not be able to create them without bound.
type Service struct {
	m *Manager

	mu      sync.Mutex
	started bool
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// public hides paths and OS detail from the renderer.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrInvalid):
		return err
	default:
		return ErrIO
	}
}

// Init starts the session file for data.ID. It succeeds at most once; later
// calls return ErrAlreadyStarted (which matches ErrInvalid) and create nothing.
// A call that fails before a file is created does not use up the one shot.
func (s *Service) Init(ctx context.Context, data InitData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return ErrAlreadyStarted
	}
	before, _ := s.m.Info(ctx)
	err := s.m.Init(ctx, data)
	after, _ := s.m.Info(ctx)
	if err == nil || after.File != before.File {
		s.started = true
	}
	return public(err)
}

// Add records an entry. Any date the caller supplies is ignored.
func (s *Service) Add(ctx context.Context, e Entry) error {
	e.Date = time.Time{}
	return public(s.m.Add(ctx, e))
}

// Info returns the current session file name; it is empty before Init.
func (s *Service) Info(ctx context.Context) (SessionInfo, error) {
	info, err := s.m.Info(ctx)
	return SessionInfo{File: info.File}, public(err)
}
