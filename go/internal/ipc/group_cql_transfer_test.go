package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

type fakeXfer struct {
	mu      sync.Mutex
	copies  []cqlai.CopyRequest
	copyFn  func(ctx context.Context, id string, req cqlai.CopyRequest) (cqlai.CopyResult, error)
	sources map[string][]cqlai.Statement
	srcErr  error
	read    []string
}

func (f *fakeXfer) Copy(ctx context.Context, id string, req cqlai.CopyRequest) (cqlai.CopyResult, error) {
	f.mu.Lock()
	f.copies = append(f.copies, req)
	fn := f.copyFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, id, req)
	}
	return cqlai.CopyResult{Direction: "exported", Rows: 3}, nil
}

func (f *fakeXfer) ReadSource(_ context.Context, token string) ([]cqlai.Statement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, token)
	if f.srcErr != nil {
		return nil, f.srcErr
	}
	return f.sources[token], nil
}

var tokA = strings.Repeat("ab", 32)
var tokB = strings.Repeat("cd", 32)

func xferRig(t *testing.T) (*cqlRig, *fakeXfer) {
	t.Helper()
	r := newCQLRig(t, storedSource())
	x := &fakeXfer{sources: map[string][]cqlai.Statement{}}
	r.h.xfer = x
	openSession(t, r)
	return r, x
}

// pushedOn returns the payloads pushed on a channel, as JSON.
func pushedOn(t *testing.T, r *cqlRig, channel string) []string {
	t.Helper()
	r.host.mu.Lock()
	defer r.host.mu.Unlock()
	var out []string
	for i, p := range r.host.pushed {
		if p.Channel == channel {
			if r.host.pushTo[i] != WindowMain {
				t.Fatalf("push to %q", r.host.pushTo[i])
			}
			out = append(out, asJSON(t, p.Payload))
		}
	}
	return out
}

func waitPushes(t *testing.T, r *cqlRig, channel string, n int) []string {
	t.Helper()
	var got []string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got = pushedOn(t, r, channel); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s: %d pushes, want %d: %v", channel, len(got), n, got)
	return nil
}

func waitNoJob(t *testing.T, r *cqlRig) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.h.mu.Lock()
		n := len(r.h.jobs)
		r.h.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the job did not end")
}

func sendCmd(t *testing.T, r *cqlRig, cmd string, source, stopOnError bool) []Reply {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"id": "conn1", "cmd": cmd, "blockID": "b", "isSourceCommand": source, "stopOnError": stopOnError})
	return r.send(t, PtyCommand, string(b))
}

func TestCopyCommand_RunsAsAJobAndAnswersOnPtyData(t *testing.T) {
	r, x := xferRig(t)
	x.copyFn = func(_ context.Context, _ string, req cqlai.CopyRequest) (cqlai.CopyResult, error) {
		req.Progress("Processed: 3 rows; Rate:       3 rows/s; Avg. rate:       3 rows/s")
		return cqlai.CopyResult{Direction: "exported", Rows: 3, Elapsed: 1500 * time.Millisecond}, nil
	}
	r.cql.keyspaces = []cqlai.KeyspaceInfo{{Name: "shop"}}
	commandOn(t, r, "USE shop;")
	rep := sendCmd(t, r, "COPY items TO 'grant:"+tokA+"' WITH HEADER = true", false, false)
	if len(rep) != 0 {
		t.Fatalf("the call answered: %+v", rep)
	}
	got := waitPushes(t, r, "pty:data:conn1", 3)
	if !strings.Contains(got[0], `"message":"Starting copy of shop.items."`) || !strings.Contains(got[0], `"allCompleted":false`) {
		t.Fatalf("first push %s", got[0])
	}
	if !strings.Contains(got[1], `"message":"Processed: 3 rows`) || !strings.Contains(got[1], `"allCompleted":false`) || !strings.Contains(got[1], `"identifier":"COPY"`) {
		t.Fatalf("progress %s", got[1])
	}
	want := `{"output":{"success":true,"identifier":"COPY","allCompleted":true,"data":{"rows":[],"message":"3 rows exported to 1 files in 1.500 seconds."}},"blockID":"b"}`
	if got[2] != want {
		t.Fatalf("\n got %s\nwant %s", got[2], want)
	}
	if strings.Contains(strings.Join(got, ""), tokA) {
		t.Fatal("the token is echoed")
	}
	if len(x.copies) != 1 || x.copies[0].Keyspace != "shop" || !strings.Contains(x.copies[0].Statement, tokA) {
		t.Fatalf("copies %+v", x.copies)
	}
	waitNoJob(t, r)
}

