package ipc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

func TestParseShell(t *testing.T) {
	cases := []struct {
		in   string
		kind shellKind
		ok   bool
		bad  bool
		args int
	}{
		{"TRACING ON", shellTracing, true, false, 1},
		{"  tracing   on ;; ", shellTracing, true, false, 1},
		{"Tracing", shellTracing, true, false, 0},
		{"TRACING ON; SELECT 1", shellTracing, true, true, 2},
		{"TRACING ON OFF", shellTracing, true, true, 2},
		{"consistency\nquorum", shellConsistency, true, false, 1},
		{"SERIAL CONSISTENCY LOCAL_SERIAL", shellSerial, true, false, 1},
		{"serial", shellSerial, true, true, 0},
		{"SERIAL X", shellSerial, true, true, 1},
		{"PAGING 50", shellPaging, true, false, 1},
		{"copy t to 'f'", shellUnavailable, true, false, 3},
		{"?", shellUnavailable, true, false, 0},
		{"SELECT 'TRACING ON' FROM t", shellNone, false, false, 0},
		{"-- TRACING ON\nSELECT 1", shellNone, false, false, 0},
		{"/* x */ TRACING ON", shellNone, false, false, 0},
		{"DESCRIBE KEYSPACES", shellNone, false, false, 0},
		{"", shellNone, false, false, 0},
		{";", shellNone, false, false, 0},
	}
	for _, c := range cases {
		got, ok := parseShell(c.in)
		if ok != c.ok || (ok && (got.kind != c.kind || got.bad != c.bad)) {
			t.Errorf("%q: got %+v ok=%v", c.in, got, ok)
		}
		if ok && c.kind != shellUnavailable && len(got.args) != c.args && !got.bad {
			t.Errorf("%q: args %v", c.in, got.args)
		}
	}
}

func TestApply(t *testing.T) {
	s := &cqlSession{pageSize: 100}
	run := func(stmt string) string {
		c, ok := parseShell(stmt)
		if !ok {
			t.Fatalf("%q is not a shell command", stmt)
		}
		return s.apply(c)
	}
	steps := []struct{ in, want string }{
		{"TRACING", "Tracing is currently disabled."},
		{"TRACING ON", "Now Tracing is enabled"},
		{"tracing", "Tracing is currently enabled."},
		{"tracing off;", "Disabled Tracing."},
		{"TRACING MAYBE", "Improper TRACING command."},
		{"CONSISTENCY", "Current consistency level is LOCAL_ONE."},
		{"consistency local_quorum", "Consistency level set to LOCAL_QUORUM."},
		{"CONSISTENCY", "Current consistency level is LOCAL_QUORUM."},
		{"CONSISTENCY SERIAL", "Improper CONSISTENCY command."},
		{"CONSISTENCY NOPE", "Improper CONSISTENCY command."},
		{"SERIAL CONSISTENCY", "Current serial consistency level is SERIAL."},
		{"SERIAL CONSISTENCY local_serial", "Serial consistency level set to LOCAL_SERIAL."},
		{"SERIAL CONSISTENCY ONE", "Improper SERIAL CONSISTENCY command."},
		{"PAGING", "Query paging is currently enabled.\nPage size: 100"},
		{"PAGING 25", "Page size: 25"},
		{"PAGING 0", "Improper PAGING command."},
		{"PAGING 5001", "Improper PAGING command."},
		{"PAGING -3", "Improper PAGING command."},
		{"PAGING OFF", "Disabled Query paging."},
		{"PAGING", "Query paging is currently disabled."},
		{"PAGING ON", "Now Query paging is enabled\nPage size: 100"},
	}
	for _, st := range steps {
		if got := run(st.in); got != st.want {
			t.Errorf("%q: got %q want %q", st.in, got, st.want)
		}
	}
	if s.consistency != "LOCAL_QUORUM" || s.serial != "LOCAL_SERIAL" || s.pageSize != 100 || s.pagingOff || s.tracing {
		t.Fatalf("state %+v", s)
	}
}

func commandOn(t *testing.T, r *cqlRig, cmd string) []Reply {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"id": "conn1", "cmd": cmd, "blockID": "b"})
	return r.send(t, PtyCommand, string(b))
}

