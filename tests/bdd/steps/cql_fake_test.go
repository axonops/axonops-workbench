//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
)

// cqlCluster stands in for Cassandra and for the cqlai driver: it is the
// cqlai.Driver the Manager is built on, and every session it opens answers
// from the script the scenario gave it. Only the exported seams of the
// package are used (cqlai.NewManager takes a Driver).
type cqlCluster struct {
	mu sync.Mutex

	version string
	scripts map[string]*cqlScript

	requests []cqlai.PageRequest
	// traceReads are the trace sessions the cluster was asked for.
	traceReads []string
	traced     bool

	// onQuery, when set, answers a statement before the scripts do (the COPY
	// scenarios serve a table's rows from it).
	onQuery func(req cqlai.PageRequest) (cqlai.Page, bool)

	failPage   error                 // returned once to the next page request that resumes a cursor
	refusePage *cqlai.StatementError // same, as a statement error

	warnCount, warnBytes int

	keyspaces []cqlai.KeyspaceInfo
	tables    map[string][]cqlai.TableSummary
	objects   map[string]map[string][]string
	columns   map[string][]cqlai.ColumnInfo
	blockMeta bool
	useErr    error
	uses      []string
	// clusterName and partitioner answer the read of system.local that the
	// schema tree starts with; metaErr fails every metadata read.
	clusterName string
	partitioner string
	metaErr     error

	// What the object reads answer: the views, indexes, types, functions and
	// aggregates, the roles and the placement of the nodes; objectsErr and
	// rolesErr fail the reads of the first and the second.
	objs       cqlai.SchemaObjects
	roles      []cqlai.RoleMeta
	nodes      []cqlai.NodeMeta
	objectsErr error
	rolesErr   error

	// model answers the questions of the AI query mode.
	model *cqlModel

	// ambient mimics cqlai reading credentials from the user's environment:
	// the driver then refuses a connection without complete explicit ones.
	ambient bool
	openErr error
	// openGate holds Open until it is closed; Open then ignores its context,
	// as cqlai's constructor does.
	openGate    chan struct{}
	openStarted chan struct{}

	params []cqlai.ConnectParams
	opened int
	closed int

	started chan struct{} // a blocked statement started
	release chan struct{} // closed to let blocked statements finish
	closedC chan struct{} // one value per closed session

	releaseOnce, gateOnce sync.Once
}

// cqlScript is how the cluster answers one statement.
type cqlScript struct {
	rows       int
	width      int // bytes of text of each row; 0 gives short row names
	ignorePage bool
	block      bool
	stmtErr    *cqlai.StatementError
	values     [][]any
}

func newCQLCluster() *cqlCluster {
	return &cqlCluster{
		version:     "5.0.4",
		scripts:     map[string]*cqlScript{},
		tables:      map[string][]cqlai.TableSummary{},
		objects:     map[string]map[string][]string{},
		columns:     map[string][]cqlai.ColumnInfo{},
		started:     make(chan struct{}, 16),
		release:     make(chan struct{}),
		closedC:     make(chan struct{}, 64),
		openStarted: make(chan struct{}, 4),
	}
}

func (c *cqlCluster) releaseStatements() { c.releaseOnce.Do(func() { close(c.release) }) }

func (c *cqlCluster) openOpenGate() {
	c.mu.Lock()
	g := c.openGate
	c.mu.Unlock()
	if g != nil {
		c.gateOnce.Do(func() { close(g) })
	}
}

func (c *cqlCluster) script(stmt string) *cqlScript {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.scripts[stmt]
	if s == nil {
		s = &cqlScript{}
		c.scripts[stmt] = s
	}
	return s
}

// Open implements cqlai.Driver.
func (c *cqlCluster) Open(_ context.Context, p cqlai.ConnectParams) (cqlai.Session, error) {
	c.mu.Lock()
	c.params = append(c.params, p)
	gate, err, ambient, version := c.openGate, c.openErr, c.ambient, c.version
	c.mu.Unlock()
	if gate != nil {
		select {
		case c.openStarted <- struct{}{}:
		default:
		}
		<-gate
	}
	if ambient && (p.Username == "" || p.Password == "") {
		return nil, cqlai.ErrAmbientConfig
	}
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.opened++
	c.mu.Unlock()
	return &cqlSession{c: c, version: version, params: p}, nil
}

func (c *cqlCluster) lastParams() (cqlai.ConnectParams, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.params) == 0 {
		return cqlai.ConnectParams{}, false
	}
	return c.params[len(c.params)-1], true
}

func (c *cqlCluster) openSessions() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opened - c.closed
}

type cqlSession struct {
	c       *cqlCluster
	version string
	// params are what the session was opened with.
	params cqlai.ConnectParams
}

func (s *cqlSession) Version() string { return s.version }

func (s *cqlSession) Close() {
	s.c.mu.Lock()
	s.c.closed++
	s.c.mu.Unlock()
	select {
	case s.c.closedC <- struct{}{}:
	default:
	}
}

