//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

// The cqlai service is exercised through its public API with a scripted
// cqlai.Driver (cqlCluster, in cql_fake_test.go). The package is built here
// without the cqlai_public tag, so the real driver is not linked.

const (
	cqlWait          = 5 * time.Second
	cqlSecretsSvc    = "AxonOpsWorkbenchClustersSecrets"
	cqlStatementSize = 256 * 1024
)

type cqlBg struct {
	res cqlai.ExecuteResult
	err error
}

// cqlState is the cqlai part of a scenario.
type cqlState struct {
	cluster *cqlCluster
	limits  cqlai.Limits

	tunnels       cqlTunnels
	tunnelSrc     cqlai.TunnelSource // a real tunnel manager, when a scenario has one
	keychain      *keychaintest.Store
	grants        cqlGrants
	log           *cqlLog
	defaultDriver bool
	cancelled     bool

	mgr *cqlai.Manager
	svc *cqlai.Service

	req  cqlai.ConnectRequest
	ereq cqlai.ExecuteRequest

	ids  []string
	cur  int
	conn cqlai.ConnectResult

	res     cqlai.ExecuteResult
	cursors []string
	total   [][]any
	seen    []string

	status     cqlai.Status
	wasRunning bool
	listLen    int
	keyspaces  []cqlai.KeyspaceInfo
	tables     []cqlai.TableSummary
	objects    map[string][]string
	detail     cqlai.TableDetail
	ddl        string
	trace      cqlai.Trace
	connTest   cqlai.TestResult
	bg         chan cqlBg

	// The AI query mode: the provider settings (nil when none is set up),
	// the last answer, and how many statements the cluster had run when the
	// question was asked.
	aiSet  bool
	aiCfg  *cqlai.AIConfig
	aiAns  cqlai.AIAnswer
	aiMark int
}

func (w *world) cqc() *cqlCluster {
	if w.cq.cluster == nil {
		w.cq.cluster = newCQLCluster()
	}
	return w.cq.cluster
}

// cqService builds the Manager and the bound Service on first use, so every
// Given step has configured it by then.
func (w *world) cqService() *cqlai.Service {
	q := &w.cq
	if q.svc != nil {
		return q.svc
	}
	cl := w.cqc()
	var opts []cqlai.Option
	opts = append(opts, cqlai.WithLimits(q.limits))
	if q.tunnelSrc != nil {
		opts = append(opts, cqlai.WithTunnels(q.tunnelSrc))
	} else if q.tunnels != nil {
		opts = append(opts, cqlai.WithTunnels(q.tunnels))
	}
	if q.keychain != nil {
		opts = append(opts, cqlai.WithSecrets(q.keychain))
	}
	if q.grants != nil {
		opts = append(opts, cqlai.WithGrants(q.grants))
	}
	if q.log != nil {
		opts = append(opts, cqlai.WithLogger(q.log))
	}
	if q.aiSet {
		cfg := q.aiCfg
		opts = append(opts, cqlai.WithAIConfig(func(context.Context) (cqlai.AIConfig, error) {
			if cfg == nil {
				return cqlai.AIConfig{}, cqlai.ErrAINotConfigured
			}
			return *cfg, nil
		}))
	}
	var drv cqlai.Driver = cl
	if q.defaultDriver {
		d, err := cqlai.NewDriver("")
		if err != nil {
			panic(err) // the placeholder driver cannot fail
		}
		drv = d
	}
	q.mgr = cqlai.NewManager(drv, opts...)
	q.svc = cqlai.NewService(q.mgr)
	w.onCleanup(func() {
		cl.releaseStatements()
		cl.openOpenGate()
		q.mgr.Shutdown()
	})
	return q.svc
}

func (w *world) cqConfigure(f func(q *cqlState)) error {
	if w.cq.svc != nil {
		return errors.New("the service is already running: configure it before the first call")
	}
	f(&w.cq)
	return nil
}

