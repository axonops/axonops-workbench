package credits

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fake is an in-memory database/sql driver: it answers the two fixed
// statements and rejects any other text, which pins what Manager may run.
type fake struct {
	credits  [][]driver.Value
	licenses [][]driver.Value
	err      error
	delay    time.Duration
	opens    atomic.Int32
	queries  atomic.Int32
	seen     chan string
}

type sqliteErr struct{ code int }

func (e sqliteErr) Error() string { return "database is locked (5) at /private/path/credits.db" }
func (e sqliteErr) Code() int     { return e.code }

func (f *fake) Connect(context.Context) (driver.Conn, error) {
	f.opens.Add(1)
	return &fakeConn{f}, nil
}
func (f *fake) Driver() driver.Driver { return nil }

type fakeConn struct{ f *fake }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("prepare not used") }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("no tx") }

func (c *fakeConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.f.queries.Add(1)
	if len(args) != 0 {
		return nil, errors.New("unexpected args")
	}
	if c.f.seen != nil {
		c.f.seen <- q
	}
	if c.f.delay > 0 {
		select {
		case <-time.After(c.f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.f.err != nil {
		return nil, c.f.err
	}
	switch q {
	case creditsQuery:
		return &fakeRows{cols: []string{"name", "license", "repository", "content"}, data: c.f.credits}, nil
	case licensesQuery:
		return &fakeRows{cols: []string{"code", "name", "content"}, data: c.f.licenses}, nil
	}
	return nil, errors.New("unexpected statement")
}

type fakeRows struct {
	cols []string
	data [][]driver.Value
	i    int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dst []driver.Value) error {
	if r.i >= len(r.data) {
		return io.EOF
	}
	copy(dst, r.data[r.i])
	r.i++
	return nil
}

func newTest(t *testing.T, f *fake, l Limits) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credits.db")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(path, WithLimits(l), WithOpener(func(string) (*sql.DB, error) { return sql.OpenDB(f), nil }))
	t.Cleanup(func() { m.Close() })
	return m, path
}

func TestCredits_ReturnsRowsWithTextAndBlobContent(t *testing.T) {
	f := &fake{credits: [][]driver.Value{
		{"a", "MIT", "https://example.org/a", "text"},
		{"b", "Apache-2.0", nil, []byte("blob text")}, // content is a BLOB column
	}}
	m, _ := newTest(t, f, Limits{})
	got, err := m.Credits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Credit{
		{"a", "MIT", "https://example.org/a", "text"},
		{"b", "Apache-2.0", "", "blob text"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestLicenses_EmptyIsEmptySliceNotNil(t *testing.T) {
	m, _ := newTest(t, &fake{}, Limits{})
	got, err := m.Licenses(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %#v, %v", got, err)
	}
}

func TestStatements_AreTheFixedOnes(t *testing.T) {
	f := &fake{seen: make(chan string, 4)}
	m, _ := newTest(t, f, Limits{})
	if _, err := m.Credits(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Licenses(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a, b := <-f.seen, <-f.seen; a != creditsQuery || b != licensesQuery {
		t.Fatalf("ran %q and %q", a, b)
	}
	for _, q := range []string{creditsQuery, licensesQuery} {
		if strings.ContainsAny(q, "?:@$;") {
			t.Fatalf("statement has parameters or several statements: %s", q)
		}
	}
}

func TestOpen_MissingDatabase(t *testing.T) {
	m := New(filepath.Join(t.TempDir(), "nope.db"), WithOpener(func(string) (*sql.DB, error) {
		t.Fatal("opener called for a missing file")
		return nil, nil
	}))
	if _, err := m.Credits(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpen_MissingFileAppearingLaterIsPickedUp(t *testing.T) {
	f := &fake{}
	path := filepath.Join(t.TempDir(), "credits.db")
	m := New(path, WithOpener(func(string) (*sql.DB, error) { return sql.OpenDB(f), nil }))
	defer m.Close()
	if _, err := m.Licenses(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Licenses(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOpen_RefusesDirectoryAndSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.db")
	_ = os.WriteFile(target, []byte("x"), 0o600)
	link := filepath.Join(dir, "link.db")
	haveLink := os.Symlink(target, link) == nil
	paths := []string{dir}
	if haveLink {
		paths = append(paths, link)
	}
	for _, p := range paths {
		m := New(p, WithOpener(func(string) (*sql.DB, error) { t.Fatal("opened"); return nil, nil }))
		if _, err := m.Credits(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: err = %v", p, err)
		}
	}
}

func TestDSN_IsReadOnlyWithBusyTimeout(t *testing.T) {
	m := New("/opt/app/data/credits db#1.db", WithLimits(Limits{BusyTimeout: 1500 * time.Millisecond}))
	d := m.dsn()
	for _, want := range []string{"file:", "mode=ro", "busy_timeout%281500%29", "query_only%281%29", "credits%20db%231.db"} {
		if !strings.Contains(d, want) {
			t.Fatalf("dsn %q lacks %q", d, want)
		}
	}
	if strings.Contains(d, "journal_mode") {
		t.Fatal("a read-only asset must not switch journal mode")
	}
}

func TestQuery_RowCap(t *testing.T) {
	f := &fake{}
	for i := 0; i < 11; i++ {
		f.credits = append(f.credits, []driver.Value{"n", "l", "r", "c"})
	}
	m, _ := newTest(t, f, Limits{MaxRows: 10})
	if _, err := m.Credits(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	f.credits = f.credits[:10]
	if got, err := m.Credits(context.Background()); err != nil || len(got) != 10 {
		t.Fatalf("at the cap: %d, %v", len(got), err)
	}
}

func TestQuery_ByteCap(t *testing.T) {
	f := &fake{licenses: [][]driver.Value{{"c", "n", strings.Repeat("x", 100)}}}
	m, _ := newTest(t, f, Limits{MaxBytes: 50})
	if got, err := m.Licenses(context.Background()); !errors.Is(err, ErrTooLarge) || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestQuery_Timeout(t *testing.T) {
	m, _ := newTest(t, &fake{delay: 5 * time.Second}, Limits{Timeout: 100 * time.Millisecond})
	start := time.Now()
	_, err := m.Credits(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("did not stop at the timeout")
	}
}

func TestQuery_CallerCancel(t *testing.T) {
	m, _ := newTest(t, &fake{}, Limits{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Credits(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestQuery_LockedDatabaseIsBusy(t *testing.T) {
	for _, code := range []int{5, 6, 5 | 1<<8} { // BUSY, LOCKED, BUSY_RECOVERY
		m, _ := newTest(t, &fake{err: sqliteErr{code}}, Limits{})
		_, err := m.Credits(context.Background())
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("code %d: err = %v", code, err)
		}
	}
}

func TestQuery_OtherFailureReopensNextTime(t *testing.T) {
	f := &fake{err: errors.New("file is not a database /private/path")}
	m, _ := newTest(t, f, Limits{})
	_, err := m.Credits(context.Background())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	f.err = nil
	if _, err := m.Credits(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.opens.Load() < 2 {
		t.Fatalf("opens = %d", f.opens.Load())
	}
}

func TestClose_StopsFurtherCalls(t *testing.T) {
	m, _ := newTest(t, &fake{}, Limits{})
	if _, err := m.Credits(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Credits(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
}

func TestOpen_NoDriverLinked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credits.db")
	_ = os.WriteFile(path, []byte("x"), 0o600)
	m := New(path, WithOpener(func(string) (*sql.DB, error) { return nil, errors.New("sql: unknown driver") }))
	if _, err := m.Credits(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	sort.Strings(got)
	if want := []string{"Credits", "Licenses"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("bound methods = %v, want %v", got, want)
	}
	for i := 0; i < typ.NumMethod(); i++ {
		if typ.Method(i).Type.NumIn() != 2 { // receiver and ctx only
			t.Fatalf("%s takes arguments from the webview", typ.Method(i).Name)
		}
	}
}

func TestService_ErrorsAreBareSentinels(t *testing.T) {
	m, _ := newTest(t, &fake{err: errors.New("boom /private/path")}, Limits{})
	s := NewService(m)
	if _, err := s.Credits(context.Background()); err != ErrUnavailable {
		t.Fatalf("err = %v", err)
	}
	gone := NewService(New(filepath.Join(t.TempDir(), "x.db")))
	if _, err := gone.Licenses(context.Background()); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}
