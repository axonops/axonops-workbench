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

func TestPtyCommand_TracingTracesFollowingStatementsAndAppendsTheTrace(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.traceRes = cqlai.Trace{Headers: []string{"Event", "Activity"}, Rows: [][]string{{"1a2b3c4d", "Parsing"}, {"short"}}}
	r.cql.execRes = cqlai.ExecuteResult{Columns: []cqlai.Column{{Name: "a", Type: "int"}}, Rows: [][]any{{1}}}
	commandOn(t, r, "TRACING ON")
	replies := commandOn(t, r, "SELECT a FROM t")
	if len(replies) != 2 || replies[1].Channel != "pty:data:conn1" {
		t.Fatalf("replies %+v", replies)
	}
	if !r.cql.execs[0].Trace {
		t.Fatal("the statement was not traced")
	}
	want := `{"output":{"success":true,"identifier":"TRACE","allCompleted":true,"data":{"rows":[{"Event":"1a2b3c4d","Activity":"Parsing"}]}},"blockID":"b"}`
	if got := asJSON(t, replies[1].Payload); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	commandOn(t, r, "TRACING OFF")
	if replies = commandOn(t, r, "SELECT a FROM t"); len(replies) != 1 || r.cql.execs[1].Trace {
		t.Fatalf("tracing is off: %d replies, %+v", len(replies), r.cql.execs[1])
	}
}

func TestPtyCommand_TraceThatIsNotThereAnswersAFixedText(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.traceErr = errors2("db-secret.internal")
	commandOn(t, r, "TRACING ON")
	replies := commandOn(t, r, "SELECT 1")
	got := asJSON(t, replies[1].Payload)
	if !strings.Contains(got, "No trace was recorded for this statement.") || strings.Contains(got, "secret") {
		t.Fatalf("trace failure: %s", got)
	}
	// A not-yet-written trace is read again, a bounded number of times.
	r2 := newCQLRig(t, storedSource())
	openSession(t, r2)
	r2.cql.traceErr = cqlai.ErrNoTrace
	commandOn(t, r2, "TRACING ON")
	commandOn(t, r2, "SELECT 1")
	if r2.cql.traceN != traceAttempts {
		t.Fatalf("trace reads = %d", r2.cql.traceN)
	}
	// A statement the server refused has no trace to read.
	r3 := newCQLRig(t, storedSource())
	openSession(t, r3)
	r3.cql.execRes = cqlai.ExecuteResult{Error: &cqlai.StatementError{Code: 8192, Message: "bad"}}
	commandOn(t, r3, "TRACING ON")
	if replies = commandOn(t, r3, "SELEC"); len(replies) != 1 || r3.cql.traceN != 0 {
		t.Fatalf("refused statement: %d replies, %d reads", len(replies), r3.cql.traceN)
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