func (w *world) cqCtx() context.Context {
	if !w.cq.cancelled {
		return context.Background()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func (w *world) cqSessionID() (string, error) {
	q := &w.cq
	if len(q.ids) == 0 {
		return "", errors.New("no session has been opened in this scenario")
	}
	return q.ids[q.cur], nil
}

// cqRecord remembers everything the web view would see, for the secrecy
// checks, and the outcome for the shared Then steps.
func (w *world) cqRecord(res any, err error) error {
	q := &w.cq
	if err != nil {
		q.seen = append(q.seen, err.Error())
	}
	if b, e := json.Marshal(res); e == nil {
		q.seen = append(q.seen, string(b))
	}
	return w.record(err)
}

// ---- described values ----

func cqHostOf(desc string) (string, error) {
	switch desc {
	case "empty":
		return "", nil
	case "containing a space":
		return "db example.com", nil
	case "containing a line break":
		return "db.example.com\n", nil
	case "not valid UTF-8":
		return "db\xff.example.com", nil
	case "containing a non-breaking space":
		return "db\u00a0example.com", nil
	case "containing an ideographic space":
		return "db\u3000example.com", nil
	case "containing a non-ASCII letter":
		return "d\u00e9.example.com", nil
	case "containing a slash":
		return "db.example.com/x", nil
	case "containing an at sign":
		return "user@db.example.com", nil
	case "of 253 characters":
		return strings.Repeat("a", 253), nil
	case "of 254 characters":
		return strings.Repeat("a", 254), nil
	}
	return "", fmt.Errorf("unknown host description %q", desc)
}

func cqSecretOf(desc string) (string, error) {
	switch desc {
	case "of 4096 characters":
		return strings.Repeat("p", 4096), nil
	case "of 4097 characters":
		return strings.Repeat("p", 4097), nil
	case "containing a NUL byte":
		return "pa\x00ss", nil
	case "not valid UTF-8":
		return "pa\xffss", nil
	}
	return "", fmt.Errorf("unknown secret description %q", desc)
}

func cqNameOf(desc string) (string, error) {
	switch desc {
	case "of 256 bytes":
		return strings.Repeat("k", 256), nil
	case "of 257 bytes":
		return strings.Repeat("k", 257), nil
	case "containing a line break":
		return "shop\nops", nil
	case "not valid UTF-8":
		return "sh\xffop", nil
	case "containing a space":
		return "my shop", nil
	case "containing a quote":
		return "sh\"op", nil
	case "containing a hyphen":
		return "my-shop", nil
	}
	return "", fmt.Errorf("unknown name description %q", desc)
}

func cqStatementOf(desc string) (string, error) {
	switch desc {
	case "empty":
		return "", nil
	case "only blanks":
		return " \t\n ", nil
	case "containing a NUL byte":
		return "SELECT 1\x00", nil
	case "not valid UTF-8":
		return "SELECT \xff", nil
	case "of 262144 bytes":
		return "SELECT " + strings.Repeat("x", cqlStatementSize-7), nil
	case "of 262145 bytes":
		return "SELECT " + strings.Repeat("x", cqlStatementSize-6), nil
	}
	return "", fmt.Errorf("unknown statement description %q", desc)
}

func cqPEM(label string) string {
	return "-----BEGIN CERTIFICATE-----\n" + label + "\n-----END CERTIFICATE-----\n"
}

// ---- Given: the cluster ----

func (w *world) aClusterThatAcceptsConnections() error { w.cqc(); return nil }

func (w *world) theClusterRunsVersion(v string) error {
	c := w.cqc()
	c.mu.Lock()
	c.version = v
	c.mu.Unlock()
	return nil
}

func (w *world) theClusterFailsToOpenWith(kind, mention string) error {
	if kind == "an unexpected error" {
		return w.theClusterFailsToOpenUnexpectedly()
	}
	want, ok := failureKinds[kind]
	if !ok {
		return fmt.Errorf("unknown failure kind %q", kind)
	}
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if mention != "" {
		c.openErr = fmt.Errorf("%w: dial tcp %s:9042 with password %s", want, w.cq.req.Host, w.cq.req.Password)
	} else {
		c.openErr = want
	}
	return nil
}

func (w *world) theClusterFailsToOpenUnexpectedly() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.openErr = fmt.Errorf("gocql: unable to dial %s:9042 with password %s", w.cq.req.Host, w.cq.req.Password)
	return nil
}

func (w *world) theClusterHoldsNewConnections() error {
	c := w.cqc()
	c.mu.Lock()
	c.openGate = make(chan struct{})
	c.mu.Unlock()
	return nil
}

func (w *world) theHeldConnectionIsReleased() error { w.cqc().openOpenGate(); return nil }

func (w *world) theEnvironmentHoldsCredentials() error {
	c := w.cqc()
	c.mu.Lock()
	c.ambient = true
	c.mu.Unlock()
	return nil
}

func (w *world) theStatementReturnsRows(stmt string, n int) error {
	w.cqc().script(stmt).rows = n
	return nil
}

func (w *world) theStatementReturnsRowsOfWidth(stmt string, n, width int) error {
	s := w.cqc().script(stmt)
	s.rows, s.width = n, width
	return nil
}

func (w *world) theStatementIgnoresPageSize(stmt string) error {
	w.cqc().script(stmt).ignorePage = true
	return nil
}

func (w *world) theStatementNeverFinishes(stmt string) error {
	w.cqc().script(stmt).block = true
	return nil
}

func (w *world) theStatementIsRefused(stmt string, code int, msg string) error {
	w.cqc().script(stmt).stmtErr = &cqlai.StatementError{Code: code, Message: msg}
	return nil
}

func (w *world) theStatementIsRefusedWithLongMessage(stmt string, code, n int, ch string) error {
	return w.theStatementIsRefused(stmt, code, strings.Repeat(ch, n))
}

func (w *world) theStatementReturnsNaN(stmt string) error {
	w.cqc().script(stmt).values = [][]any{{math.NaN()}}
	return nil
}

func (w *world) theClusterAddsWarnings(n, size int) error {
	c := w.cqc()
	c.mu.Lock()
	c.warnCount, c.warnBytes = n, size
	c.mu.Unlock()
	return nil
}

func (w *world) theClusterLosesTheConnectionOnNextPage() error {
	c := w.cqc()
	c.mu.Lock()
	c.failPage = fmt.Errorf("gocql: connection reset by %s", "10.1.2.3")
	c.mu.Unlock()
	return nil
}

func (w *world) theClusterRefusesNextPage(code int, msg string) error {
	c := w.cqc()
	c.mu.Lock()
	c.refusePage = &cqlai.StatementError{Code: code, Message: msg}
	c.mu.Unlock()
	return nil
}

func (w *world) theClusterHasKeyspaces(t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		c.keyspaces = append(c.keyspaces, cqlai.KeyspaceInfo{Name: r.Cells[0].Value, Virtual: r.Cells[1].Value == "yes"})
	}
	return nil
}

func (w *world) theClusterHasNKeyspaces(n int) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < n; i++ {
		c.keyspaces = append(c.keyspaces, cqlai.KeyspaceInfo{Name: "ks" + strconv.Itoa(i)})
	}
	return nil
}

func (w *world) theKeyspaceHasTables(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		c.tables[ks] = append(c.tables[ks], cqlai.TableSummary{Name: r.Cells[0].Value, Virtual: r.Cells[1].Value == "yes"})
	}
	return nil
}

func (w *world) theKeyspaceHoldsObjects(ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.objects[ks] == nil {
		c.objects[ks] = map[string][]string{}
	}
	for _, r := range t.Rows[1:] {
		k := r.Cells[0].Value
		c.objects[ks][k] = append(c.objects[ks][k], r.Cells[1].Value)
	}
	return nil
}

func (w *world) theTableHasColumns(table, ks string, t *godog.Table) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		pos, err := strconv.Atoi(r.Cells[3].Value)
		if err != nil {
			return err
		}
		c.columns[ks+"."+table] = append(c.columns[ks+"."+table], cqlai.ColumnInfo{
			Name: r.Cells[0].Value, Type: r.Cells[1].Value, Kind: r.Cells[2].Value,
			Position: pos, ClusteringOrder: r.Cells[4].Value,
		})
	}
	return nil
}

func (w *world) theClusterNeverAnswersMetadata() error {
	c := w.cqc()
	c.mu.Lock()
	c.blockMeta = true
	c.mu.Unlock()
	return nil
}

func (w *world) theClusterCannotReconnect() error {
	c := w.cqc()
	c.mu.Lock()
	c.useErr = errors.New("gocql: cannot reconnect to 10.1.2.3")
	c.mu.Unlock()
	return nil
}

func (w *world) theClusterRefusesKeyspaceChange(code int, msg string) error {
	c := w.cqc()
	c.mu.Lock()
	c.useErr = &cqlai.StatementError{Code: code, Message: msg}
	c.mu.Unlock()
	return nil
}

// ---- Given: the application ----

func (w *world) limit(f func(l *cqlai.Limits)) error {
	return w.cqConfigure(func(q *cqlState) { f(&q.limits) })
}

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func (w *world) theApplicationResolvesTunnels() error {
	return w.cqConfigure(func(q *cqlState) {
		if q.tunnels == nil {
			q.tunnels = cqlTunnels{}
		}
	})
}

func (w *world) theTunnelIsOpen(id string, port int) error {
	return w.cqConfigure(func(q *cqlState) {
		if q.tunnels == nil {
			q.tunnels = cqlTunnels{}
		}
		q.tunnels[id] = port
	})
}

func (w *world) theTunnelIsNotOpen(id string) error { return w.theApplicationResolvesTunnels() }

func (w *world) theApplicationReadsSavedSecrets() error {
	return w.cqConfigure(func(q *cqlState) {
		if q.keychain == nil {
			q.keychain = keychaintest.New()
		}
	})
}

func (w *world) theKeychainHoldsSecrets(id, user, pass string) error {
	b, err := json.Marshal(map[string]string{"username": user, "password": pass})
	if err != nil {
		return err
	}
	return w.theKeychainHoldsText(string(b), id)
}

func (w *world) theKeychainHoldsDescribed(desc, id string) error {
	texts := map[string]string{
		"not json":                           "not json",
		"missing the password":               `{"username":"bob"}`,
		"holding a NUL byte in the password": `{"username":"bob","password":"a\u0000b"}`,
	}
	text, ok := texts[desc]
	if !ok {
		return fmt.Errorf("unknown secrets description %q", desc)
	}
	return w.theKeychainHoldsText(text, id)
}

