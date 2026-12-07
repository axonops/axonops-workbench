//go:build bdd

package bdd_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/credits"
)

// scriptedDB is a database/sql driver the scenario scripts: it answers the
// two lists the About dialog needs, records every statement it is asked to
// run, and can be told to fail, block or report a SQLite result code. It
// stands in for SQLite, which is not linked in this build.
type scriptedDB struct {
	mu       sync.Mutex
	credits  [][]driver.Value
	licenses [][]driver.Value
	err      error
	failOnce bool
	block    bool
	opens    int
	stmts    []string
	withArgs int
	dsns     []string
}

// codedError carries a SQLite result code the way the real driver's errors do.
type codedError struct {
	code int
	msg  string
}

func (e codedError) Error() string { return e.msg }
func (e codedError) Code() int     { return e.code }

func (d *scriptedDB) Connect(context.Context) (driver.Conn, error) { return &scriptedConn{d}, nil }
func (d *scriptedDB) Driver() driver.Driver                        { return nil }

type scriptedConn struct{ d *scriptedDB }

func (c *scriptedConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *scriptedConn) Close() error                        { return nil }
func (c *scriptedConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }

func (c *scriptedConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	d := c.d
	d.mu.Lock()
	d.stmts = append(d.stmts, q)
	d.withArgs += len(args)
	err, block := d.err, d.block
	if d.failOnce {
		d.err, d.failOnce = nil, false
	}
	credits, licenses := d.credits, d.licenses
	d.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	switch lq := strings.ToLower(q); {
	case strings.Contains(lq, "from credits"):
		return &scriptedRows{cols: []string{"name", "license", "repository", "content"}, data: credits}, nil
	case strings.Contains(lq, "from licenses"):
		return &scriptedRows{cols: []string{"code", "name", "content"}, data: licenses}, nil
	}
	return nil, errors.New("unexpected statement")
}

type scriptedRows struct {
	cols []string
	data [][]driver.Value
	i    int
}

func (r *scriptedRows) Columns() []string { return r.cols }
func (r *scriptedRows) Close() error      { return nil }
func (r *scriptedRows) Next(dst []driver.Value) error {
	if r.i >= len(r.data) {
		return io.EOF
	}
	copy(dst, r.data[r.i])
	r.i++
	return nil
}

// creditsState is the credits part of a scenario.
type creditsState struct {
	db         *scriptedDB
	path       string
	limits     credits.Limits
	defaultOpn bool // use the real opener (no driver is linked)
	cannotOpen bool
	cancelled  bool

	mgr *credits.Manager
	svc *credits.Service

	gotCredits  []credits.Credit
	gotLicenses []credits.License
	creditsRaw  []credits.Credit
	licensesRaw []credits.License
}

func (w *world) creditsDB() *scriptedDB {
	if w.cd.db == nil {
		w.cd.db = &scriptedDB{}
	}
	return w.cd.db
}

func (w *world) creditsPath() (string, error) {
	if w.dir == "" {
		return "", errors.New("an empty workbench folder is needed first")
	}
	return filepath.Join(w.dir, "data", "credits.db"), nil
}

func (w *world) aCreditsDatabaseFile() error {
	p, err := w.creditsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	w.cd.path = p
	// The content is irrelevant: the scripted driver answers instead of SQLite.
	return os.WriteFile(p, []byte("not read by the scripted driver"), 0o600)
}

func (w *world) noCreditsDatabaseFile() error {
	p, err := w.creditsPath()
	if err != nil {
		return err
	}
	w.cd.path = p
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (w *world) aFolderStandsWhereTheDatabaseShouldBe() error {
	if err := w.noCreditsDatabaseFile(); err != nil {
		return err
	}
	return os.MkdirAll(w.cd.path, 0o700)
}

func (w *world) aLinkStandsWhereTheDatabaseShouldBe() error {
	if err := w.noCreditsDatabaseFile(); err != nil {
		return err
	}
	target := filepath.Join(w.dir, "real-credits.db")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.cd.path), 0o700); err != nil {
		return err
	}
	return os.Symlink(target, w.cd.path)
}

func (w *world) theDatabaseIsInstalledLater() error { return w.aCreditsDatabaseFile() }