func TestCopyCommand_RefusalsAreAnsweredAtOnceWithFixedTexts(t *testing.T) {
	r, x := xferRig(t)
	for stmt, want := range map[string]string{
		"COPY ks.t TO '/home/someone/secret.csv'": "COPY cannot name a file here",
		"COPY ks.t FROM STDIN":                    "STDIN is not available",
		"COPY ks.t TO":                            "not valid",
	} {
		rep := sendCmd(t, r, stmt, false, false)
		if len(rep) != 1 || rep[0].Channel != "pty:data:conn1" {
			t.Fatalf("%s: %+v", stmt, rep)
		}
		got := asJSON(t, rep[0].Payload)
		if !strings.Contains(got, want) || !strings.Contains(got, `"allCompleted":true`) || strings.Contains(got, "someone") || strings.Contains(got, "secret") {
			t.Fatalf("%s: %s", stmt, got)
		}
	}
	if len(x.copies) != 0 || len(r.cql.execs) != 0 {
		t.Fatal("a refused COPY went on")
	}
}

func TestCopyCommand_WithoutTheTransferServiceItIsTheOldFixedText(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	got := asJSON(t, commandOn(t, r, "COPY ks.t TO 'grant:"+tokA+"'")[0].Payload)
	if !strings.Contains(got, "COPY is not available in this build [unsupported]") {
		t.Fatal(got)
	}
}

func TestCopyCommand_FailureTextsAndOneJobAtATime(t *testing.T) {
	r, x := xferRig(t)
	release := make(chan struct{})
	x.copyFn = func(ctx context.Context, _ string, _ cqlai.CopyRequest) (cqlai.CopyResult, error) {
		select {
		case <-release:
			return cqlai.CopyResult{}, cqlai.ErrCopyType
		case <-ctx.Done():
			return cqlai.CopyResult{}, ctx.Err()
		}
	}
	stmt := "COPY ks.t TO 'grant:" + tokA + "'"
	sendCmd(t, r, stmt, false, false)
	rep := sendCmd(t, r, stmt, false, false)
	if got := asJSON(t, rep[0].Payload); !strings.Contains(got, "still going") {
		t.Fatalf("second job: %s", got)
	}
	// A file run is refused the same way while the COPY runs.
	sendCmd(t, r, "grant:"+tokB, true, false)
	if p := waitPushes(t, r, "cql:file:execute:data:conn1", 1); !strings.Contains(p[0], "still going") {
		t.Fatalf("source during copy: %v", p)
	}
	close(release)
	got := waitPushes(t, r, "pty:data:conn1", 2)
	if last := got[len(got)-1]; !strings.Contains(last, "does not support in this build") || !strings.Contains(last, `"allCompleted":true`) {
		t.Fatalf("%s", last)
	}
	waitNoJob(t, r)
}

func TestPtyStopSource_StopsACopy(t *testing.T) {
	r, x := xferRig(t)
	started := make(chan struct{})
	x.copyFn = func(ctx context.Context, _ string, _ cqlai.CopyRequest) (cqlai.CopyResult, error) {
		close(started)
		<-ctx.Done()
		return cqlai.CopyResult{Direction: "exported", Rows: 7, Cancelled: true}, nil
	}
	sendCmd(t, r, "COPY ks.t TO 'grant:"+tokA+"'", false, false)
	<-started
	rep := r.send(t, PtyStopSource, `"conn1"`)
	if got := asJSON(t, rep[0].Payload); got != `{"output":{"success":true,"cancelled":true}}` {
		t.Fatalf("stop answer %s", got)
	}
	got := waitPushes(t, r, "pty:data:conn1", 2)
	if last := got[len(got)-1]; !strings.Contains(last, "COPY stopped after 7 rows") {
		t.Fatalf("%s", last)
	}
	waitNoJob(t, r)
}