func TestPtyCommand_ShellCommandsNeverReachTheCluster(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	got := asJSON(t, commandOn(t, r, "TRACING ON;")[0].Payload)
	want := `{"output":{"success":true,"identifier":"TRACING","secondToken":"ON","allCompleted":true,` +
		`"data":{"rows":[],"message":"Now Tracing is enabled"}},"blockID":"b"}`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	for _, cmd := range []string{"consistency quorum", "SERIAL CONSISTENCY SERIAL", "paging 10", "tracing off", "TRACING nope"} {
		commandOn(t, r, cmd)
	}
	if len(r.cql.execs) != 0 {
		t.Fatalf("shell commands reached the cluster: %+v", r.cql.execs)
	}
}

func TestPtyCommand_ConsistencyAndPagingApplyToLaterStatements(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	commandOn(t, r, "CONSISTENCY LOCAL_QUORUM")
	commandOn(t, r, "PAGING 7")
	commandOn(t, r, "SELECT 1")
	if e := r.cql.execs[0]; e.Consistency != "LOCAL_QUORUM" || e.PageSize != 7 || e.Trace {
		t.Fatalf("execute %+v", e)
	}
	// The page's own page size command still works, and turns paging on again.
	commandOn(t, r, "PAGING OFF")
	r.send(t, PtySetPaging, `{"id":"conn1","value":40}`)
	commandOn(t, r, "SELECT 2")
	if e := r.cql.execs[1]; e.PageSize != 40 {
		t.Fatalf("execute %+v", e)
	}
	// Another session has its own state.
	r.send(t, PtyCreate, `{"id":"conn2","workspaceID":"ws1"}`)
	r.send(t, PtyCommand, `{"id":"conn2","cmd":"SELECT 3","blockID":"b"}`)
	if e := r.cql.execs[2]; e.Consistency != "" || e.PageSize != 100 {
		t.Fatalf("other session %+v", e)
	}
}

const testTraceSession = "8f1a6b40-0000-11ef-8000-0242ac110002"

func TestPtyCommand_TracingTracesFollowingStatementsAndNamesTheTraceSession(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.execRes = cqlai.ExecuteResult{Columns: []cqlai.Column{{Name: "a", Type: "int"}}, Rows: [][]any{{1}}, TraceID: testTraceSession}
	commandOn(t, r, "TRACING ON")
	replies := commandOn(t, r, "SELECT a FROM t")
	if len(replies) != 1 || replies[0].Channel != "pty:data:conn1" {
		t.Fatalf("replies %+v", replies)
	}
	if !r.cql.execs[0].Trace {
		t.Fatal("the statement was not traced")
	}
	got := asJSON(t, replies[0].Payload)
	if !strings.Contains(got, `"traceSessionId":"`+testTraceSession+`"`) || strings.Contains(got, "TRACE") {
		t.Fatalf("output %s", got)
	}
	if r.cql.traceN != 0 {
		t.Fatalf("the trace was read with the statement: %d reads", r.cql.traceN)
	}
	commandOn(t, r, "TRACING OFF")
	r.cql.execRes.TraceID = ""
	replies = commandOn(t, r, "SELECT a FROM t")
	if len(replies) != 1 || r.cql.execs[1].Trace || strings.Contains(asJSON(t, replies[0].Payload), "traceSessionId") {
		t.Fatalf("tracing is off: %d replies, %+v", len(replies), r.cql.execs[1])
	}
}

func queryTracing(t *testing.T, r *cqlRig, payload string) (any, bool) {
	t.Helper()
	replies := r.send(t, PtyQueryTracing, payload)
	if len(replies) != 1 || replies[0].Channel != "connection:query-tracing:req1" {
		t.Fatalf("replies %+v", replies)
	}
	return replies[0].Payload, replies[0].Payload != nil
}