func (s *cqlSession) Query(ctx context.Context, req cqlai.PageRequest) (cqlai.Page, error) {
	c := s.c
	c.mu.Lock()
	c.requests = append(c.requests, req)
	sc := c.scripts[req.Statement]
	if req.Trace {
		c.traced = true
	}
	var failPage error
	var refuse *cqlai.StatementError
	if len(req.PageState) > 0 {
		failPage, c.failPage = c.failPage, nil
		refuse, c.refusePage = c.refusePage, nil
	}
	warnN, warnB := c.warnCount, c.warnBytes
	hook := c.onQuery
	c.mu.Unlock()
	if hook != nil {
		if page, ok := hook(req); ok {
			return page, nil
		}
	}

	if sc != nil && sc.block {
		c.started <- struct{}{}
		select {
		case <-ctx.Done():
			return cqlai.Page{}, ctx.Err()
		case <-c.release:
		}
	}
	if failPage != nil {
		return cqlai.Page{}, failPage
	}
	if refuse != nil {
		return cqlai.Page{}, refuse
	}
	if sc != nil && sc.stmtErr != nil {
		return cqlai.Page{}, sc.stmtErr
	}

	if req.Statement == "SELECT cluster_name, partitioner FROM system.local" {
		c.mu.Lock()
		name, part, merr := c.clusterName, c.partitioner, c.metaErr
		c.mu.Unlock()
		if merr != nil {
			return cqlai.Page{}, merr
		}
		return cqlai.Page{Columns: []cqlai.Column{{Name: "cluster_name", Type: "text"}, {Name: "partitioner", Type: "text"}}, Rows: [][]any{{name, part}}}, nil
	}

	p := cqlai.Page{Keyspace: "shop"}
	if req.Trace {
		p.TraceID = traceSessionOK
	}
	for i := 0; i < warnN; i++ {
		p.Warnings = append(p.Warnings, strings.Repeat("w", warnB))
	}
	if sc == nil {
		return p, nil
	}
	if sc.values != nil {
		p.Columns = []cqlai.Column{{Name: "v", Type: "double"}}
		p.Rows = sc.values
		return p, nil
	}
	p.Columns = []cqlai.Column{{Name: "id", Type: "int"}, {Name: "name", Type: "text"}}
	off := 0
	if st := string(req.PageState); st != "" {
		off, _ = strconv.Atoi(strings.TrimPrefix(st, "page-state:"))
	}
	end := min(off+req.PageSize, sc.rows)
	if sc.ignorePage {
		end = sc.rows
	}
	for i := off; i < end; i++ {
		name := fmt.Sprintf("row-%d", i)
		if sc.width > 0 {
			name = strings.Repeat("x", sc.width)
		}
		p.Rows = append(p.Rows, []any{i, name})
	}
	if end < sc.rows {
		p.PageState = []byte("page-state:" + strconv.Itoa(end))
	}
	return p, nil
}

