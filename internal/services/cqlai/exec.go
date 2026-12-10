package cqlai

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// ExecuteRequest is one statement.
type ExecuteRequest struct {
	// Statement is a single CQL statement, as the server takes it.
	Statement string `json:"statement"`
	// PageSize is the rows of the first page; 0 takes the default, and it is
	// capped.
	PageSize int `json:"pageSize"`
	// Consistency overrides the session's level for this statement.
	Consistency string `json:"consistency"`
	// Trace asks Cassandra to trace the statement; Trace returns it.
	Trace bool `json:"trace"`
	// TimeoutSeconds bounds the statement; 0 takes the default, and it is
	// capped.
	TimeoutSeconds int `json:"timeoutSeconds"`
}

// ExecuteResult is one page of a statement's result. Either Error is set (the
// server refused the statement) or Columns and Rows are.
type ExecuteResult struct {
	Columns []Column `json:"columns"`
	// Rows hold the values in the order of Columns. Blobs are "0x..." text,
	// UUIDs and times are text, collections are arrays and objects.
	Rows [][]any `json:"rows"`
	// Cursor is set when there are more rows: pass it to NextPage.
	Cursor string `json:"cursor,omitempty"`
	// TraceID is the trace session of the statement when it was run with
	// Trace; QueryTrace reads it.
	TraceID   string          `json:"traceId,omitempty"`
	Warnings  []string        `json:"warnings,omitempty"`
	Keyspace  string          `json:"keyspace,omitempty"`
	ElapsedMs int64           `json:"elapsedMs"`
	Error     *StatementError `json:"error,omitempty"`

	nextState []byte // where the next page starts; never leaves Go
	gen       uint64 // cursor generation the page was read under
}

func (m *Manager) execTimeout(sec int) (time.Duration, error) {
	if sec < 0 {
		return 0, ErrInvalidRequest
	}
	if sec == 0 {
		return m.limits.ExecTimeout, nil
	}
	return min(time.Duration(sec)*time.Second, m.limits.MaxTimeout), nil
}

func (m *Manager) pageSize(n int) (int, error) {
	switch {
	case n < 0:
		return 0, ErrInvalidRequest
	case n == 0:
		return m.limits.DefaultPageRows, nil
	}
	return min(n, m.limits.MaxPageRows), nil
}