func (w *world) theKeychainHoldsText(text, id string) error {
	if err := w.theApplicationReadsSavedSecrets(); err != nil {
		return err
	}
	w.cq.keychain.Seed(cqlSecretsSvc, id, text)
	return nil
}

func (w *world) theKeychainFails(msg string) error {
	if err := w.theApplicationReadsSavedSecrets(); err != nil {
		return err
	}
	w.cq.keychain.FailWith(errors.New(msg))
	return nil
}

func (w *world) theApplicationRedeemsGrants() error {
	return w.cqConfigure(func(q *cqlState) {
		if q.grants == nil {
			q.grants = cqlGrants{}
		}
	})
}

func (w *world) theGrantHolds(token, label string) error {
	if err := w.theApplicationRedeemsGrants(); err != nil {
		return err
	}
	w.cq.grants[token] = []byte(cqPEM(label))
	return nil
}

func (w *world) theGrantHoldsNonPEM(token string) error {
	if err := w.theApplicationRedeemsGrants(); err != nil {
		return err
	}
	w.cq.grants[token] = []byte("just some text")
	return nil
}

func (w *world) theApplicationKeepsALog() error {
	return w.cqConfigure(func(q *cqlState) { q.log = &cqlLog{} })
}

func (w *world) theApplicationUsesTheDefaultDriver() error {
	return w.cqConfigure(func(q *cqlState) { q.defaultDriver = true })
}

func (w *world) theContextIsCancelled() error { w.cq.cancelled = true; return nil }

// ---- Given: the request ----

func (w *world) aRequestForHost(h string) error {
	w.cq.req = cqlai.ConnectRequest{Host: h}
	return nil
}

func (w *world) aRequestForHostDescribed(desc string) error {
	h, err := cqHostOf(desc)
	if err != nil {
		return err
	}
	return w.aRequestForHost(h)
}

func (w *world) aRequestNamingOnlyTunnel(id string) error {
	w.cq.req = cqlai.ConnectRequest{TunnelID: id}
	return nil
}

func (w *world) req(f func(r *cqlai.ConnectRequest)) error { f(&w.cq.req); return nil }

func (w *world) theRequestGivesFile(file, how, value string) error {
	r := &w.cq.req
	r.SSL.Enabled = true
	var pem, grant *string
	switch file {
	case "CA certificate":
		pem, grant = &r.SSL.CACert, &r.SSL.CACertGrant
	case "client certificate":
		pem, grant = &r.SSL.ClientCert, &r.SSL.ClientCertGrant
	case "client key":
		pem, grant = &r.SSL.ClientKey, &r.SSL.ClientKeyGrant
	default:
		return fmt.Errorf("unknown file %q", file)
	}
	switch how {
	case "the certificate":
		*pem = cqPEM(value)
	case "the grant":
		*grant = value
	case "text that is not a certificate":
		*pem = "just some text"
	case "a certificate larger than the size limit":
		*pem = cqPEM(strings.Repeat("A", 64*1024))
	default:
		return fmt.Errorf("unknown way %q", how)
	}
	return nil
}

// ---- When: sessions ----

func (w *world) iConnect() error {
	q := &w.cq
	r, err := w.cqService().Connect(w.cqCtx(), q.req)
	if err == nil {
		q.ids = append(q.ids, r.ID)
		q.cur = len(q.ids) - 1
		q.conn = r
	}
	return w.cqRecord(r, err)
}

func (w *world) iConnectN(n int) error {
	for i := 0; i < n; i++ {
		if err := w.iConnect(); err != nil {
			return err
		}
		if w.err != nil {
			return nil
		}
	}
	return nil
}

func (w *world) iTestTheConnection() error {
	r, err := w.cqService().TestConnection(w.cqCtx(), w.cq.req)
	w.cq.connTest = r
	return w.cqRecord(r, err)
}

func (w *world) iSwitchToSession(n int) error {
	if n < 1 || n > len(w.cq.ids) {
		return fmt.Errorf("there is no session number %d", n)
	}
	w.cq.cur = n - 1
	return nil
}

func (w *world) iReferToAMissingSession() error {
	q := &w.cq
	q.ids = append(q.ids, "0123456789abcdef0123456789abcdef")
	q.cur = len(q.ids) - 1
	return nil
}

func (w *world) iCloseTheSession() error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	return w.cqRecord(nil, w.cqService().Close(w.cqCtx(), id))
}

func (w *world) iCloseAllSessions() error {
	return w.cqRecord(nil, w.cqService().CloseAll(w.cqCtx()))
}

func (w *world) theApplicationShutsDown() error {
	w.cqService()
	w.cq.mgr.Shutdown()
	return nil
}

func (w *world) iAskForTheStatus() error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	st, err := w.cqService().Status(w.cqCtx(), id)
	w.cq.status = st
	return w.cqRecord(st, err)
}

func (w *world) iCancelTheRunningStatement() error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	ok, err := w.cqService().Cancel(w.cqCtx(), id)
	w.cq.wasRunning = ok
	return w.cqRecord(ok, err)
}

func (w *world) iWaitForIdle() error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(cqlWait)
	for {
		st, err := w.cqService().Status(context.Background(), id)
		if err != nil {
			return fmt.Errorf("status of the session: %w", err)
		}
		if st.State == "idle" {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the session did not become idle")
		}
		runtime.Gosched()
	}
}

// ---- When: statements ----

func (w *world) take(res cqlai.ExecuteResult, err error, first bool) error {
	q := &w.cq
	q.res = res
	if err == nil {
		if first {
			q.total = nil
		}
		q.total = append(q.total, res.Rows...)
		if res.Cursor != "" {
			q.cursors = append(q.cursors, res.Cursor)
		}
	}
	return w.cqRecord(res, err)
}

func (w *world) iExecute(stmt string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	req := w.cq.ereq
	req.Statement = stmt
	res, err := w.cqService().Execute(w.cqCtx(), id, req)
	return w.take(res, err, true)
}

func (w *world) iExecuteTimes(stmt string, n int) error {
	for i := 0; i < n; i++ {
		if err := w.iExecute(stmt); err != nil {
			return err
		}
		if w.err != nil {
			return nil
		}
	}
	return nil
}

func (w *world) iExecuteDescribed(desc string) error {
	stmt, err := cqStatementOf(desc)
	if err != nil {
		return err
	}
	return w.iExecute(stmt)
}

func (w *world) nextPage(cursor string, timeout int) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	res, err := w.cqService().NextPage(w.cqCtx(), id, cursor, timeout)
	return w.take(res, err, false)
}

func (w *world) iFetchTheNextPage() error {
	if w.cq.res.Cursor == "" {
		return errors.New("the last result has no cursor")
	}
	return w.nextPage(w.cq.res.Cursor, 0)
}

func (w *world) iFetchTheNextPageWithTimeout(n int) error {
	if w.cq.res.Cursor == "" {
		return errors.New("the last result has no cursor")
	}
	return w.nextPage(w.cq.res.Cursor, n)
}