func (s *cqlSession) meta(ctx context.Context) error {
	s.c.mu.Lock()
	block, merr := s.c.blockMeta, s.c.metaErr
	s.c.mu.Unlock()
	if merr != nil {
		return merr
	}
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (s *cqlSession) Keyspaces(ctx context.Context) ([]cqlai.KeyspaceInfo, error) {
	if err := s.meta(ctx); err != nil {
		return nil, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return append([]cqlai.KeyspaceInfo(nil), s.c.keyspaces...), nil
}

func (s *cqlSession) Tables(ctx context.Context, ks string) ([]cqlai.TableSummary, error) {
	if err := s.meta(ctx); err != nil {
		return nil, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return append([]cqlai.TableSummary(nil), s.c.tables[ks]...), nil
}

func (s *cqlSession) Objects(ctx context.Context, ks string) (map[string][]string, error) {
	if err := s.meta(ctx); err != nil {
		return nil, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	out := map[string][]string{}
	for k, v := range s.c.objects[ks] {
		out[k] = append([]string(nil), v...)
	}
	return out, nil
}

func (s *cqlSession) Table(ctx context.Context, ks, t string) (cqlai.TableDetail, error) {
	if err := s.meta(ctx); err != nil {
		return cqlai.TableDetail{}, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	cols := append([]cqlai.ColumnInfo(nil), s.c.columns[ks+"."+t]...)
	d := cqlai.TableDetail{Keyspace: ks, Name: t, Columns: cols, PartitionKeys: []string{}, ClusteringKeys: []string{}}
	for _, col := range cols {
		switch col.Kind {
		case "partition_key":
			d.PartitionKeys = append(d.PartitionKeys, col.Name)
		case "clustering":
			d.ClusteringKeys = append(d.ClusteringKeys, col.Name)
		}
	}
	return d, nil
}

func (s *cqlSession) DDL(ctx context.Context, kind, ks, name string) (string, error) {
	if err := s.meta(ctx); err != nil {
		return "", err
	}
	return fmt.Sprintf("DDL kind=%s keyspace=%s name=%s", kind, ks, name), nil
}

func (s *cqlSession) Info(ctx context.Context) (cqlai.Info, error) {
	if err := s.meta(ctx); err != nil {
		return cqlai.Info{}, err
	}
	return cqlai.Info{Version: s.version, Datacenter: "dc1", Datacenters: []string{"dc1", "dc2"}}, nil
}

func (s *cqlSession) Use(ctx context.Context, keyspace string) error {
	if err := s.meta(ctx); err != nil {
		return err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	s.c.uses = append(s.c.uses, keyspace)
	return s.c.useErr
}

// The trace sessions the cluster holds, by ID: one with three events, one with
// more than a reply may carry, one whose read fails with an error that names a
// host, one that is written while it is asked for (nothing at the first two
// reads, one event at the next two, then all) and one that the coordinator
// never closes. Any other ID is a trace the cluster does not have.
const (
	traceSessionOK   = "8f1a6b40-0000-11ef-8000-0242ac110002"
	traceSessionBig  = "8f1a6b40-0000-11ef-8000-0242ac110003"
	traceSessionFail = "8f1a6b40-0000-11ef-8000-0242ac110004"
	traceSessionLate = "8f1a6b40-0000-11ef-8000-0242ac110005"
	traceSessionOpen = "8f1a6b40-0000-11ef-8000-0242ac110006"
)

func (s *cqlSession) QueryTrace(ctx context.Context, traceID string) (cqlai.QueryTrace, error) {
	if err := s.meta(ctx); err != nil {
		return cqlai.QueryTrace{}, err
	}
	s.c.mu.Lock()
	s.c.traceReads = append(s.c.traceReads, traceID)
	reads := len(s.c.traceReads)
	s.c.mu.Unlock()
	t := cqlai.QueryTrace{Complete: true, Session: cqlai.TraceSession{
		SessionID: traceID, Coordinator: "10.0.0.1", Duration: 1200, StartedAt: "2026-12-05T10:00:00Z", Request: "Execute CQL3 query",
	}}
	ev := func(i int, activity string, elapsed int64) cqlai.TraceEvent {
		return cqlai.TraceEvent{
			Activity: activity, EventID: fmt.Sprintf("8f1a6b41-0000-11ef-8000-%012d", i), Timestamp: "2026-12-05T10:00:00Z",
			Source: "10.0.0.1", SourceElapsed: elapsed, SourcePort: 7000, Thread: "Native-Transport-Requests-1", SessionID: traceID,
		}
	}
	switch traceID {
	case traceSessionOK:
		t.Events = []cqlai.TraceEvent{ev(1, "Parsing statement", 41), ev(2, "Preparing statement", 120), ev(3, "Read 1 live rows", 310)}
	case traceSessionBig:
		for i := 0; i < 1500; i++ {
			t.Events = append(t.Events, ev(i, "Merging data from memtables", int64(i)))
		}
	case traceSessionLate:
		if reads <= 2 {
			return cqlai.QueryTrace{}, cqlai.ErrNoTrace
		}
		t.Events = []cqlai.TraceEvent{ev(1, "Parsing statement", 41)}
		if t.Complete = reads > 4; t.Complete {
			t.Events = append(t.Events, ev(2, "Read 1 live rows", 310))
		}
	case traceSessionOpen:
		t.Complete = false
		t.Events = []cqlai.TraceEvent{ev(1, "Parsing statement", 41)}
	case traceSessionFail:
		return cqlai.QueryTrace{}, errors.New("read of system_traces on db-secret.internal failed")
	default:
		return cqlai.QueryTrace{}, cqlai.ErrNoTrace
	}
	return t, nil
}

func (s *cqlSession) Trace(ctx context.Context) (cqlai.Trace, error) {
	if err := s.meta(ctx); err != nil {
		return cqlai.Trace{}, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if !s.c.traced {
		return cqlai.Trace{}, cqlai.ErrNoTrace
	}
	return cqlai.Trace{Headers: []string{"activity", "source"}, Rows: [][]string{{"Parsing statement", "node1"}}}, nil
}

// cqlTunnels is the TunnelSource: a tunnel that is not listed is not open.
type cqlTunnels map[string]int

func (t cqlTunnels) LocalPort(_ context.Context, id string) (int, error) {
	if p, ok := t[id]; ok {
		return p, nil
	}
	return 0, fmt.Errorf("tunnel %s is not open", id)
}

// cqlGrants is the GrantReader: it redeems the tokens the scenario issued.
type cqlGrants map[string][]byte

func (g cqlGrants) ReadGrant(_ context.Context, token string) ([]byte, error) {
	if b, ok := g[token]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("no grant %s", token)
}

// cqlLog is the session logger the service writes to.
type cqlLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *cqlLog) AddLog(_ context.Context, typ, msg string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, typ+": "+msg)
	return nil
}

func (l *cqlLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}