func (m *Manager) validStatement(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= m.limits.MaxStatementBytes &&
		utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validLevel(l string) (string, bool) {
	l = strings.ToUpper(strings.TrimSpace(l))
	return l, l == "" || queryLevels[l]
}

// Execute runs one statement and returns its first page. Cancel, Close and
// the timeout stop the server request.
func (m *Manager) Execute(ctx context.Context, id string, req ExecuteRequest) (ExecuteResult, error) {
	level, okL := validLevel(req.Consistency)
	if !m.validStatement(req.Statement) || !okL {
		return ExecuteResult{}, ErrInvalidRequest
	}
	timeout, err := m.execTimeout(req.TimeoutSeconds)
	if err != nil {
		return ExecuteResult{}, err
	}
	size, err := m.pageSize(req.PageSize)
	if err != nil {
		return ExecuteResult{}, err
	}
	ss, err := m.get(id)
	if err != nil {
		return ExecuteResult{}, err
	}
	res, err := m.page(ctx, ss, timeout, PageRequest{
		Statement: req.Statement, Consistency: level, PageSize: size, Trace: req.Trace,
	}, nil)
	if err == nil && res.Error == nil && changesSchema(req.Statement) {
		ss.markSchemaChanged()
	}
	return res, err
}

// NextPage returns the page after the one that gave out cursor. A cursor is
// good once; the result carries the next one.
func (m *Manager) NextPage(ctx context.Context, id, cursorID string, timeoutSeconds int) (ExecuteResult, error) {
	timeout, err := m.execTimeout(timeoutSeconds)
	if err != nil {
		return ExecuteResult{}, err
	}
	if !validRecordID(cursorID) {
		return ExecuteResult{}, ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return ExecuteResult{}, err
	}
	c, ok := ss.takeCursor(cursorID)
	if !ok {
		return ExecuteResult{}, ErrNotFound
	}
	res, err := m.page(ctx, ss, timeout, c.req, &c)
	if err != nil || res.Error != nil {
		// Busy, timed out, canceled, too large or refused: the page was not
		// delivered, so the cursor stays good.
		ss.restoreCursor(cursorID, c)
	}
	return res, err
}

// page reads one page. from is the cursor the page continues, if any; it is
// refused when the session's keyspace changed since the cursor was made.
func (m *Manager) page(ctx context.Context, ss *session, timeout time.Duration, req PageRequest, from *cursor) (ExecuteResult, error) {
	start := time.Now()
	res, err := call(m, ctx, ss, timeout, func(cctx context.Context) (ExecuteResult, error) {
		// The gate is held: no keyspace switch runs until the page is read.
		gen := ss.generation()
		if from != nil && from.gen != gen {
			return ExecuteResult{}, ErrNotFound
		}
		p, err := ss.s.Query(cctx, req)
		if err != nil {
			return ExecuteResult{}, err
		}
		r, err := m.encode(p)
		r.gen = gen
		return r, err
	})
	elapsed := time.Since(start).Milliseconds()
	var se *StatementError
	if errors.As(err, &se) {
		return ExecuteResult{Error: &StatementError{Code: se.Code, Message: truncate(se.Message, maxErrorBytes)}, ElapsedMs: elapsed}, nil
	}
	if err != nil {
		return ExecuteResult{}, err
	}
	res.ElapsedMs = elapsed
	return m.withCursor(ss, req, res)
}

// withCursor keeps where the page left off, Go side, behind an opaque ID.
func (m *Manager) withCursor(ss *session, req PageRequest, res ExecuteResult) (ExecuteResult, error) {
	state := res.nextState
	if len(state) == 0 {
		return res, nil
	}
	next := req
	next.PageState = state
	next.Trace = false // the trace of the first page stays the one Trace returns
	id, err := ss.putCursor(cursor{req: next, gen: res.gen})
	if err != nil {
		return ExecuteResult{}, err
	}
	res.Cursor = id
	return res, nil
}

// encode checks and converts a page. The encoded size is only known after
// the driver has read the page; the row cap bounds what that costs.
func (m *Manager) encode(p Page) (ExecuteResult, error) {
	if len(p.Rows) > m.limits.MaxPageRows {
		return ExecuteResult{}, ErrResultTooLarge
	}
	b, err := json.Marshal(p.Rows)
	if err != nil {
		return ExecuteResult{}, ErrExecute
	}
	if len(b) > m.limits.MaxResultBytes {
		return ExecuteResult{}, ErrResultTooLarge
	}
	res := ExecuteResult{Columns: p.Columns, Rows: p.Rows, Keyspace: truncate(p.Keyspace, maxNameBytes), nextState: p.PageState}
	if validTraceID(p.TraceID) {
		res.TraceID = strings.ToLower(p.TraceID)
	}
	if res.Columns == nil {
		res.Columns = []Column{}
	}
	if res.Rows == nil {
		res.Rows = [][]any{}
	}
	for i, w := range p.Warnings {
		if i == maxWarnings {
			break
		}
		res.Warnings = append(res.Warnings, truncate(w, maxWarningBytes))
	}
	return res, nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Trace returns the trace of the last statement of the session that was run
// with Trace set.
func (m *Manager) Trace(ctx context.Context, id string) (Trace, error) {
	ss, err := m.get(id)
	if err != nil {
		return Trace{}, err
	}
	t, err := call(m, ctx, ss, m.limits.MetadataTimeout, ss.s.Trace)
	if err != nil {
		return Trace{}, err
	}
	if len(t.Rows) > m.limits.MaxListItems {
		t.Rows = t.Rows[:m.limits.MaxListItems]
	}
	return t, nil
}

// maxTraceEvents caps the events of a trace session that are returned.
const maxTraceEvents = 1000

var traceIDRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// validTraceID accepts a UUID in its text form and nothing else.
func validTraceID(s string) bool { return traceIDRe.MatchString(s) }

// QueryTrace returns the trace session traceID of the cluster, the one
// ExecuteResult.TraceID named. The ID must be a UUID. The events are capped
// and the text in them is bounded.
func (m *Manager) QueryTrace(ctx context.Context, id, traceID string) (QueryTrace, error) {
	if !validTraceID(traceID) {
		return QueryTrace{}, ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return QueryTrace{}, err
	}
	traceID = strings.ToLower(traceID)
	t, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(cctx context.Context) (QueryTrace, error) {
		return ss.s.QueryTrace(cctx, traceID)
	})
	if err != nil {
		return QueryTrace{}, err
	}
	if len(t.Events) > maxTraceEvents {
		t.Events = t.Events[:maxTraceEvents]
	}
	if t.Events == nil {
		t.Events = []TraceEvent{}
	}
	t.Session.SessionID = traceID
	t.Session.Command = truncate(t.Session.Command, maxNameBytes)
	t.Session.Coordinator = truncate(t.Session.Coordinator, maxNameBytes)
	t.Session.StartedAt = truncate(t.Session.StartedAt, maxNameBytes)
	t.Session.Request = truncate(t.Session.Request, maxNameBytes)
	for i := range t.Events {
		e := &t.Events[i]
		e.Activity = truncate(e.Activity, maxTraceText)
		e.EventID = truncate(e.EventID, maxNameBytes)
		e.Timestamp = truncate(e.Timestamp, maxNameBytes)
		e.Source = truncate(e.Source, maxNameBytes)
		e.Thread = truncate(e.Thread, maxNameBytes)
		e.SessionID = traceID
	}
	return t, nil
}

const maxTraceText = 2048

// validName accepts what Cassandra allows in an unquoted keyspace, table or
// object name. The names reach cqlai, which quotes them, but nothing else is
// ever a real name in system_schema either.
func (m *Manager) validName(s string) bool { return identifier(s) }

// validObjectName is validName, except that a trigger is named table.trigger.
func (m *Manager) validObjectName(kind, s string) bool {
	if kind == "triggers" {
		table, trigger, ok := strings.Cut(s, ".")
		return ok && identifier(table) && identifier(trigger)
	}
	return identifier(s)
}

func identifier(s string) bool {
	if s == "" || len(s) > maxNameBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// Keyspaces lists the keyspaces.
func (m *Manager) Keyspaces(ctx context.Context, id string) ([]KeyspaceInfo, error) {
	ss, err := m.get(id)
	if err != nil {
		return nil, err
	}
	out, err := call(m, ctx, ss, m.limits.MetadataTimeout, ss.s.Keyspaces)
	return capList(out, m.limits.MaxListItems), err
}

// Tables lists the tables of a keyspace.
func (m *Manager) Tables(ctx context.Context, id, keyspace string) ([]TableSummary, error) {
	if !m.validName(keyspace) {
		return nil, ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return nil, err
	}
	out, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(c context.Context) ([]TableSummary, error) {
		return ss.s.Tables(c, keyspace)
	})
	return capList(out, m.limits.MaxListItems), err
}

// Objects lists, by kind, the views, indexes, types, functions, aggregates and
// triggers of a keyspace.
func (m *Manager) Objects(ctx context.Context, id, keyspace string) (map[string][]string, error) {
	if !m.validName(keyspace) {
		return nil, ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return nil, err
	}
	out, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(c context.Context) (map[string][]string, error) {
		return ss.s.Objects(c, keyspace)
	})
	for k, v := range out {
		out[k] = capList(v, m.limits.MaxListItems)
	}
	return out, err
}