func (w *world) iFetchAfterCursorNumber(n int) error {
	if n < 1 || n > len(w.cq.cursors) {
		return fmt.Errorf("there is no cursor number %d", n)
	}
	return w.nextPage(w.cq.cursors[n-1], 0)
}

func (w *world) iFetchAfterCursor(c string) error { return w.nextPage(c, 0) }

func (w *world) iFetchEveryRemainingPage() error {
	for i := 0; i < 1000 && w.cq.res.Cursor != ""; i++ {
		if err := w.iFetchTheNextPage(); err != nil {
			return err
		}
		if w.err != nil {
			return nil
		}
	}
	return nil
}

// iCall runs one bound method with valid arguments, to show how every method
// treats the state of the session it is given.
func (w *world) iCall(method string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	svc, ctx := w.cqService(), w.cqCtx()
	switch method {
	case "Execute":
		return w.iExecute("SELECT now() FROM system.local")
	case "NextPage":
		return w.nextPage("0123456789abcdef", 0)
	case "Cancel":
		_, err = svc.Cancel(ctx, id)
	case "Close":
		err = svc.Close(ctx, id)
	case "Status":
		_, err = svc.Status(ctx, id)
	case "Keyspaces":
		_, err = svc.Keyspaces(ctx, id)
	case "Metadata":
		_, err = svc.Metadata(ctx, id)
	case "Tables":
		_, err = svc.Tables(ctx, id, "shop")
	case "Objects":
		_, err = svc.Objects(ctx, id, "shop")
	case "Table":
		_, err = svc.Table(ctx, id, "shop", "orders")
	case "DDL":
		_, err = svc.DDL(ctx, id, "cluster", "", "")
	case "Trace":
		_, err = svc.Trace(ctx, id)
	case "UseKeyspace":
		err = svc.UseKeyspace(ctx, id, "shop")
	default:
		return fmt.Errorf("unknown method %q", method)
	}
	return w.record(err)
}

func (w *world) iStartExecutingAndWait(stmt string) error {
	q := &w.cq
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	svc := w.cqService()
	req := q.ereq
	req.Statement = stmt
	q.bg = make(chan cqlBg, 1)
	bg := q.bg
	go func() {
		res, err := svc.Execute(context.Background(), id, req)
		bg <- cqlBg{res, err}
	}()
	select {
	case <-w.cqc().started:
		return nil
	case <-time.After(cqlWait):
		return errors.New("the cluster never started the statement")
	}
}

func (w *world) iReleaseTheRunningStatement() error { w.cqc().releaseStatements(); return nil }

func (w *world) bgResult() (cqlBg, error) {
	if w.cq.bg == nil {
		return cqlBg{}, errors.New("no statement was started in the background")
	}
	select {
	case r := <-w.cq.bg:
		return r, nil
	case <-time.After(cqlWait):
		return cqlBg{}, errors.New("the running statement did not end")
	}
}

func (w *world) theRunningStatementEndsWith(kind string) error {
	want, ok := failureKinds[kind]
	if !ok {
		return fmt.Errorf("unknown failure kind %q", kind)
	}
	r, err := w.bgResult()
	if err != nil {
		return err
	}
	if !errors.Is(r.err, want) {
		return fmt.Errorf("expected the running statement to end with %s (%v), got: %v", kind, want, r.err)
	}
	return nil
}

func (w *world) theRunningStatementCompletes(n int) error {
	r, err := w.bgResult()
	if err != nil {
		return err
	}
	if r.err != nil {
		return fmt.Errorf("the running statement failed: %w", r.err)
	}
	if len(r.res.Rows) != n {
		return fmt.Errorf("the running statement returned %d rows, want %d", len(r.res.Rows), n)
	}
	return nil
}

// ---- When: metadata ----

func (w *world) iListKeyspaces() error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	r, err := w.cqService().Keyspaces(w.cqCtx(), id)
	w.cq.keyspaces, w.cq.listLen = r, len(r)
	return w.cqRecord(r, err)
}

func (w *world) iListTables(ks string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	r, err := w.cqService().Tables(w.cqCtx(), id, ks)
	w.cq.tables, w.cq.listLen = r, len(r)
	return w.cqRecord(r, err)
}

func (w *world) iListObjects(ks string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	r, err := w.cqService().Objects(w.cqCtx(), id, ks)
	w.cq.objects, w.cq.listLen = r, 0
	for _, v := range r {
		w.cq.listLen += len(v)
	}
	return w.cqRecord(r, err)
}

func (w *world) iDescribeTable(table, ks string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	r, err := w.cqService().Table(w.cqCtx(), id, ks, table)
	w.cq.detail, w.cq.listLen = r, len(r.Columns)
	return w.cqRecord(r, err)
}

func (w *world) iAskForDDL(kind, ks, name string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	r, err := w.cqService().DDL(w.cqCtx(), id, kind, ks, name)
	w.cq.ddl = r
	return w.cqRecord(r, err)
}

func (w *world) iAskForTheTrace() error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	r, err := w.cqService().Trace(w.cqCtx(), id)
	w.cq.trace = r
	return w.cqRecord(r, err)
}

func (w *world) iSwitchKeyspace(ks string) error {
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	return w.cqRecord(nil, w.cqService().UseKeyspace(w.cqCtx(), id, ks))
}

func (w *world) iSwitchKeyspaceDescribed(desc string) error {
	ks, err := cqNameOf(desc)
	if err != nil {
		return err
	}
	return w.iSwitchKeyspace(ks)
}

// ---- Then: connecting ----

func (w *world) iReceiveASession(version string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if w.cq.conn.ID == "" {
		return errors.New("the session identifier is empty")
	}
	if w.cq.conn.Version != version {
		return fmt.Errorf("server version is %q, want %q", w.cq.conn.Version, version)
	}
	return nil
}

func (w *world) lastParams() (cqlai.ConnectParams, error) {
	p, ok := w.cqc().lastParams()
	if !ok {
		return p, errors.New("the cluster was never contacted")
	}
	return p, nil
}

func (w *world) theClusterWasContactedAt(host string, port int) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if p.Host != host || p.Port != port {
		return fmt.Errorf("the cluster was contacted at %s:%d, want %s:%d", p.Host, p.Port, host, port)
	}
	return nil
}

func (w *world) theClusterWasGivenTimeouts(connect, request int) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if p.ConnectTimeout != time.Duration(connect)*time.Second || p.RequestTimeout != time.Duration(request)*time.Second {
		return fmt.Errorf("the cluster was given timeouts %s and %s, want %ds and %ds", p.ConnectTimeout, p.RequestTimeout, connect, request)
	}
	return nil
}

func (w *world) theClusterWasNotContacted() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.params) != 0 {
		return fmt.Errorf("the cluster was contacted %d times, want never", len(c.params))
	}
	return nil
}

func (w *world) theClusterWasGivenCredentials(user, pass string) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if p.Username != user || p.Password != pass {
		return fmt.Errorf("the cluster was given username %q and password %q, want %q and %q", p.Username, p.Password, user, pass)
	}
	return nil
}

func (w *world) theClusterWasGivenNoCredentials() error {
	return w.theClusterWasGivenCredentials("", "")
}