func TestPtyQueryTracing_AnswersTheEventsInThePanelShape(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.traceRes = cqlai.QueryTrace{
		Session: cqlai.TraceSession{SessionID: testTraceSession, Coordinator: "10.0.0.1", Duration: 900},
		Events:  []cqlai.TraceEvent{{Activity: "Parsing", EventID: "e1", Source: "10.0.0.1", SourceElapsed: 41, SessionID: testTraceSession}},
	}
	p, ok := queryTracing(t, r, `{"id":"req1","connectionID":"conn1","sessionID":"`+strings.ToUpper(testTraceSession)+`"}`)
	if !ok {
		t.Fatal("empty answer")
	}
	got := asJSON(t, p)
	for _, want := range []string{`"result":{"success":true,"data":{"session":{"sessionId":"` + testTraceSession + `"`, `"events":[{"activity":"Parsing"`, `"source_elapsed":41`, `"event_id":"e1"`, `"connectionID":"conn1"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	if len(r.cql.traceIDs) != 1 || r.cql.traceIDs[0] != testTraceSession {
		t.Fatalf("asked for %v", r.cql.traceIDs)
	}
}

func TestPtyQueryTracing_AnythingElseIsTheEmptyAnswer(t *testing.T) {
	good := `{"id":"req1","connectionID":"conn1","sessionID":"` + testTraceSession + `"}`
	// No events, an error that names a host, and a trace not written are all empty.
	for name, set := range map[string]func(*fakeCQL){
		"no events":  func(f *fakeCQL) { f.traceRes = cqlai.QueryTrace{Events: []cqlai.TraceEvent{}} },
		"driver":     func(f *fakeCQL) { f.traceErr = errors2("db-secret.internal") },
		"not yet":    func(f *fakeCQL) { f.traceErr = cqlai.ErrNoTrace },
		"unknown ID": func(f *fakeCQL) { f.traceErr = cqlai.ErrNotFound },
	} {
		r := newCQLRig(t, storedSource())
		openSession(t, r)
		set(r.cql)
		p, ok := queryTracing(t, r, good)
		if ok || strings.Contains(asJSON(t, p), "secret") {
			t.Fatalf("%s: answered %v", name, p)
		}
		if name == "not yet" && r.cql.traceN != traceAttempts {
			t.Fatalf("trace reads = %d", r.cql.traceN)
		}
	}
	// A session ID that is not a UUID never reaches the cluster.
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	for _, bad := range []string{"ab", "x y", "' OR 1=1", testTraceSession + "0", ""} {
		if _, ok := queryTracing(t, r, `{"id":"req1","connectionID":"conn1","sessionID":`+jsonString(bad)+`}`); ok {
			t.Fatalf("%q was answered", bad)
		}
	}
	// No session of this connection is open.
	if _, ok := queryTracing(t, r, `{"id":"req1","connectionID":"nothing","sessionID":"`+testTraceSession+`"}`); ok {
		t.Fatal("unknown connection was answered")
	}
	if r.cql.traceN != 0 {
		t.Fatalf("the cluster was asked %d times", r.cql.traceN)
	}
}

func TestPtyCommand_UnavailableShellCommandsAnswerAFixedText(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	for in, name := range map[string]string{
		"COPY ks.t TO '/home/someone/secret.csv'": "COPY", "capture 'out.txt'": "CAPTURE", "SHOW HOST": "SHOW",
		"login admin Zq9!pw": "LOGIN", "CLEAR": "CLEAR", "expand on": "EXPAND", "SOURCE '/x/y.cql'": "SOURCE", "?": "?",
	} {
		got := asJSON(t, commandOn(t, r, in)[0].Payload)
		for _, leak := range []string{"someone", "secret.csv", "out.txt", "Zq9", "/x/y"} {
			if strings.Contains(got, leak) {
				t.Fatalf("%q: %s repeats %q", in, got, leak)
			}
		}
		want := `"error":"` + name + ` is not available in this build [unsupported]"`
		if !strings.Contains(got, want) || !strings.Contains(got, `"allCompleted":true`) || strings.Contains(got, `"success":true`) {
			t.Fatalf("%q: %s", in, got)
		}
	}
	if len(r.cql.execs) != 0 {
		t.Fatal("an unavailable command reached the cluster")
	}
}

func TestPtyCommand_CQLWithShellWordsInsideIsStillCQL(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	for _, stmt := range []string{
		"SELECT 'TRACING ON' FROM t",
		"-- TRACING ON\nSELECT 1",
		"/* CONSISTENCY ALL */ SELECT 1",
		"INSERT INTO t (a) VALUES ('PAGING OFF')",
		"SELECT * FROM t; -- DESCRIBE KEYSPACES",
		"SELECT 'DESC TABLE x' FROM t;",
	} {
		before := len(r.cql.execs)
		commandOn(t, r, stmt)
		if len(r.cql.execs) != before+1 || r.cql.execs[before].Trace || r.cql.execs[before].Consistency != "" {
			t.Fatalf("%q: %+v", stmt, r.cql.execs)
		}
	}
}

type errors2 string

func (e errors2) Error() string { return string(e) }