// Table describes one table.
func (m *Manager) Table(ctx context.Context, id, keyspace, table string) (TableDetail, error) {
	if !m.validName(keyspace) || !m.validName(table) {
		return TableDetail{}, ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return TableDetail{}, err
	}
	out, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(c context.Context) (TableDetail, error) {
		return ss.s.Table(c, keyspace, table)
	})
	out.Columns = capList(out.Columns, m.limits.MaxListItems)
	return out, err
}

// DDLKinds says which of keyspace and name each kind of DDL needs.
var DDLKinds = map[string]struct{ Keyspace, Name bool }{
	"cluster":    {false, false},
	"keyspace":   {true, false},
	"tables":     {true, true},
	"views":      {true, true},
	"indexes":    {true, true},
	"types":      {true, true},
	"functions":  {true, true},
	"aggregates": {true, true},
	"triggers":   {true, true},
}

// maxDDLBytes caps the text of one DDL answer.
const maxDDLBytes = 1 << 20

// DDL returns the CREATE statements of the cluster ("cluster"), a keyspace
// ("keyspace") or one object (tables, views, indexes, types, functions,
// aggregates, triggers). Fields a kind does not use must be empty.
func (m *Manager) DDL(ctx context.Context, id, kind, keyspace, name string) (string, error) {
	need, ok := DDLKinds[kind]
	if !ok || need.Keyspace != (keyspace != "") || need.Name != (name != "") ||
		(need.Keyspace && !m.validName(keyspace)) || (need.Name && !m.validObjectName(kind, name)) {
		return "", ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return "", err
	}
	out, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(c context.Context) (string, error) {
		return ss.s.DDL(c, kind, keyspace, name)
	})
	return truncate(out, maxDDLBytes), err
}