func (w *world) theClusterWasGivenKeyspace(ks string) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if p.Keyspace != ks {
		return fmt.Errorf("the cluster was given keyspace %q, want %q", p.Keyspace, ks)
	}
	return nil
}

func (w *world) theClusterWasGivenDefaultConsistency(level string) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if p.Consistency != level {
		return fmt.Errorf("the default consistency is %q, want %q", p.Consistency, level)
	}
	return nil
}

func (w *world) theClusterWasAskedForTLS(verification string) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if !p.SSL.Enabled {
		return errors.New("TLS was not requested")
	}
	if (verification != "") != p.SSL.HostVerification {
		return fmt.Errorf("host verification is %v, want %v", p.SSL.HostVerification, verification != "")
	}
	return nil
}

func (w *world) theClusterWasNotAskedForTLS() error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(p.SSL, cqlai.SSLParams{}) {
		return errors.New("TLS settings reached the cluster although TLS is off")
	}
	return nil
}

func (w *world) theClusterWasGivenFile(file, label string) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	var got []byte
	switch file {
	case "CA certificate":
		got = p.SSL.CACert
	case "client certificate":
		got = p.SSL.ClientCert
	case "client key":
		got = p.SSL.ClientKey
	}
	if string(got) != cqPEM(label) {
		return fmt.Errorf("the %s given to the cluster is %q, want the certificate %q", file, got, label)
	}
	return nil
}

func (w *world) theKeychainWasNotRead() error {
	if w.cq.keychain == nil {
		return errors.New("no keychain is wired in this scenario")
	}
	if calls := w.cq.keychain.Calls(); len(calls) != 0 {
		return fmt.Errorf("the keychain was read %d times, want never", len(calls))
	}
	return nil
}

// nSessionsAreOpen compares with the cluster's count. A session closed while
// a call was running is closed by that call as soon as the driver returns,
// which may be just after the call's error reached the caller, so a count
// that is too high is given a short, bounded time to come down. A count that
// is too low, or one that does not come down, fails.
func (w *world) nSessionsAreOpen(n int) error {
	got := w.cqc().openSessions()
	for deadline := time.Now().Add(3 * time.Second); got > n && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		got = w.cqc().openSessions()
	}
	if got != n {
		return fmt.Errorf("%d sessions are open at the cluster, want %d", got, n)
	}
	return nil
}

func (w *world) theLateSessionIsClosed() error {
	select {
	case <-w.cqc().closedC:
		return nil
	case <-time.After(cqlWait):
		return errors.New("the session that arrived after the caller gave up was not closed")
	}
}

func (w *world) theConnectionTestReports(version, dcs string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	r := w.cq.connTest
	if r.Version != version || r.Datacenter != strings.Split(dcs, ",")[0] || strings.Join(r.Datacenters, ",") != dcs {
		return fmt.Errorf("the test reported version %q, data centers %v, want %q and %q", r.Version, r.Datacenters, version, dcs)
	}
	return nil
}

// ---- Then: status ----

func (w *world) theSessionIs(state string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if w.cq.status.State != state {
		return fmt.Errorf("the session is %q, want %q", w.cq.status.State, state)
	}
	return nil
}

func (w *world) theSessionReportsVersion(v string) error {
	if w.cq.status.Version != v {
		return fmt.Errorf("the session reports version %q, want %q", w.cq.status.Version, v)
	}
	return nil
}

func (w *world) theCancelReports(what string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if running := what == "a statement was running"; w.cq.wasRunning != running {
		return fmt.Errorf("the cancel call reported running=%v, want %v", w.cq.wasRunning, running)
	}
	return nil
}

// ---- Then: results ----

func (w *world) iReceiveRows(n int) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if w.cq.res.Error != nil {
		return fmt.Errorf("the result carries a statement error: %+v", w.cq.res.Error)
	}
	if got := len(w.cq.res.Rows); got != n {
		return fmt.Errorf("received %d rows, want %d", got, n)
	}
	return nil
}

func (w *world) aCursorIsReturned() error {
	if w.cq.res.Cursor == "" {
		return errors.New("no cursor was returned although more rows exist")
	}
	return nil
}

func (w *world) noCursorIsReturned() error {
	if w.cq.res.Cursor != "" {
		return errors.New("a cursor was returned although there are no more rows")
	}
	return nil
}

func (w *world) iHaveReceivedInTotal(n int) error {
	rows := w.cq.total
	if len(rows) != n {
		return fmt.Errorf("received %d rows in total, want %d", len(rows), n)
	}
	for i, r := range rows {
		if len(r) == 0 || r[0] != i {
			return fmt.Errorf("row %d starts with %v, rows are out of order or repeated", i, r)
		}
	}
	return nil
}

func (w *world) theResultCarriesStatementError(code int, msg string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	e := w.cq.res.Error
	if e == nil {
		return errors.New("the result carries no statement error")
	}
	if e.Code != code || e.Message != msg {
		return fmt.Errorf("the statement error is %d %q, want %d %q", e.Code, e.Message, code, msg)
	}
	return nil
}

func (w *world) theStatementErrorIsText(n int) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	e := w.cq.res.Error
	if e == nil {
		return errors.New("the result carries no statement error")
	}
	if len(e.Message) != n {
		return fmt.Errorf("the statement error message has %d bytes, want %d", len(e.Message), n)
	}
	if !json.Valid([]byte(strconv.Quote(e.Message))) || strings.ContainsRune(e.Message, '�') {
		return errors.New("the statement error message is not valid text")
	}
	return nil
}

func (w *world) theResultCarriesNoRows() error {
	if len(w.cq.res.Rows) != 0 || len(w.cq.res.Columns) != 0 {
		return fmt.Errorf("the result carries %d rows and %d columns, want none", len(w.cq.res.Rows), len(w.cq.res.Columns))
	}
	return nil
}

func (w *world) theResultCarriesWarnings(n, size int) error {
	ws := w.cq.res.Warnings
	if len(ws) != n {
		return fmt.Errorf("the result carries %d warnings, want %d", len(ws), n)
	}
	for _, x := range ws {
		if len(x) != size {
			return fmt.Errorf("a warning has %d bytes, want %d", len(x), size)
		}
	}
	return nil
}

func (w *world) theClusterRanAtConsistency(level string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) == 0 {
		return errors.New("the cluster ran no statement")
	}
	if got := c.requests[len(c.requests)-1].Consistency; got != level {
		return fmt.Errorf("the statement ran at consistency %q, want %q", got, level)
	}
	return nil
}

func (w *world) theClusterTracedTheStatement() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.traced {
		return errors.New("the cluster was not asked to trace the statement")
	}
	return nil
}

// ---- Then: metadata ----

func (w *world) iReceiveKeyspaces(t *godog.Table) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	var want, got []string
	for _, r := range t.Rows[1:] {
		want = append(want, r.Cells[0].Value+"/"+r.Cells[1].Value)
	}
	for _, k := range w.cq.keyspaces {
		got = append(got, k.Name+"/"+map[bool]string{true: "yes", false: "no"}[k.Virtual])
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("received keyspaces %v, want %v", got, want)
	}
	return nil
}

