package credits

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// driverName is what modernc.org/sqlite registers.
const driverName = "sqlite"

// The only statements this package runs. They have no parameters; the column
// lists and order are what the About dialog used.
const (
	creditsQuery  = "SELECT name, license, repository, content FROM credits ORDER BY license ASC, name ASC"
	licensesQuery = "SELECT code, name, content FROM licenses"
)

// Limits bound what one call can do. Zero fields take the defaults. The
// shipped database holds about 20 credits and one license, 60 KB in all.
type Limits struct {
	// MaxRows caps the rows of one result.
	MaxRows int
	// MaxBytes caps the text bytes of one result.
	MaxBytes int
	// Timeout bounds one call, opening the database included.
	Timeout time.Duration
	// BusyTimeout is how long SQLite waits on a lock before ErrBusy.
	BusyTimeout time.Duration
}

// DefaultLimits are the caps used when a field of Limits is zero.
var DefaultLimits = Limits{
	MaxRows:     2000,
	MaxBytes:    8 << 20,
	Timeout:     10 * time.Second,
	BusyTimeout: 5 * time.Second,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxRows > 0 {
		d.MaxRows = l.MaxRows
	}
	if l.MaxBytes > 0 {
		d.MaxBytes = l.MaxBytes
	}
	if l.Timeout > 0 {
		d.Timeout = l.Timeout
	}
	if l.BusyTimeout > 0 {
		d.BusyTimeout = l.BusyTimeout
	}
	return d
}

// Credit is one third-party package notice.
type Credit struct {
	Name       string `json:"name"`
	License    string `json:"license"`
	Repository string `json:"repository"`
	Content    string `json:"content"`
}

// License is a general license text, such as Apache 2.0.
type License struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

// Option customises a Manager.
type Option func(*Manager)

// WithLimits replaces the default caps.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithOpener replaces how the *sql.DB is made from a DSN, for tests.
func WithOpener(f func(dsn string) (*sql.DB, error)) Option { return func(m *Manager) { m.open = f } }

// Manager reads the credits database. It must not be registered as a webview
// service; use Service.
type Manager struct {
	path   string
	limits Limits
	open   func(dsn string) (*sql.DB, error)

	mu     sync.Mutex
	db     *sql.DB
	closed bool
}

// New returns a Manager for the database file at path, an absolute path the
// shell chose. Nothing is opened until the first call.
func New(path string, opts ...Option) *Manager {
	m := &Manager{
		path:   path,
		limits: DefaultLimits,
		open:   func(dsn string) (*sql.DB, error) { return sql.Open(driverName, dsn) },
	}
	for _, o := range opts {
		o(m)
	}
	return m
}

// dsn builds a read-only file URI with the pragmas applied to every
// connection. modernc.org/sqlite reads "_pragma" parameters.
func (m *Manager) dsn() string {
	p := filepath.ToSlash(m.path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout("+strconv.Itoa(int(m.limits.BusyTimeout/time.Millisecond))+")")
	q.Add("_pragma", "query_only(1)")
	u.RawQuery = q.Encode()
	return u.String()
}

// handle returns the open database, opening it on first use. A missing file
// is not remembered, so installing it later works.
func (m *Manager) handle() (*sql.DB, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	if m.db != nil {
		return m.db, nil
	}
	st, err := os.Lstat(m.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, ErrNotFound
	case err != nil:
		return nil, ErrUnavailable
	case !st.Mode().IsRegular():
		return nil, ErrUnavailable
	}
	db, err := m.open(m.dsn())
	if err != nil {
		return nil, ErrUnavailable
	}
	db.SetMaxOpenConns(2)
	db.SetConnMaxIdleTime(time.Minute)
	m.db = db
	return db, nil
}

// reset drops the handle after a failure that may come from the file having
// been replaced, so the next call reopens it.
func (m *Manager) reset(db *sql.DB) {
	m.mu.Lock()
	if m.db == db {
		m.db = nil
	}
	m.mu.Unlock()
	_ = db.Close()
}

// query runs one of the fixed statements and passes each row to scan, which
// reports how many text bytes the row holds.
func (m *Manager) query(ctx context.Context, q string, cols int, add func(v []sql.NullString) int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, m.limits.Timeout)
	defer cancel()
	db, err := m.handle()
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return m.fail(db, err)
	}
	defer rows.Close()
	n, size := 0, 0
	vals := make([]sql.NullString, cols)
	dest := make([]any, cols)
	for i := range vals {
		dest[i] = &vals[i]
	}
	for rows.Next() {
		if n++; n > m.limits.MaxRows {
			return ErrTooLarge
		}
		if err := rows.Scan(dest...); err != nil {
			return m.fail(db, err)
		}
		if size += add(vals); size > m.limits.MaxBytes {
			return ErrTooLarge
		}
	}
	if err := rows.Err(); err != nil {
		return m.fail(db, err)
	}
	return nil
}

func (m *Manager) fail(db *sql.DB, err error) error {
	e := classify(err)
	if e == ErrUnavailable {
		m.reset(db)
	}
	return e
}

// Credits returns every credit, ordered by license then name.
func (m *Manager) Credits(ctx context.Context) ([]Credit, error) {
	out := []Credit{}
	err := m.query(ctx, creditsQuery, 4, func(v []sql.NullString) int {
		c := Credit{Name: v[0].String, License: v[1].String, Repository: v[2].String, Content: v[3].String}
		out = append(out, c)
		return len(c.Name) + len(c.License) + len(c.Repository) + len(c.Content)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Licenses returns the general license texts.
func (m *Manager) Licenses(ctx context.Context) ([]License, error) {
	out := []License{}
	err := m.query(ctx, licensesQuery, 3, func(v []sql.NullString) int {
		l := License{Code: v[0].String, Name: v[1].String, Content: v[2].String}
		out = append(out, l)
		return len(l.Code) + len(l.Name) + len(l.Content)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Close closes the database. Later calls fail with ErrClosed.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	db := m.db
	m.db = nil
	m.mu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}
