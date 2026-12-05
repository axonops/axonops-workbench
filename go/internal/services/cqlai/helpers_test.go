package cqlai

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testPass = "s3cr3t-Passw0rd!"
	testHost = "db-10-1-2-3.internal.example"
)

// fakeSession is a Session whose behaviour each test sets.
type fakeSession struct {
	version string

	query     func(ctx context.Context, req PageRequest) (Page, error)
	keyspaces func(ctx context.Context) ([]KeyspaceInfo, error)
	tables    func(ctx context.Context, ks string) ([]TableSummary, error)
	objects   func(ctx context.Context, ks string) (map[string][]string, error)
	table     func(ctx context.Context, ks, t string) (TableDetail, error)
	ddl       func(ctx context.Context, kind, ks, name string) (string, error)
	trace     func(ctx context.Context) (Trace, error)
	qtrace    func(ctx context.Context, id string) (QueryTrace, error)
	info      func(ctx context.Context) (Info, error)
	use       func(ctx context.Context, ks string) error

	closed   atomic.Int32
	inflight atomic.Int32
	overlap  atomic.Bool // set when two calls ran at once

	// handle stands for the driver's inner session, which a keyspace switch
	// replaces without synchronisation, as cqlai's does: Close reading it
	// while Use writes it is a data race the race detector reports.
	handle          *int
	closeDuringCall atomic.Bool // Close ran while a call was in flight
}

func (f *fakeSession) enter() func() {
	if f.inflight.Add(1) > 1 {
		f.overlap.Store(true)
	}
	return func() { f.inflight.Add(-1) }
}

func (f *fakeSession) Query(ctx context.Context, req PageRequest) (Page, error) {
	defer f.enter()()
	if f.query != nil {
		return f.query(ctx, req)
	}
	return Page{}, nil
}

func (f *fakeSession) Keyspaces(ctx context.Context) ([]KeyspaceInfo, error) {
	defer f.enter()()
	if f.keyspaces != nil {
		return f.keyspaces(ctx)
	}
	return nil, nil
}

func (f *fakeSession) Tables(ctx context.Context, ks string) ([]TableSummary, error) {
	defer f.enter()()
	if f.tables != nil {
		return f.tables(ctx, ks)
	}
	return nil, nil
}

func (f *fakeSession) Objects(ctx context.Context, ks string) (map[string][]string, error) {
	defer f.enter()()
	if f.objects != nil {
		return f.objects(ctx, ks)
	}
	return nil, nil
}

func (f *fakeSession) Table(ctx context.Context, ks, t string) (TableDetail, error) {
	defer f.enter()()
	if f.table != nil {
		return f.table(ctx, ks, t)
	}
	return TableDetail{}, nil
}

func (f *fakeSession) DDL(ctx context.Context, kind, ks, name string) (string, error) {
	defer f.enter()()
	if f.ddl != nil {
		return f.ddl(ctx, kind, ks, name)
	}
	return "", nil
}

func (f *fakeSession) Trace(ctx context.Context) (Trace, error) {
	defer f.enter()()
	if f.trace != nil {
		return f.trace(ctx)
	}
	return Trace{}, ErrNoTrace
}

func (f *fakeSession) QueryTrace(ctx context.Context, id string) (QueryTrace, error) {
	defer f.enter()()
	if f.qtrace != nil {
		return f.qtrace(ctx, id)
	}
	return QueryTrace{}, ErrNoTrace
}

func (f *fakeSession) Info(ctx context.Context) (Info, error) {
	defer f.enter()()
	if f.info != nil {
		return f.info(ctx)
	}
	return Info{Version: f.version, Datacenter: "dc1", Datacenters: []string{"dc1", "dc2"}}, nil
}

func (f *fakeSession) Use(ctx context.Context, ks string) error {
	defer f.enter()()
	if f.use != nil {
		return f.use(ctx, ks)
	}
	return nil
}

func (f *fakeSession) Version() string { return f.version }
func (f *fakeSession) Close() {
	if f.inflight.Load() > 0 {
		f.closeDuringCall.Store(true)
	}
	_ = f.handle
	f.closed.Add(1)
}

// fakeDriver hands out fakeSessions.
type fakeDriver struct {
	open func(ctx context.Context, p ConnectParams) (Session, error)

	mu       sync.Mutex
	params   []ConnectParams
	sessions []*fakeSession
}

func (d *fakeDriver) Open(ctx context.Context, p ConnectParams) (Session, error) {
	d.mu.Lock()
	d.params = append(d.params, p)
	d.mu.Unlock()
	if d.open != nil {
		return d.open(ctx, p)
	}
	return d.add(&fakeSession{version: "5.0.4"}), nil
}

func (d *fakeDriver) add(s *fakeSession) *fakeSession {
	d.mu.Lock()
	d.sessions = append(d.sessions, s)
	d.mu.Unlock()
	return s
}

func (d *fakeDriver) lastParams(t *testing.T) ConnectParams {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.params) == 0 {
		t.Fatal("driver not called")
	}
	return d.params[len(d.params)-1]
}

func (d *fakeDriver) session(i int) *fakeSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions[i]
}

type fakeTunnels map[string]int

func (f fakeTunnels) LocalPort(_ context.Context, id string) (int, error) {
	if p, ok := f[id]; ok {
		return p, nil
	}
	return 0, errors.New("no tunnel")
}

type fakeSecrets struct {
	mu      sync.Mutex
	entries map[string]string
	asked   []string
}

func (f *fakeSecrets) Get(_ context.Context, service, account string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, service+"/"+account)
	if v, ok := f.entries[account]; ok && service == "AxonOpsWorkbenchClustersSecrets" {
		return v, nil
	}
	return "", errors.New("not found " + account + " " + testPass)
}

type fakeGrants map[string]string

func (f fakeGrants) ReadGrant(_ context.Context, token string) ([]byte, error) {
	if v, ok := f[token]; ok {
		return []byte(v), nil
	}
	return nil, errors.New("bad grant")
}

type memLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *memLog) AddLog(_ context.Context, typ, msg string) error {
	l.mu.Lock()
	l.lines = append(l.lines, typ+": "+msg)
	l.mu.Unlock()
	return nil
}

func (l *memLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func okReq() ConnectRequest {
	return ConnectRequest{Host: testHost, Username: "cassandra", Password: testPass}
}

func newTestManager(t *testing.T, drv Driver, opts ...Option) *Manager {
	t.Helper()
	m := NewManager(drv, opts...)
	t.Cleanup(m.Shutdown)
	return m
}

// connect opens a session on a default fake and returns its ID and fake.
func connect(t *testing.T, m *Manager, d *fakeDriver) (string, *fakeSession) {
	t.Helper()
	r, err := m.Connect(context.Background(), okReq())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return r.ID, d.sessions[len(d.sessions)-1]
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// blocker is a query that signals it started and waits for ctx or release.
type blocker struct {
	started chan struct{}
	release chan struct{}
}

func newBlocker() *blocker {
	return &blocker{started: make(chan struct{}, 8), release: make(chan struct{})}
}

func (b *blocker) query(ctx context.Context, _ PageRequest) (Page, error) {
	b.started <- struct{}{}
	select {
	case <-ctx.Done():
		return Page{}, ctx.Err()
	case <-b.release:
		return Page{}, nil
	}
}

// deaf is a query that ignores ctx, as cqlai's metadata calls do.
func (b *blocker) deaf(_ context.Context, _ PageRequest) (Page, error) {
	b.started <- struct{}{}
	<-b.release
	return Page{}, nil
}