func (w *world) creditsService() (*credits.Service, error) {
	c := &w.cd
	if c.svc != nil {
		return c.svc, nil
	}
	if c.path == "" {
		return nil, errors.New("no credits database location was chosen")
	}
	opts := []credits.Option{credits.WithLimits(c.limits)}
	if !c.defaultOpn {
		db := w.creditsDB()
		opts = append(opts, credits.WithOpener(func(dsn string) (*sql.DB, error) {
			db.mu.Lock()
			db.opens++
			db.dsns = append(db.dsns, dsn)
			db.mu.Unlock()
			if c.cannotOpen {
				return nil, errors.New("sql: unknown driver")
			}
			return sql.OpenDB(db), nil
		}))
	}
	c.mgr = credits.New(c.path, opts...)
	w.onCleanup(func() { _ = c.mgr.Close() })
	c.svc = credits.NewService(c.mgr)
	return c.svc, nil
}

func (w *world) beforeCreditsUse(what string) error {
	if w.cd.svc != nil {
		return fmt.Errorf("%s must be set before the first call", what)
	}
	return nil
}

func (w *world) useDefaultOpener() error {
	if err := w.beforeCreditsUse("the opener"); err != nil {
		return err
	}
	w.cd.defaultOpn = true
	return nil
}

func (w *world) theDatabaseCannotBeOpened() error {
	if err := w.beforeCreditsUse("the opener"); err != nil {
		return err
	}
	w.cd.cannotOpen = true
	return nil
}

func (w *world) creditsLimit(set func(*credits.Limits)) error {
	if err := w.beforeCreditsUse("the limit"); err != nil {
		return err
	}
	set(&w.cd.limits)
	return nil
}

// ---- scripting the database ----

func rowsOf(t *godog.Table) [][]driver.Value {
	var out [][]driver.Value
	for _, row := range t.Rows[1:] {
		var r []driver.Value
		for _, c := range row.Cells {
			r = append(r, c.Value)
		}
		out = append(out, r)
	}
	return out
}

func (w *world) theDatabaseHoldsTheseCredits(t *godog.Table) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.credits = rowsOf(t)
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseHoldsTheseLicenses(t *godog.Table) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.licenses = rowsOf(t)
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseHoldsABinaryCredit(name, license, content string) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.credits = [][]driver.Value{{name, license, nil, []byte(content)}}
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseHoldsNCredits(n int) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.credits = nil
	for i := 0; i < n; i++ {
		d.credits = append(d.credits, []driver.Value{fmt.Sprintf("n%d", i), "MIT", "r", "c"})
	}
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseHoldsALicenseOf(n int) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.licenses = [][]driver.Value{{"c", "n", strings.Repeat("x", n)}}
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseFailsOnceWithAnUnexpectedError() error {
	d := w.creditsDB()
	d.mu.Lock()
	d.err, d.failOnce = errors.New("something unexpected"), true
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseFailsWithTheMessage(msg string) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.err = errors.New(msg)
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseReportsCode(code int) error {
	d := w.creditsDB()
	d.mu.Lock()
	d.err = codedError{code: code, msg: "database is locked at /private/path/credits.db"}
	d.mu.Unlock()
	return nil
}

func (w *world) theDatabaseNeverAnswers() error {
	d := w.creditsDB()
	d.mu.Lock()
	d.block = true
	d.mu.Unlock()
	return nil
}

// ---- asking ----

func (w *world) creditsCtx() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	if w.cd.cancelled {
		cancel()
	}
	return ctx, cancel
}

func (w *world) iAskForTheCredits() error {
	svc, err := w.creditsService()
	if err != nil {
		return err
	}
	ctx, cancel := w.creditsCtx()
	defer cancel()
	got, err := svc.Credits(ctx)
	w.cd.gotCredits = got
	return w.record(err)
}

func (w *world) iAskForTheLicenses() error {
	svc, err := w.creditsService()
	if err != nil {
		return err
	}
	ctx, cancel := w.creditsCtx()
	defer cancel()
	got, err := svc.Licenses(ctx)
	w.cd.gotLicenses = got
	return w.record(err)
}

func (w *world) theCreditsServiceIsClosed() error {
	if _, err := w.creditsService(); err != nil {
		return err
	}
	return w.record(w.cd.mgr.Close())
}

// ---- results ----

func (w *world) iReceiveTheseCredits(t *godog.Table) error {
	var want []credits.Credit
	for _, r := range t.Rows[1:] {
		c := r.Cells
		want = append(want, credits.Credit{Name: c[0].Value, License: c[1].Value, Repository: c[2].Value, Content: c[3].Value})
	}
	if !reflect.DeepEqual(w.cd.gotCredits, want) {
		return fmt.Errorf("received %+v, want %+v", w.cd.gotCredits, want)
	}
	return nil
}