func (w *world) iReceiveTables(t *godog.Table) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	var want, got []string
	for _, r := range t.Rows[1:] {
		want = append(want, r.Cells[0].Value+"/"+r.Cells[1].Value)
	}
	for _, k := range w.cq.tables {
		got = append(got, k.Name+"/"+map[bool]string{true: "yes", false: "no"}[k.Virtual])
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("received tables %v, want %v", got, want)
	}
	return nil
}

func (w *world) iReceiveObjects(t *godog.Table) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	want := map[string][]string{}
	for _, r := range t.Rows[1:] {
		want[r.Cells[0].Value] = append(want[r.Cells[0].Value], r.Cells[1].Value)
	}
	if !reflect.DeepEqual(w.cq.objects, want) {
		return fmt.Errorf("received objects %v, want %v", w.cq.objects, want)
	}
	return nil
}

func (w *world) iReceiveEntries(n int) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if w.cq.listLen != n {
		return fmt.Errorf("received %d entries, want %d", w.cq.listLen, n)
	}
	return nil
}

func (w *world) theDescriptionHasKeys(part, clustering string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	d := w.cq.detail
	if strings.Join(d.PartitionKeys, ",") != part || strings.Join(d.ClusteringKeys, ",") != clustering {
		return fmt.Errorf("partition keys %v and clustering keys %v, want %q and %q", d.PartitionKeys, d.ClusteringKeys, part, clustering)
	}
	return nil
}

func (w *world) iReceiveTheDDL(text string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if w.cq.ddl != text {
		return fmt.Errorf("received the DDL %q, want %q", w.cq.ddl, text)
	}
	return nil
}

func (w *world) iReceiveATraceWith(step string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	for _, r := range w.cq.trace.Rows {
		if len(r) > 0 && r[0] == step {
			return nil
		}
	}
	return fmt.Errorf("the trace %v has no step %q", w.cq.trace.Rows, step)
}

// ---- Then: secrecy ----

func (w *world) nothingReturnedMentions(s string) error {
	if len(w.cq.seen) == 0 {
		return errors.New("nothing was returned to the web view, so the check proves nothing")
	}
	for _, t := range w.cq.seen {
		if strings.Contains(t, s) {
			return fmt.Errorf("what the web view received mentions %q: %s", s, t)
		}
	}
	return nil
}

func (w *world) cqLogNeverMentions(s string) error {
	if w.cq.log == nil {
		return errors.New("no session log is kept in this scenario")
	}
	if t := w.cq.log.text(); strings.Contains(t, s) {
		return fmt.Errorf("the session log mentions %q: %s", s, t)
	}
	return nil
}

func (w *world) cqLogHasEntries() error {
	if w.cq.log == nil || w.cq.log.text() == "" {
		return errors.New("the session log is empty, so the check proves nothing")
	}
	return nil
}

// ---- Then: bound surface ----