func TestPtyClose_CancelsTheJob(t *testing.T) {
	r, x := xferRig(t)
	started := make(chan struct{})
	x.copyFn = func(ctx context.Context, _ string, _ cqlai.CopyRequest) (cqlai.CopyResult, error) {
		close(started)
		<-ctx.Done()
		return cqlai.CopyResult{}, ctx.Err()
	}
	sendCmd(t, r, "COPY ks.t TO 'grant:"+tokA+"'", false, false)
	<-started
	r.send(t, PtyClose, `"conn1"`)
	waitNoJob(t, r)
}

func TestSource_RunsStatementsAndReportsProgress(t *testing.T) {
	r, x := xferRig(t)
	x.sources[tokA] = []cqlai.Statement{
		{Text: "CREATE TABLE t (a int PRIMARY KEY)", Line: 1},
		{Text: "CONSISTENCY QUORUM", Line: 2},
		{Text: "INSERT INTO t (a) VALUES (1)", Line: 3},
	}
	rep := sendCmd(t, r, "grant:"+tokA, true, true)
	if len(rep) != 0 {
		t.Fatalf("the call answered %+v", rep)
	}
	got := waitPushes(t, r, "cql:file:execute:data:conn1", 2)
	last := got[len(got)-1]
	want := `{"output":{"success":true,"isComplete":true,"cancelled":false,"statementsTotal":3,"statementsRun":3,"statementsFailed":0,"errors":[]},"blockID":"b"}`
	if last != want {
		t.Fatalf("\n got %s\nwant %s", last, want)
	}
	if !strings.Contains(got[0], `"statementsTotal":3,"statementsRun":0`) {
		t.Fatalf("first event %s", got[0])
	}
	if len(r.cql.execs) != 2 || r.cql.execs[1].Statement != "INSERT INTO t (a) VALUES (1)" || r.cql.execs[1].Consistency != "QUORUM" {
		t.Fatalf("execs %+v", r.cql.execs)
	}
	if len(x.read) != 1 || x.read[0] != tokA {
		t.Fatalf("read %v", x.read)
	}
	waitNoJob(t, r)
}

func TestSource_ErrorsAreListedOnceAndEscaped(t *testing.T) {
	r, x := xferRig(t)
	x.sources[tokA] = []cqlai.Statement{
		{Text: "SELECT 1", Line: 1},
		{Text: "BAD <b>x</b>", Line: 4},
		{Text: "COPY t TO 'grant:" + tokB + "'", Line: 5},
		{Text: "SELECT 2", Line: 6},
		{Text: "SELECT 'unclosed", Line: 7, Incomplete: true},
	}
	r.cql.execRes = cqlai.ExecuteResult{}
	n := 0
	r.cql.execErr = nil
	// The second statement is refused by the server, echoing the markup.
	orig := r.h.cql
	r.h.cql = &execHook{cqlAPI: orig, fn: func(req cqlai.ExecuteRequest) (cqlai.ExecuteResult, bool) {
		n++
		if strings.HasPrefix(req.Statement, "BAD") {
			return cqlai.ExecuteResult{Error: &cqlai.StatementError{Code: 2000, Message: "line 1:4 no viable alternative at '<b>x</b>'"}}, true
		}
		return cqlai.ExecuteResult{}, false
	}}
	sendCmd(t, r, "grant:"+tokA, true, false)
	got := waitPushes(t, r, "cql:file:execute:data:conn1", 2)
	var errs []string
	for _, g := range got {
		var ev struct {
			Output struct {
				Errors []string
			}
		}
		if err := json.Unmarshal([]byte(g), &ev); err != nil {
			t.Fatal(err)
		}
		errs = append(errs, ev.Output.Errors...)
	}
	last := got[len(got)-1]
	if !strings.Contains(last, `"isComplete":true`) || !strings.Contains(last, `"statementsRun":5`) || !strings.Contains(last, `"statementsFailed":3`) || !strings.Contains(last, `"success":false`) {
		t.Fatalf("last %s", last)
	}
	if len(errs) != 3 {
		t.Fatalf("errors %q", errs)
	}
	if !strings.HasPrefix(errs[0], "Line 4: [2000]: ") || strings.Contains(errs[0], "<b>") || !strings.Contains(errs[0], "&lt;b&gt;") {
		t.Fatalf("error not escaped: %q", errs[0])
	}
	if errs[1] != "Line 5: COPY is not available in this build [unsupported]" || strings.Contains(strings.Join(errs, ""), tokB) {
		t.Fatalf("copy in a file: %q", errs[1])
	}
	if !strings.HasPrefix(errs[2], "Line 7: the statement is not complete") {
		t.Fatalf("incomplete: %q", errs[2])
	}
	if n != 3 { // SELECT 1, BAD, SELECT 2
		t.Fatalf("%d statements sent", n)
	}
}