func (w *world) iReceiveTheseLicenses(t *godog.Table) error {
	var want []credits.License
	for _, r := range t.Rows[1:] {
		c := r.Cells
		want = append(want, credits.License{Code: c[0].Value, Name: c[1].Value, Content: c[2].Value})
	}
	if !reflect.DeepEqual(w.cd.gotLicenses, want) {
		return fmt.Errorf("received %+v, want %+v", w.cd.gotLicenses, want)
	}
	return nil
}

func (w *world) iReceiveNoCredits() error {
	if w.cd.gotCredits != nil {
		return fmt.Errorf("received %d credits, want none", len(w.cd.gotCredits))
	}
	return nil
}

func (w *world) iReceiveNoLicenses() error {
	if w.cd.gotLicenses != nil {
		return fmt.Errorf("received %d licenses, want none", len(w.cd.gotLicenses))
	}
	return nil
}

func (w *world) iReceiveNCredits(n int) error {
	if len(w.cd.gotCredits) != n {
		return fmt.Errorf("received %d credits, want %d", len(w.cd.gotCredits), n)
	}
	return nil
}

func jsonIs(v any, want string) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if string(b) != want {
		return fmt.Errorf("the web view receives %s, want %s", b, want)
	}
	return nil
}

func (w *world) creditsAreAnEmptyList() error  { return jsonIs(w.cd.gotCredits, "[]") }
func (w *world) licensesAreAnEmptyList() error { return jsonIs(w.cd.gotLicenses, "[]") }

func (w *world) theDatabaseRanOnlyReadOnlyStatements() error {
	d := w.creditsDB()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.stmts) == 0 {
		return errors.New("the database was not asked anything")
	}
	for _, q := range d.stmts {
		if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "SELECT ") || strings.ContainsAny(q, ";?$@") {
			return fmt.Errorf("the database was asked to run %q", q)
		}
	}
	if d.withArgs != 0 {
		return fmt.Errorf("statements carried %d parameters", d.withArgs)
	}
	return nil
}

func (w *world) theDatabaseWasOpenedReadOnly() error {
	d := w.creditsDB()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.dsns) == 0 {
		return errors.New("the database was never opened")
	}
	u, err := url.Parse(d.dsns[0])
	if err != nil {
		return err
	}
	q := u.Query()
	if q.Get("mode") != "ro" {
		return fmt.Errorf("mode = %q in %s, want ro", q.Get("mode"), d.dsns[0])
	}
	if !slices.Contains(q["_pragma"], "query_only(1)") {
		return fmt.Errorf("query_only(1) is not set in %s", d.dsns[0])
	}
	for _, p := range q["_pragma"] {
		if strings.HasPrefix(p, "journal_mode") {
			return fmt.Errorf("a read-only asset must not change journal mode: %s", p)
		}
	}
	return nil
}

func (w *world) theDatabaseWasNeverOpened() error {
	d := w.creditsDB()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.opens != 0 || len(d.stmts) != 0 {
		return fmt.Errorf("the database was opened %d times and asked %d statements", d.opens, len(d.stmts))
	}
	return nil
}

func (w *world) theErrorTextDoesNotMention(s string) error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	if strings.Contains(w.err.Error(), s) {
		return fmt.Errorf("the error text %q mentions %q", w.err, s)
	}
	return nil
}

func (w *world) theErrorTextDoesNotMentionTheFolder() error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	for _, s := range []string{w.dir, w.cd.path, filepath.Base(w.cd.path)} {
		if s != "" && strings.Contains(w.err.Error(), s) {
			return fmt.Errorf("the error text %q mentions %q", w.err, s)
		}
	}
	return nil
}

// ---- bound surface ----