func (w *world) theServiceIsCalledOnlyThrough(t *godog.Table) error {
	var want []string
	for _, r := range t.Rows {
		want = append(want, r.Cells[0].Value)
	}
	slices.Sort(want)
	typ := reflect.TypeOf(&cqlai.Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	return nil
}

func (w *world) everyMethodTakesContextAndReturnsError() error {
	ctxT := reflect.TypeOf((*context.Context)(nil)).Elem()
	errT := reflect.TypeOf((*error)(nil)).Elem()
	typ := reflect.TypeOf(&cqlai.Service{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		if m.Type.NumIn() < 2 || m.Type.In(1) != ctxT {
			return fmt.Errorf("%s does not take a context first", m.Name)
		}
		if n := m.Type.NumOut(); n == 0 || m.Type.Out(n-1) != errT {
			return fmt.Errorf("%s does not end with an error", m.Name)
		}
	}
	return nil
}

func (w *world) theBoundServiceEmbedsNothing() error {
	typ := reflect.TypeOf(cqlai.Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", typ.Field(i).Type)
		}
	}
	return nil
}

func registerCQL(sc *godog.ScenarioContext, w *world) {
	// the cluster
	sc.Step(`^a cluster that accepts connections$`, w.aClusterThatAcceptsConnections)
	sc.Step(`^the cluster runs Cassandra version "([^"]*)"$`, w.theClusterRunsVersion)
	sc.Step(`^the cluster fails to open sessions with (an? [a-z ]+ error)( mentioning the host and the password)?$`, w.theClusterFailsToOpenWith)
	sc.Step(`^the cluster holds new connections until they are released$`, w.theClusterHoldsNewConnections)
	sc.Step(`^the held connections are released$`, w.theHeldConnectionIsReleased)
	sc.Step(`^the user's environment holds Cassandra credentials$`, w.theEnvironmentHoldsCredentials)
	sc.Step(`^the statement "([^"]*)" returns (\d+) rows$`, w.theStatementReturnsRows)
	sc.Step(`^the statement "([^"]*)" returns (\d+) rows of (\d+) bytes of text each$`, w.theStatementReturnsRowsOfWidth)
	sc.Step(`^the statement "([^"]*)" returns all its rows whatever the page size$`, w.theStatementIgnoresPageSize)
	sc.Step(`^the statement "([^"]*)" never finishes until released$`, w.theStatementNeverFinishes)
	sc.Step(`^the statement "([^"]*)" is refused with code (\d+) and the message "([^"]*)"$`, w.theStatementIsRefused)
	sc.Step(`^the statement "([^"]*)" is refused with code (\d+) and a message of (\d+) "([^"]*)" characters$`, w.theStatementIsRefusedWithLongMessage)
	sc.Step(`^the statement "([^"]*)" returns a row holding NaN$`, w.theStatementReturnsNaN)
	sc.Step(`^the cluster adds (\d+) warnings of (\d+) bytes to every page$`, w.theClusterAddsWarnings)
	sc.Step(`^the cluster loses the connection on the next page request$`, w.theClusterLosesTheConnectionOnNextPage)
	sc.Step(`^the cluster refuses the next page request with code (\d+) and the message "([^"]*)"$`, w.theClusterRefusesNextPage)
	sc.Step(`^the cluster has these keyspaces:$`, w.theClusterHasKeyspaces)
	sc.Step(`^the cluster has (\d+) keyspaces$`, w.theClusterHasNKeyspaces)
	sc.Step(`^the keyspace "([^"]*)" has these tables:$`, w.theKeyspaceHasTables)
	sc.Step(`^the keyspace "([^"]*)" holds these objects:$`, w.theKeyspaceHoldsObjects)
	sc.Step(`^the table "([^"]*)" of keyspace "([^"]*)" has these columns:$`, w.theTableHasColumns)
	sc.Step(`^the cluster never answers metadata requests$`, w.theClusterNeverAnswersMetadata)
	sc.Step(`^the cluster cannot reconnect when the keyspace changes$`, w.theClusterCannotReconnect)
	sc.Step(`^the cluster refuses the keyspace change with code (\d+) and the message "([^"]*)"$`, w.theClusterRefusesKeyspaceChange)

	// the application
	sc.Step(`^no call may take longer than (\d+) milliseconds$`, func(n int) error {
		return w.limit(func(l *cqlai.Limits) { l.MaxTimeout = ms(n) })
	})
	sc.Step(`^statements may take at most (\d+) milliseconds by default$`, func(n int) error {
		return w.limit(func(l *cqlai.Limits) { l.ExecTimeout = ms(n) })
	})
	sc.Step(`^metadata requests may take at most (\d+) milliseconds$`, func(n int) error {
		return w.limit(func(l *cqlai.Limits) { l.MetadataTimeout = ms(n) })
	})
	sc.Step(`^a page may hold at most (\d+) rows$`, func(n int) error {
		return w.limit(func(l *cqlai.Limits) { l.MaxPageRows = n })
	})
	sc.Step(`^a page may hold at most (\d+) bytes of rows$`, func(n int) error {
		return w.limit(func(l *cqlai.Limits) { l.MaxResultBytes = n })
	})
	sc.Step(`^a metadata list may hold at most (\d+) entries$`, func(n int) error {
		return w.limit(func(l *cqlai.Limits) { l.MaxListItems = n })
	})
	sc.Step(`^the application can resolve SSH tunnels$`, w.theApplicationResolvesTunnels)
	sc.Step(`^the SSH tunnel "([^"]*)" is open on local port (\d+)$`, w.theTunnelIsOpen)
	sc.Step(`^the SSH tunnel "([^"]*)" is not open$`, w.theTunnelIsNotOpen)
	sc.Step(`^the application can read saved connection secrets$`, w.theApplicationReadsSavedSecrets)
	sc.Step(`^the keychain holds secrets for connection "([^"]*)" with username "([^"]*)" and password "([^"]*)"$`, w.theKeychainHoldsSecrets)
	sc.Step(`^the keychain holds saved secrets described as "([^"]*)" for connection "([^"]*)"$`, w.theKeychainHoldsDescribed)
	sc.Step(`^the keychain fails with the message "([^"]*)"$`, w.theKeychainFails)
	sc.Step(`^the application can redeem certificate grants$`, w.theApplicationRedeemsGrants)
	sc.Step(`^the grant "([^"]*)" holds the certificate "([^"]*)"$`, w.theGrantHolds)
	sc.Step(`^the grant "([^"]*)" holds text that is not a certificate$`, w.theGrantHoldsNonPEM)
	sc.Step(`^the application keeps a session log$`, w.theApplicationKeepsALog)
	sc.Step(`^the application uses the default driver$`, w.theApplicationUsesTheDefaultDriver)
	sc.Step(`^the web view call is already cancelled$`, w.theContextIsCancelled)

	// the request
	sc.Step(`^a connection request for host "([^"]*)"$`, w.aRequestForHost)
	sc.Step(`^a connection request for a host described as "([^"]*)"$`, w.aRequestForHostDescribed)
	sc.Step(`^a connection request that names only the tunnel "([^"]*)"$`, w.aRequestNamingOnlyTunnel)
	sc.Step(`^the request uses port (-?\d+)$`, func(n int) error { return w.req(func(r *cqlai.ConnectRequest) { r.Port = n }) })
	sc.Step(`^the request has the username "([^"]*)" and the password "([^"]*)"$`, func(u, p string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.Username, r.Password = u, p })
	})
	sc.Step(`^the request has the username "([^"]*)"$`, func(u string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.Username = u })
	})
	sc.Step(`^the request has a username described as "([^"]*)"$`, func(d string) error {
		s, err := cqSecretOf(d)
		if err != nil {
			return err
		}
		return w.req(func(r *cqlai.ConnectRequest) { r.Username = s })
	})
	sc.Step(`^the request has a password described as "([^"]*)"$`, func(d string) error {
		s, err := cqSecretOf(d)
		if err != nil {
			return err
		}
		return w.req(func(r *cqlai.ConnectRequest) { r.Password = s })
	})
	sc.Step(`^the request has the keyspace "([^"]*)"$`, func(k string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.Keyspace = k })
	})
	sc.Step(`^the request has a keyspace described as "([^"]*)"$`, func(d string) error {
		s, err := cqNameOf(d)
		if err != nil {
			return err
		}
		return w.req(func(r *cqlai.ConnectRequest) { r.Keyspace = s })
	})
	sc.Step(`^the request has the consistency "([^"]*)"$`, func(c string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.Consistency = c })
	})
	sc.Step(`^the request has a connect timeout of (-?\d+) seconds$`, func(n int) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.ConnectTimeoutSeconds = n })
	})
	sc.Step(`^the request has a request timeout of (-?\d+) seconds$`, func(n int) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.RequestTimeoutSeconds = n })
	})
	sc.Step(`^the request names the Vault path "([^"]*)"$`, func(p string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.VaultPath = p })
	})
	sc.Step(`^the request names the saved secrets "([^"]*)"$`, func(id string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.SecretsID = id })
	})
	sc.Step(`^the request names the tunnel "([^"]*)"$`, func(id string) error {
		return w.req(func(r *cqlai.ConnectRequest) { r.TunnelID = id })
	})
	sc.Step(`^the request enables TLS$`, func() error { return w.req(func(r *cqlai.ConnectRequest) { r.SSL.Enabled = true }) })
	sc.Step(`^the request enables TLS with host verification$`, func() error {
		return w.req(func(r *cqlai.ConnectRequest) { r.SSL.Enabled, r.SSL.HostVerification = true, true })
	})
	sc.Step(`^the request holds TLS files but TLS is not enabled$`, func() error {
		return w.req(func(r *cqlai.ConnectRequest) { r.SSL.CACert, r.SSL.ClientCertGrant = cqPEM("ca"), "no-such-grant" })
	})
	sc.Step(`^the request gives the (CA certificate|client certificate|client key) as (the certificate) "([^"]*)"$`, w.theRequestGivesFile)
	sc.Step(`^the request gives the (CA certificate|client certificate|client key) as (the grant) "([^"]*)"$`, w.theRequestGivesFile)
	sc.Step(`^the request gives the (CA certificate|client certificate|client key) as (text that is not a certificate)()$`, w.theRequestGivesFile)
	sc.Step(`^the request gives the (CA certificate|client certificate|client key) as (a certificate larger than the size limit)()$`, w.theRequestGivesFile)
	sc.Step(`^statements are run with page size (-?\d+)$`, func(n int) error { w.cq.ereq.PageSize = n; return nil })
	sc.Step(`^statements are run at the consistency "([^"]*)"$`, func(c string) error { w.cq.ereq.Consistency = c; return nil })
	sc.Step(`^statements are run with a timeout of (-?\d+) seconds$`, func(n int) error { w.cq.ereq.TimeoutSeconds = n; return nil })
	sc.Step(`^statements are run with tracing$`, func() error { w.cq.ereq.Trace = true; return nil })

	// sessions
	sc.Step(`^I connect$`, w.iConnect)
	sc.Step(`^I connect (\d+) sessions$`, w.iConnectN)
	sc.Step(`^I test the connection$`, w.iTestTheConnection)
	sc.Step(`^I switch to session number (\d+)$`, w.iSwitchToSession)
	sc.Step(`^I refer to a session that does not exist$`, w.iReferToAMissingSession)
	sc.Step(`^I close the session$`, w.iCloseTheSession)
	sc.Step(`^I close all sessions$`, w.iCloseAllSessions)
	sc.Step(`^the application shuts down$`, w.theApplicationShutsDown)
	sc.Step(`^I ask for the status of the session$`, w.iAskForTheStatus)
	sc.Step(`^I cancel the running statement$`, w.iCancelTheRunningStatement)
	sc.Step(`^I wait for the session to become idle$`, w.iWaitForIdle)
	sc.Step(`^I call "([^"]*)" on the session$`, w.iCall)

	// statements
	sc.Step(`^I execute "([^"]*)"$`, w.iExecute)
	sc.Step(`^I execute "([^"]*)" (\d+) times$`, w.iExecuteTimes)
	sc.Step(`^I execute a statement described as "([^"]*)"$`, w.iExecuteDescribed)
	sc.Step(`^I fetch the next page$`, w.iFetchTheNextPage)
	sc.Step(`^I fetch the next page with a timeout of (-?\d+) seconds$`, w.iFetchTheNextPageWithTimeout)
	sc.Step(`^I fetch the page after cursor number (\d+)$`, w.iFetchAfterCursorNumber)
	sc.Step(`^I fetch the page after the cursor "([^"]*)"$`, w.iFetchAfterCursor)
	sc.Step(`^I fetch every remaining page$`, w.iFetchEveryRemainingPage)
	sc.Step(`^I start executing "([^"]*)" and wait until the cluster is working on it$`, w.iStartExecutingAndWait)
	sc.Step(`^I release the running statement$`, w.iReleaseTheRunningStatement)
	sc.Step(`^the running statement ends with (an? [a-z ]+ error)$`, w.theRunningStatementEndsWith)
	sc.Step(`^the running statement completes with (\d+) rows$`, w.theRunningStatementCompletes)

	// metadata
	sc.Step(`^I list the keyspaces$`, w.iListKeyspaces)
	sc.Step(`^I list the tables of keyspace "([^"]*)"$`, w.iListTables)
	sc.Step(`^I list the other objects of keyspace "([^"]*)"$`, w.iListObjects)
	sc.Step(`^I describe the table "([^"]*)" of keyspace "([^"]*)"$`, w.iDescribeTable)
	sc.Step(`^I ask for the DDL of kind "([^"]*)" for keyspace "([^"]*)" and name "([^"]*)"$`, w.iAskForDDL)
	sc.Step(`^I ask for the trace$`, w.iAskForTheTrace)
	sc.Step(`^I switch the session to keyspace "([^"]*)"$`, w.iSwitchKeyspace)
	sc.Step(`^I switch the session to a keyspace described as "([^"]*)"$`, w.iSwitchKeyspaceDescribed)

	// expectations
	sc.Step(`^I receive a session identifier and the server version "([^"]*)"$`, w.iReceiveASession)
	sc.Step(`^the cluster was contacted at host "([^"]*)" on port (\d+)$`, w.theClusterWasContactedAt)
	sc.Step(`^the cluster was given the connect timeout (\d+) seconds and the request timeout (\d+) seconds$`, w.theClusterWasGivenTimeouts)
	sc.Step(`^the cluster was not contacted$`, w.theClusterWasNotContacted)
	sc.Step(`^the cluster was given the username "([^"]*)" and the password "([^"]*)"$`, w.theClusterWasGivenCredentials)
	sc.Step(`^the cluster was given no credentials$`, w.theClusterWasGivenNoCredentials)
	sc.Step(`^the cluster was given the keyspace "([^"]*)"$`, w.theClusterWasGivenKeyspace)
	sc.Step(`^the cluster was given the default consistency "([^"]*)"$`, w.theClusterWasGivenDefaultConsistency)
	sc.Step(`^the cluster was asked to use TLS( with host verification)?$`, w.theClusterWasAskedForTLS)
	sc.Step(`^the cluster was not asked to use TLS$`, w.theClusterWasNotAskedForTLS)
	sc.Step(`^the cluster was given the (CA certificate|client certificate|client key) "([^"]*)"$`, w.theClusterWasGivenFile)
	sc.Step(`^the keychain was not read$`, w.theKeychainWasNotRead)
	sc.Step(`^(\d+) sessions are open at the cluster$`, w.nSessionsAreOpen)
	sc.Step(`^the late session is closed$`, w.theLateSessionIsClosed)
	sc.Step(`^the connection test reports version "([^"]*)" and the data centers "([^"]*)"$`, w.theConnectionTestReports)
	sc.Step(`^the session is (idle|busy)$`, w.theSessionIs)
	sc.Step(`^the session reports the server version "([^"]*)"$`, w.theSessionReportsVersion)
	sc.Step(`^the cancel call reports that (a statement was running|nothing was running)$`, w.theCancelReports)
	sc.Step(`^I receive (\d+) rows$`, w.iReceiveRows)
	sc.Step(`^a cursor for the next page is returned$`, w.aCursorIsReturned)
	sc.Step(`^no cursor is returned$`, w.noCursorIsReturned)
	sc.Step(`^I have received (\d+) rows in total, numbered from 0 without gaps or repeats$`, w.iHaveReceivedInTotal)
	sc.Step(`^the result carries the statement error code (\d+) and the message "([^"]*)"$`, w.theResultCarriesStatementError)
	sc.Step(`^the statement error message is valid text of exactly (\d+) bytes$`, w.theStatementErrorIsText)
	sc.Step(`^the result carries no rows$`, w.theResultCarriesNoRows)
	sc.Step(`^the result carries (\d+) warnings of (\d+) bytes each$`, w.theResultCarriesWarnings)
	sc.Step(`^the cluster ran the statement at the consistency "([^"]*)"$`, w.theClusterRanAtConsistency)
	sc.Step(`^the cluster traced the statement$`, w.theClusterTracedTheStatement)
	sc.Step(`^I receive these keyspaces:$`, w.iReceiveKeyspaces)
	sc.Step(`^I receive these tables:$`, w.iReceiveTables)
	sc.Step(`^I receive these objects:$`, w.iReceiveObjects)
	sc.Step(`^I receive (\d+) entries$`, w.iReceiveEntries)
	sc.Step(`^the table description lists the partition keys "([^"]*)" and the clustering keys "([^"]*)"$`, w.theDescriptionHasKeys)
	sc.Step(`^I receive the DDL "([^"]*)"$`, w.iReceiveTheDDL)
	sc.Step(`^I receive a trace with the step "([^"]*)"$`, w.iReceiveATraceWith)
	sc.Step(`^nothing returned to the web view mentions "([^"]*)"$`, w.nothingReturnedMentions)
	sc.Step(`^the session log never mentions "([^"]*)"$`, w.cqLogNeverMentions)
	sc.Step(`^the session log has entries$`, w.cqLogHasEntries)
	sc.Step(`^the cqlai service can be called from the web view only through these methods:$`, w.theServiceIsCalledOnlyThrough)
	sc.Step(`^every method of the cqlai service takes a context first and ends with an error$`, w.everyMethodTakesContextAndReturnsError)
	sc.Step(`^the bound cqlai service embeds nothing$`, w.theBoundServiceEmbedsNothing)
}