// execHook answers some statements itself and passes the rest on.
type execHook struct {
	cqlAPI
	fn func(cqlai.ExecuteRequest) (cqlai.ExecuteResult, bool)
}

func (e *execHook) Execute(ctx context.Context, id string, req cqlai.ExecuteRequest) (cqlai.ExecuteResult, error) {
	if res, ok := e.fn(req); ok {
		return res, nil
	}
	return e.cqlAPI.Execute(ctx, id, req)
}

func TestSource_StopOnErrorEndsTheRun(t *testing.T) {
	r, x := xferRig(t)
	x.sources[tokA] = []cqlai.Statement{{Text: "OK 1", Line: 1}, {Text: "FAIL", Line: 2}, {Text: "OK 2", Line: 3}}
	r.h.cql = &execHook{cqlAPI: r.h.cql, fn: func(req cqlai.ExecuteRequest) (cqlai.ExecuteResult, bool) {
		if req.Statement == "FAIL" {
			return cqlai.ExecuteResult{Error: &cqlai.StatementError{Code: 1, Message: "no"}}, true
		}
		return cqlai.ExecuteResult{}, false
	}}
	sendCmd(t, r, "grant:"+tokA, true, true)
	got := waitPushes(t, r, "cql:file:execute:data:conn1", 2)
	last := got[len(got)-1]
	if !strings.Contains(last, `"isComplete":true`) || !strings.Contains(last, `"statementsRun":2`) || !strings.Contains(last, `"statementsFailed":1`) || !strings.Contains(last, "Line 2: [1]: no") {
		t.Fatalf("%s", last)
	}
	for _, e := range r.cql.execs {
		if e.Statement == "OK 2" {
			t.Fatal("went on after the failure")
		}
	}
}

func TestSource_StopBetweenStatements(t *testing.T) {
	r, x := xferRig(t)
	var stmts []cqlai.Statement
	for i := 0; i < 50; i++ {
		stmts = append(stmts, cqlai.Statement{Text: "SELECT " + string(rune('a'+i%26)), Line: i + 1})
	}
	x.sources[tokA] = stmts
	gate := make(chan struct{})
	var once sync.Once
	started := make(chan struct{})
	r.h.cql = &execHook{cqlAPI: r.h.cql, fn: func(req cqlai.ExecuteRequest) (cqlai.ExecuteResult, bool) {
		once.Do(func() { close(started) })
		<-gate
		return cqlai.ExecuteResult{}, false
	}}
	sendCmd(t, r, "grant:"+tokA, true, false)
	<-started
	go func() {
		time.Sleep(20 * time.Millisecond)
		close(gate)
	}()
	rep := r.send(t, PtyStopSource, `"conn1"`)
	if got := asJSON(t, rep[0].Payload); got != `{"output":{"success":true,"cancelled":true}}` {
		t.Fatalf("stop %s", got)
	}
	got := waitPushes(t, r, "cql:file:execute:data:conn1", 2)
	last := got[len(got)-1]
	if !strings.Contains(last, `"cancelled":true`) || !strings.Contains(last, `"isComplete":true`) || !strings.Contains(last, `"success":false`) {
		t.Fatalf("%s", last)
	}
	if len(r.cql.execs) > 3 {
		t.Fatalf("%d statements ran after the stop", len(r.cql.execs))
	}
}