func capList[T any](l []T, max int) []T {
	if len(l) > max {
		return l[:max]
	}
	return l
}

// UseKeyspace makes keyspace the session's current one (empty clears it). The
// driver reconnects to do it; if that fails the session is closed and
// removed, and the caller must Connect again.
func (m *Manager) UseKeyspace(ctx context.Context, id, keyspace string) error {
	if keyspace != "" && !m.validName(keyspace) {
		return ErrInvalidRequest
	}
	ss, err := m.get(id)
	if err != nil {
		return err
	}
	_, err = call(m, ctx, ss, m.limits.ConnectTimeout, func(c context.Context) (struct{}, error) {
		if err := ss.s.Use(c, keyspace); err != nil {
			return struct{}{}, err
		}
		// Still under the gate: a cursor holds an unqualified statement and
		// the page state of the old keyspace, so none survives the switch.
		ss.dropCursors()
		return struct{}{}, nil
	})
	if err != nil {
		var se *StatementError
		if !errors.As(err, &se) {
			// The driver closes its session before it reconnects, so after a
			// failure there is nothing usable left. If the switch is still
			// running (timeout, cancel) the session is closed by that call
			// when the driver returns, not under it.
			_ = m.Close(context.Background(), id)
		}
	}
	return err
}

// TestResult is what TestConnection reports.
type TestResult struct {
	Version     string   `json:"version"`
	Datacenter  string   `json:"datacenter"`
	Datacenters []string `json:"datacenters"`
}

// TestConnection connects, reads the version and the data centers, and
// closes the session again. Only ctx and the connect timeout stop it.
func (m *Manager) TestConnection(ctx context.Context, req ConnectRequest) (TestResult, error) {
	r, err := m.Connect(ctx, req)
	if err != nil {
		return TestResult{}, err
	}
	defer func() { _ = m.Close(context.Background(), r.ID) }()
	ss, err := m.get(r.ID)
	if err != nil {
		return TestResult{}, err
	}
	info, err := call(m, ctx, ss, m.limits.MetadataTimeout, ss.s.Info)
	if err != nil {
		return TestResult{}, err
	}
	if info.Version == "" {
		info.Version = r.Version
	}
	return TestResult{Version: info.Version, Datacenter: truncate(info.Datacenter, maxNameBytes), Datacenters: capList(info.Datacenters, m.limits.MaxListItems)}, nil
}