func (w *world) theCreditsServiceCanBeCalledOnlyThrough(t *godog.Table) error {
	var want []string
	for _, row := range t.Rows {
		want = append(want, row.Cells[0].Value)
	}
	slices.Sort(want)
	typ := reflect.TypeOf(&credits.Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	return nil
}

func (w *world) noCreditsMethodTakesAnything() error {
	typ := reflect.TypeOf(&credits.Service{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		if m.Type.NumIn() != 2 { // the receiver and the context
			return fmt.Errorf("%s takes %d arguments from the web view", m.Name, m.Type.NumIn()-2)
		}
	}
	return nil
}

func (w *world) theBoundCreditsServiceEmbedsNothing() error {
	typ := reflect.TypeOf(credits.Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", typ.Field(i).Type)
		}
	}
	return nil
}

func registerCredits(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a credits database file$`, w.aCreditsDatabaseFile)
	sc.Step(`^there is no credits database file$`, w.noCreditsDatabaseFile)
	sc.Step(`^a folder stands where the credits database should be$`, w.aFolderStandsWhereTheDatabaseShouldBe)
	sc.Step(`^a link stands where the credits database should be$`, w.aLinkStandsWhereTheDatabaseShouldBe)
	sc.Step(`^a credits database file is installed$`, w.theDatabaseIsInstalledLater)
	sc.Step(`^the credits service uses the default database opener$`, w.useDefaultOpener)
	sc.Step(`^the database cannot be opened$`, w.theDatabaseCannotBeOpened)
	sc.Step(`^a result may have at most (\d+) rows$`, func(n int) error {
		return w.creditsLimit(func(l *credits.Limits) { l.MaxRows = n })
	})
	sc.Step(`^a result may have at most (\d+) bytes of text$`, func(n int) error {
		return w.creditsLimit(func(l *credits.Limits) { l.MaxBytes = n })
	})
	sc.Step(`^a call may take at most (\d+) milliseconds$`, func(n int) error {
		return w.creditsLimit(func(l *credits.Limits) { l.Timeout = time.Duration(n) * time.Millisecond })
	})

	sc.Step(`^the database holds these credits:$`, w.theDatabaseHoldsTheseCredits)
	sc.Step(`^the database holds these licenses:$`, w.theDatabaseHoldsTheseLicenses)
	sc.Step(`^the database holds a credit "([^"]*)" under "([^"]*)" with no repository and the content stored as binary "([^"]*)"$`, w.theDatabaseHoldsABinaryCredit)
	sc.Step(`^the database holds (\d+) credits$`, w.theDatabaseHoldsNCredits)
	sc.Step(`^the database holds a license with (\d+) bytes of text$`, w.theDatabaseHoldsALicenseOf)
	sc.Step(`^the database fails once with an unexpected error$`, w.theDatabaseFailsOnceWithAnUnexpectedError)
	sc.Step(`^the database fails with the message "([^"]*)"$`, w.theDatabaseFailsWithTheMessage)
	sc.Step(`^the database reports the SQLite result code (\d+)$`, w.theDatabaseReportsCode)
	sc.Step(`^the database never answers$`, w.theDatabaseNeverAnswers)

	sc.Step(`^I ask for the credits$`, w.iAskForTheCredits)
	sc.Step(`^I ask for the licenses$`, w.iAskForTheLicenses)
	sc.Step(`^the credits service is closed$`, w.theCreditsServiceIsClosed)

	sc.Step(`^I receive these credits:$`, w.iReceiveTheseCredits)
	sc.Step(`^I receive these licenses:$`, w.iReceiveTheseLicenses)
	sc.Step(`^I receive no credits$`, w.iReceiveNoCredits)
	sc.Step(`^I receive no licenses$`, w.iReceiveNoLicenses)
	sc.Step(`^I receive (\d+) credits$`, w.iReceiveNCredits)
	sc.Step(`^the credits are sent to the web view as an empty list$`, w.creditsAreAnEmptyList)
	sc.Step(`^the licenses are sent to the web view as an empty list$`, w.licensesAreAnEmptyList)
	sc.Step(`^the database ran only read-only statements without parameters$`, w.theDatabaseRanOnlyReadOnlyStatements)
	sc.Step(`^the database was opened read-only$`, w.theDatabaseWasOpenedReadOnly)
	sc.Step(`^the database was never opened$`, w.theDatabaseWasNeverOpened)
	sc.Step(`^the error text does not mention "([^"]*)"$`, w.theErrorTextDoesNotMention)
	sc.Step(`^the error text does not mention the folder of the database$`, w.theErrorTextDoesNotMentionTheFolder)

	sc.Step(`^the credits service can be called from the web view only through these methods:$`, w.theCreditsServiceCanBeCalledOnlyThrough)
	sc.Step(`^no credits service method takes anything from the web view$`, w.noCreditsMethodTakesAnything)
	sc.Step(`^the bound credits service embeds nothing$`, w.theBoundCreditsServiceEmbedsNothing)
}