func TestSource_RefusalsAreCompleteEventsWithFixedTexts(t *testing.T) {
	r, x := xferRig(t)
	x.srcErr = cqlai.ErrGrant
	for i, c := range []struct{ cmd, want string }{
		{"/home/u/secret/x.cql", "Execute file"},
		{"grant:short", "Execute file"},
		{"grant:" + tokA, "can no longer be used"},
	} {
		sendCmd(t, r, c.cmd, true, false)
		got := waitPushes(t, r, "cql:file:execute:data:conn1", i+1)[i]
		if !strings.Contains(got, c.want) || !strings.Contains(got, `"isComplete":true`) || !strings.Contains(got, `"statementsFailed":1`) ||
			strings.Contains(got, "secret") || strings.Contains(got, "x.cql") {
			t.Fatalf("%s: %s", c.cmd, got)
		}
		waitNoJob(t, r)
	}
	x.srcErr = &cqlai.CopyError{Msg: "the file holds more than 3 statements"}
	sendCmd(t, r, "grant:"+tokA, true, false)
	if got := waitPushes(t, r, "cql:file:execute:data:conn1", 4)[3]; !strings.Contains(got, "more than 3 statements") {
		t.Fatal(got)
	}
	// No session: a complete event, not silence.
	other := newCQLRig(t, storedSource())
	other.h.xfer = x
	b, _ := json.Marshal(map[string]any{"id": "conn1", "cmd": "grant:" + tokA, "blockID": "b", "isSourceCommand": true})
	other.send(t, PtyCommand, string(b))
	if got := waitPushes(t, other, "cql:file:execute:data:conn1", 1)[0]; !strings.Contains(got, "not open") {
		t.Fatal(got)
	}
}

func TestSource_EmptyFileIsSuccessfulAndComplete(t *testing.T) {
	r, x := xferRig(t)
	x.sources[tokA] = nil
	sendCmd(t, r, "grant:"+tokA, true, false)
	got := waitPushes(t, r, "cql:file:execute:data:conn1", 1)[0]
	want := `{"output":{"success":true,"isComplete":true,"cancelled":false,"statementsTotal":0,"statementsRun":0,"statementsFailed":0,"errors":[]},"blockID":"b"}`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}

func TestSource_AnotherWindowsJobIsNotReachable(t *testing.T) {
	r, x := xferRig(t)
	started := make(chan struct{})
	x.copyFn = func(ctx context.Context, _ string, _ cqlai.CopyRequest) (cqlai.CopyResult, error) {
		close(started)
		<-ctx.Done()
		return cqlai.CopyResult{Cancelled: true}, nil
	}
	sendCmd(t, r, "COPY ks.t TO 'grant:"+tokA+"'", false, false)
	<-started
	other := serviceOf(t, WindowIntro, r.h.entries())
	if _, err := other.Send(context.Background(), PtyStopSource, json.RawMessage(`"conn1"`)); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("err %v", err)
	}
	if r.h.stopJob(cqlKey{"elsewhere", "conn1"}) {
		t.Fatal("another window's key reached the job")
	}
	r.send(t, PtyStopSource, `"conn1"`)
	waitNoJob(t, r)
}

func TestCopyCommand_TheTextOfCopyToStdoutIsEscaped(t *testing.T) {
	r, x := xferRig(t)
	x.copyFn = func(context.Context, string, cqlai.CopyRequest) (cqlai.CopyResult, error) {
		return cqlai.CopyResult{Direction: "exported", Rows: 1, Output: "<img src=x onerror=alert(1)>,\"q\"\n"}, nil
	}
	sendCmd(t, r, "COPY ks.t TO STDOUT", false, false)
	got := waitPushes(t, r, "pty:data:conn1", 2)
	last := got[len(got)-1]
	if strings.Contains(last, "<img") || !strings.Contains(last, "\\u0026lt;img") && !strings.Contains(last, "&lt;img") {
		t.Fatalf("output not escaped: %s", last)
	}
}

func TestStartJob_FinishMayBeCalledTwice(t *testing.T) {
	h := &cqlHandlers{}
	_, finish, ok := h.startJob(cqlKey{WindowMain, "c1"}, time.Minute)
	if !ok {
		t.Fatal("no job")
	}
	finish()
	finish()
	if _, f2, ok := h.startJob(cqlKey{WindowMain, "c1"}, time.Minute); !ok {
		t.Fatal("the session is still busy")
	} else {
		f2()
	}
}
