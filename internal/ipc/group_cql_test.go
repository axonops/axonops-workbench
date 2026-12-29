package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
	"github.com/axonops/axonops-workbench/internal/services/sshtunnel"
)

// fakeCQL stands in for cqlai.Service. Every field is guarded by mu.
type fakeCQL struct {
	mu sync.Mutex

	testRes cqlai.TestResult
	testErr error
	// blockTest holds TestConnection until its context ends.
	blockTest bool
	// blockConnect holds Connect until its context ends.
	blockConnect bool

	connectErr error
	execRes    cqlai.ExecuteResult
	execErr    error
	nextRes    cqlai.ExecuteResult

	keyspaces []cqlai.KeyspaceInfo
	tables    map[string][]cqlai.TableSummary
	objects   map[string]map[string][]string
	listErr   error
	uses      []string
	useErr    error

	meta    cqlai.ClusterMetadata
	metaErr error
	ddl     string
	ddlErr  error
	// blockMeta holds Metadata until its context ends.
	blockMeta bool
	metaIDs   []string
	ddls      [][4]string

	tests     []cqlai.ConnectRequest
	connects  []cqlai.ConnectRequest
	execs     []cqlai.ExecuteRequest
	nexts     []string
	closed    []string
	cancels   []string
	cancelRes bool
	traceRes  cqlai.QueryTrace
	traceErr  error
	traceN    int

	aiAnswer cqlai.AIAnswer
	aiErr    error
	// aiCalls are the session, conversation and text of each Ask and Reply.
	aiCalls  [][3]string
	traceIDs []string
	// traceSteps, when set, answers the reads of a trace in turn; the last
	// one stays.
	traceSteps []traceStep
	opened     int
	started    chan struct{}
}

func newFakeCQL() *fakeCQL { return &fakeCQL{started: make(chan struct{}, 32)} }

func (f *fakeCQL) TestConnection(ctx context.Context, req cqlai.ConnectRequest) (cqlai.TestResult, error) {
	f.mu.Lock()
	f.tests = append(f.tests, req)
	block, res, err := f.blockTest, f.testRes, f.testErr
	f.mu.Unlock()
	f.started <- struct{}{}
	if block {
		<-ctx.Done()
		return cqlai.TestResult{}, cqlai.ErrCanceled
	}
	return res, err
}

func (f *fakeCQL) Connect(ctx context.Context, req cqlai.ConnectRequest) (cqlai.ConnectResult, error) {
	f.mu.Lock()
	f.connects = append(f.connects, req)
	block, err := f.blockConnect, f.connectErr
	f.opened++
	id := "sess-" + string(rune('a'+f.opened))
	f.mu.Unlock()
	f.started <- struct{}{}
	if block {
		<-ctx.Done()
		return cqlai.ConnectResult{}, cqlai.ErrCanceled
	}
	if err != nil {
		return cqlai.ConnectResult{}, err
	}
	return cqlai.ConnectResult{ID: id, Version: "4.1.3"}, nil
}

func (f *fakeCQL) Close(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, id)
	return nil
}

func (f *fakeCQL) Cancel(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	return f.cancelRes, nil
}

func (f *fakeCQL) Execute(_ context.Context, id string, req cqlai.ExecuteRequest) (cqlai.ExecuteResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, req)
	return f.execRes, f.execErr
}

func (f *fakeCQL) NextPage(_ context.Context, id, cursor string, _ int) (cqlai.ExecuteResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nexts = append(f.nexts, cursor)
	return f.nextRes, nil
}

func (f *fakeCQL) Metadata(ctx context.Context, id string) (cqlai.ClusterMetadata, error) {
	f.mu.Lock()
	f.metaIDs = append(f.metaIDs, id)
	block, md, err := f.blockMeta, f.meta, f.metaErr
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return cqlai.ClusterMetadata{}, cqlai.ErrCanceled
	}
	return md, err
}

func (f *fakeCQL) QueryTrace(ctx context.Context, _, traceID string) (cqlai.QueryTrace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.traceN++
	f.traceIDs = append(f.traceIDs, traceID)
	if n := len(f.traceSteps); n > 0 {
		st := f.traceSteps[min(f.traceN, n)-1]
		if st.hang {
			select {
			case <-ctx.Done():
				return cqlai.QueryTrace{}, cqlai.ErrTimeout
			case <-time.After(10 * time.Second):
			}
		}
		return st.res, st.err
	}
	return f.traceRes, f.traceErr
}

type traceStep struct {
	res cqlai.QueryTrace
	err error
	// hang keeps the read going until its context ends, 10 s at most.
	hang bool
}

func (f *fakeCQL) Ask(_ context.Context, id, question string) (cqlai.AIAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aiCalls = append(f.aiCalls, [3]string{id, "", question})
	return f.aiAnswer, f.aiErr
}

func (f *fakeCQL) Reply(_ context.Context, id, conversationID, reply string) (cqlai.AIAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aiCalls = append(f.aiCalls, [3]string{id, conversationID, reply})
	return f.aiAnswer, f.aiErr
}

func (f *fakeCQL) DDL(_ context.Context, id, kind, keyspace, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ddls = append(f.ddls, [4]string{id, kind, keyspace, name})
	return f.ddl, f.ddlErr
}

func (f *fakeCQL) Keyspaces(_ context.Context, _ string) ([]cqlai.KeyspaceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keyspaces, f.listErr
}

func (f *fakeCQL) Tables(_ context.Context, _, keyspace string) ([]cqlai.TableSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tables[keyspace], f.listErr
}

func (f *fakeCQL) Objects(_ context.Context, _, keyspace string) (map[string][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objects[keyspace], f.listErr
}

func (f *fakeCQL) UseKeyspace(_ context.Context, _, keyspace string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uses = append(f.uses, keyspace)
	return f.useErr
}

type fakeTunnels struct {
	mu     sync.Mutex
	reqs   []sshtunnel.OpenRequest
	err    error
	closed []string
}

func (f *fakeTunnels) Open(_ context.Context, r sshtunnel.OpenRequest) (sshtunnel.OpenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return sshtunnel.OpenResult{}, f.err
	}
	return sshtunnel.OpenResult{ID: "tun-1", LocalPort: 40001}, nil
}

func (f *fakeTunnels) Close(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, id)
	return nil
}

type fakeOpener struct{}

func (fakeOpener) Decrypt(_ context.Context, c string) (string, error) {
	if !strings.HasPrefix(c, "enc:") {
		return "", errors.New("not a ciphertext")
	}
	return strings.TrimPrefix(c, "enc:"), nil
}

type fakeSource struct {
	conn storedConnection
	err  error
}

func (f fakeSource) stored(_ context.Context, ws, id string) (storedConnection, error) {
	return f.conn, f.err
}

type cqlRig struct {
	h    *cqlHandlers
	cql  *fakeCQL
	tun  *fakeTunnels
	host *fakeHost
	svc  *Service
	// grants back the staged files of the rig.
	grants *fakeGrants
}

func newCQLRig(t *testing.T, src connectionSource) *cqlRig {
	t.Helper()
	r := &cqlRig{cql: newFakeCQL(), tun: &fakeTunnels{}, host: &fakeHost{}}
	r.h = &cqlHandlers{
		host: r.host, cql: r.cql, tunnels: r.tun, crypto: fakeOpener{}, store: src,
		sessions: map[cqlKey]*cqlSession{}, pending: map[cqlKey]context.CancelFunc{}, tests: map[cqlKey]*cqlTest{},
		traceWait: time.Millisecond, traceDeadline: traceDeadlineOf(nil),
	}
	r.svc = serviceOf(t, WindowMain, r.h.entries())
	return r
}

func (r *cqlRig) send(t *testing.T, channel, payload string) []Reply {
	t.Helper()
	replies, err := r.svc.Send(context.Background(), channel, json.RawMessage(payload))
	if err != nil {
		t.Fatalf("%s: %v", channel, err)
	}
	return replies
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const (
	cqlPass = "Zq9!never-echo-me"
	cqlUser = "cass-user-77"
	cqlHost = "db-secret.internal.example"
)

func testBody(extra string) string {
	return `{"requestID":"req1","processID":"proc1","host":"` + cqlHost + `","port":9042,` +
		`"username":"` + cqlUser + `","password":"` + cqlPass + `"` + extra + `}`
}

func TestPtyTest_SuccessAnswersInTheShapeTheDialogReads(t *testing.T) {
	r := newCQLRig(t, nil)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3", Datacenter: "dc1", Datacenters: []string{"dc1", "dc2"}}
	replies := r.send(t, PtyTestConnection, testBody(""))
	if len(replies) != 1 || replies[0].Channel != "pty:test-connection:req1" {
		t.Fatalf("replies = %+v", replies)
	}
	got := asJSON(t, replies[0].Payload)
	want := `{"connected":true,"version":"4.1.3","datacenter":"dc1","datacenters":[{"datacenter":"dc1"},{"datacenter":"dc2"}],"requestID":"req1"}`
	if got != want {
		t.Fatalf("reply\n got %s\nwant %s", got, want)
	}
	if strings.Contains(got, "terminated") {
		t.Fatal("terminated must be absent unless the test was stopped")
	}
	req := r.cql.tests[0]
	if req.Host != cqlHost || req.Port != 9042 || req.Username != cqlUser || req.Password != cqlPass {
		t.Fatalf("service got %+v", req)
	}
	if len(r.host.pushed) != 1 || r.host.pushed[0].Channel != "process:can-be-terminated:proc1" || r.host.pushTo[0] != WindowMain {
		t.Fatalf("pushes = %+v to %v", r.host.pushed, r.host.pushTo)
	}
}

func TestPtyTest_FailuresAreFixedTextsWithNoDriverContent(t *testing.T) {
	leaky := errors.New("dial tcp 10.9.9.9:9042: " + cqlHost + " password=" + cqlPass + " user " + cqlUser)
	cases := []struct {
		err  error
		want string
	}{
		{cqlai.ErrAuth, "authentication failed [auth]"},
		{cqlai.ErrConnect, "the node could not be reached [connect]"},
		{cqlai.ErrTLS, "the TLS settings could not be used or verified [tls]"},
		{cqlai.ErrTimeout, "the request timed out [timeout]"},
		{cqlai.ErrAmbientConfig, "give a username and password explicitly [ambient]"},
		{cqlai.ErrInvalidRequest, "the connection settings are not valid [invalid]"},
		{cqlai.ErrUnsupported, "this option is not supported [unsupported]"},
		{leaky, "the request failed [failed]"},
		{context.DeadlineExceeded, "the request timed out [timeout]"},
	}
	for _, c := range cases {
		r := newCQLRig(t, nil)
		r.cql.testErr = c.err
		replies := r.send(t, PtyTestConnection, testBody(""))
		got := asJSON(t, replies[0].Payload)
		var m map[string]any
		if err := json.Unmarshal([]byte(got), &m); err != nil {
			t.Fatal(err)
		}
		if m["connected"] != false || m["error"] != c.want || m["requestID"] != "req1" {
			t.Errorf("%v: reply %s", c.err, got)
		}
		if _, has := m["terminated"]; has {
			t.Errorf("%v: failure carries terminated", c.err)
		}
		for _, secret := range []string{cqlHost, cqlPass, cqlUser, "10.9.9.9"} {
			if strings.Contains(got, secret) {
				t.Errorf("%v: reply echoes %q", c.err, secret)
			}
		}
	}
}

func TestPtyTest_BadPayloads(t *testing.T) {
	r := newCQLRig(t, nil)
	// A request ID that cannot be a channel suffix cannot be answered.
	for _, body := range []string{
		`null`, `{}`, `[]`, `"x"`, `{"requestID":"req1"} {"x":1}`,
		`{"requestID":"a:b","processID":"p","host":"h"}`,
		`{"requestID":"a*","processID":"p","host":"h"}`,
		`{"requestID":"` + strings.Repeat("a", 65) + `","processID":"p"}`,
	} {
		if _, err := r.svc.Send(context.Background(), PtyTestConnection, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: err = %v", body, err)
		}
	}
	// With a usable request ID the dialog is answered, never left waiting.
	for _, body := range []string{
		`{"requestID":"req1","processID":"proc1","host":"h","port":9042,"extra":1}`,
		`{"requestID":"req1","processID":"bad id","host":"h","port":9042}`,
		`{"requestID":"req1","processID":"proc1","host":7}`,
	} {
		replies := r.send(t, PtyTestConnection, body)
		got := asJSON(t, replies[0].Payload)
		if replies[0].Channel != "pty:test-connection:req1" || !strings.Contains(got, `"connected":false`) ||
			!strings.Contains(got, "not valid [invalid]") {
			t.Errorf("%s: %s %s", body, replies[0].Channel, got)
		}
	}
	if len(r.cql.tests) != 0 {
		t.Fatal("a bad payload reached the service")
	}
	if _, err := r.svc.Send(context.Background(), PtyTestConnection, json.RawMessage(strings.Repeat("a", cqlMaxPayload+1))); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized payload: %v", err)
	}
}

func TestPtyTest_OtherWindowsAreRefused(t *testing.T) {
	r := newCQLRig(t, nil)
	intro := serviceOf(t, WindowIntro, r.h.entries())
	for _, ch := range []string{PtyTestConnection, PtyTestTerminate, PtyCreate, PtyCommand, PtyClose} {
		if _, err := intro.Send(context.Background(), ch, json.RawMessage(`{}`)); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s from intro: %v", ch, err)
		}
	}
}

func TestPtyTest_MissingServiceIsAnswered(t *testing.T) {
	r := newCQLRig(t, nil)
	r.h.cql = nil
	replies := r.send(t, PtyTestConnection, testBody(""))
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "not supported [unsupported]") {
		t.Fatalf("no service: %s", got)
	}
}

func TestPtyTest_TerminateStopsTheTestAndAnswersTerminated(t *testing.T) {
	r := newCQLRig(t, nil)
	r.cql.blockTest = true
	done := make(chan []Reply, 1)
	go func() {
		rep, err := r.svc.Send(context.Background(), PtyTestConnection, json.RawMessage(testBody("")))
		if err != nil {
			t.Error(err)
		}
		done <- rep
	}()
	<-r.cql.started
	r.send(t, PtyTestTerminate, `"proc1"`)
	select {
	case rep := <-done:
		got := asJSON(t, rep[0].Payload)
		if rep[0].Channel != "pty:test-connection:req1" || got != `{"connected":false,"version":"","terminated":true,"requestID":"req1"}` {
			t.Fatalf("%s %s", rep[0].Channel, got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the test was not stopped")
	}
	r.h.mu.Lock()
	left := len(r.h.tests)
	r.h.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d tests left registered", left)
	}
}

func TestPtyTest_TerminateOfAnUnknownOrForeignIDDoesNothing(t *testing.T) {
	r := newCQLRig(t, nil)
	r.cql.blockTest = true
	done := make(chan struct{})
	go func() {
		_, _ = r.svc.Send(context.Background(), PtyTestConnection, json.RawMessage(testBody("")))
		close(done)
	}()
	<-r.cql.started
	r.send(t, PtyTestTerminate, `"other-process"`)
	// Another window's call with the right ID does not reach the test.
	if _, err := r.h.terminateTest(context.Background(), Call{Window: "elsewhere"}, "proc1"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("the test ended")
	case <-time.After(150 * time.Millisecond):
	}
	r.send(t, PtyTestTerminate, `"proc1"`)
	<-done
	for _, bad := range []string{`"a:b"`, `""`, `3`, `{"id":"x"}`} {
		if _, err := r.svc.Send(context.Background(), PtyTestTerminate, json.RawMessage(bad)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestPtyTest_LimitsAndDuplicates(t *testing.T) {
	r := newCQLRig(t, nil)
	r.cql.blockTest = true
	var wg sync.WaitGroup
	for i := 0; i < cqlMaxTests; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := string(rune('a' + i))
			_, _ = r.svc.Send(context.Background(), PtyTestConnection, json.RawMessage(
				`{"requestID":"r`+id+`","processID":"p`+id+`","host":"h","port":9042}`))
		}(i)
	}
	for i := 0; i < cqlMaxTests; i++ {
		<-r.cql.started
	}
	over := r.send(t, PtyTestConnection, `{"requestID":"rover","processID":"pover","host":"h","port":9042}`)
	if got := asJSON(t, over[0].Payload); !strings.Contains(got, "busy [busy]") {
		t.Fatalf("over the cap: %s", got)
	}
	dup := r.send(t, PtyTestConnection, `{"requestID":"rdup","processID":"pa","host":"h","port":9042}`)
	if got := asJSON(t, dup[0].Payload); !strings.Contains(got, "busy [busy]") {
		t.Fatalf("duplicate process: %s", got)
	}
	for i := 0; i < cqlMaxTests; i++ {
		r.send(t, PtyTestTerminate, `"p`+string(rune('a'+i))+`"`)
	}
	wg.Wait()
}

func TestPtyTest_SSHHopOpensAndClosesTheTunnel(t *testing.T) {
	r := newCQLRig(t, nil)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3", Datacenter: "dc1", Datacenters: []string{"dc1"}}
	body := testBody(`,"ssh":{"host":"bastion.example","port":22,"username":"tun","password":"Tunnel-Pw-1"}`)
	replies := r.send(t, PtyTestConnection, body)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) || strings.Contains(got, "Tunnel-Pw-1") {
		t.Fatalf("reply %s", got)
	}
	if len(r.tun.reqs) != 1 {
		t.Fatalf("tunnels opened: %d", len(r.tun.reqs))
	}
	o := r.tun.reqs[0]
	if o.Host != "bastion.example" || o.Port != 22 || o.Username != "tun" || o.Password != "Tunnel-Pw-1" || o.DstAddr != cqlHost || o.DstPort != 9042 {
		t.Fatalf("tunnel request %+v", o)
	}
	if r.cql.tests[0].TunnelID != "tun-1" {
		t.Fatalf("the service was not given the tunnel: %+v", r.cql.tests[0])
	}
	if len(r.tun.closed) != 1 || r.tun.closed[0] != "tun-1" {
		t.Fatalf("tunnel not closed: %v", r.tun.closed)
	}
}

func TestPtyTest_SSHFailureIsAnsweredAndTheNodeIsNotTried(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{sshtunnel.ErrAuth, "SSH authentication failed [ssh-auth]"},
		{sshtunnel.ErrHostKeyChanged, "the SSH host key changed [ssh-hostkey]"},
		{sshtunnel.ErrConnect, "the SSH server could not be reached [ssh-connect]"},
		{errors.New("ssh: handshake failed: bastion.example Tunnel-Pw-1"), "the request failed [failed]"},
	} {
		r := newCQLRig(t, nil)
		r.tun.err = c.err
		replies := r.send(t, PtyTestConnection, testBody(`,"ssh":{"host":"bastion.example","port":22,"username":"tun","password":"Tunnel-Pw-1"}`))
		got := asJSON(t, replies[0].Payload)
		if !strings.Contains(got, c.want) || strings.Contains(got, "bastion") || strings.Contains(got, "Tunnel-Pw-1") {
			t.Errorf("%v: %s", c.err, got)
		}
		if len(r.cql.tests) != 0 {
			t.Errorf("%v: the node was tried without a tunnel", c.err)
		}
	}
}

func TestPtyTest_StoredCredentialsStandInForEmptyOnes(t *testing.T) {
	src := fakeSource{conn: storedConnection{Secrets: map[string]string{"username": "enc:saved-user", "password": "enc:saved-pass"}}}
	r := newCQLRig(t, src)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3", Datacenters: []string{"dc1"}}
	body := `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"workspaceID":"ws1","connectionID":"conn1"}`
	r.send(t, PtyTestConnection, body)
	if got := r.cql.tests[0]; got.Username != "saved-user" || got.Password != "saved-pass" {
		t.Fatalf("credentials %+v", got)
	}
	// Typed credentials win and the store is not asked.
	r = newCQLRig(t, fakeSource{err: errors.New("must not be read")})
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, testBody(`,"workspaceID":"ws1","connectionID":"conn1"`))
	if got := r.cql.tests[0]; got.Username != cqlUser {
		t.Fatalf("typed credentials not used: %+v", got)
	}
	// A saved connection that cannot be read is answered, without the store's text.
	r = newCQLRig(t, fakeSource{err: ErrConnectionNotFound})
	replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"workspaceID":"ws1","connectionID":"conn1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "saved connection was not found [not-found]") {
		t.Fatalf("%s", got)
	}
}

// ---- sessions ----

const storedRC = "[connection]\nhostname = " + cqlHost + "\nport = 9142\nssl = true\n\n[ssl]\nvalidate = false\n"

func storedSource() fakeSource {
	return fakeSource{conn: storedConnection{
		CQLSHRC: storedRC,
		Secrets: map[string]string{"username": "enc:saved-user", "password": "enc:saved-pass"},
	}}
}

func TestPtyCreate_ReadsTheSavedConnectionAndAnswersOnTheStatusChannel(t *testing.T) {
	r := newCQLRig(t, storedSource())
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if len(replies) != 1 || replies[0].Channel != "pty:connection-status:conn1" {
		t.Fatalf("replies %+v", replies)
	}
	if got := asJSON(t, replies[0].Payload); got != `{"connected":true,"version":"4.1.3","data":null}` {
		t.Fatalf("status %s", got)
	}
	req := r.cql.connects[0]
	if req.Host != cqlHost || req.Port != 9142 || req.Username != "saved-user" || req.Password != "saved-pass" ||
		!req.SSL.Enabled || req.SSL.HostVerification || !req.SSL.InsecureSkipVerify || req.SecretsID != "" {
		t.Fatalf("connect request %+v", req)
	}
}

func TestPtyCreate_FailuresAreAnswered(t *testing.T) {
	cases := []struct {
		name string
		src  connectionSource
		edit func(*cqlRig)
		body string
		want string
	}{
		{"not found", fakeSource{err: ErrConnectionNotFound}, nil, `{"id":"conn1","workspaceID":"ws1"}`, "saved connection was not found [not-found]"},
		{"no host", fakeSource{conn: storedConnection{CQLSHRC: "[cql]\npagesize = 10\n"}}, nil, `{"id":"conn1","workspaceID":"ws1"}`, "no usable host [invalid]"},
		{"unreadable secrets", fakeSource{conn: storedConnection{CQLSHRC: storedRC, Secrets: map[string]string{"password": "plain"}}}, nil,
			`{"id":"conn1","workspaceID":"ws1"}`, "saved credentials are not available [credentials]"},
		{"auth", storedSource(), func(r *cqlRig) { r.cql.connectErr = cqlai.ErrAuth }, `{"id":"conn1","workspaceID":"ws1"}`, "authentication failed [auth]"},
		{"driver text", storedSource(), func(r *cqlRig) { r.cql.connectErr = errors.New("dial " + cqlHost + " " + cqlPass) },
			`{"id":"conn1","workspaceID":"ws1"}`, "the request failed [failed]"},
		{"unknown field", storedSource(), nil, `{"id":"conn1","workspaceID":"ws1","host":"x"}`, "not valid [invalid]"},
	}
	for _, c := range cases {
		r := newCQLRig(t, c.src)
		if c.edit != nil {
			c.edit(r)
		}
		replies := r.send(t, PtyCreate, c.body)
		got := asJSON(t, replies[0].Payload)
		if replies[0].Channel != "pty:connection-status:conn1" || !strings.Contains(got, `"connected":false`) || !strings.Contains(got, c.want) {
			t.Errorf("%s: %s %s", c.name, replies[0].Channel, got)
		}
		for _, secret := range []string{cqlHost, cqlPass, "saved-pass", "saved-user"} {
			if strings.Contains(got, secret) {
				t.Errorf("%s: reply echoes %q", c.name, secret)
			}
		}
		if _, ok := r.h.session(Call{Window: WindowMain}, "conn1"); ok {
			t.Errorf("%s: a failed create left a session", c.name)
		}
	}
	r := newCQLRig(t, storedSource())
	for _, body := range []string{`null`, `{}`, `{"id":"a:b","workspaceID":"w"}`, `{"id":"` + strings.Repeat("a", 65) + `"}`} {
		if _, err := r.svc.Send(context.Background(), PtyCreate, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestPtyCreate_StoredTunnelUsesTheDecryptedSSHSecrets(t *testing.T) {
	src := fakeSource{conn: storedConnection{
		CQLSHRC: storedRC,
		SSH:     &sshFile{Host: "bastion.example", Port: "2222", DstAddr: "10.1.1.1", DstPort: "9043"},
		Secrets: map[string]string{
			"username": "enc:u", "password": "enc:p", "sshUsername": "enc:tun", "sshPassword": "enc:tunpw",
			"sshPrivatekey": "enc:/home/me/.ssh/id_ed25519",
		},
	}}
	r := newCQLRig(t, src)
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatalf("%s", got)
	}
	o := r.tun.reqs[0]
	if o.Host != "bastion.example" || o.Port != 2222 || o.Username != "tun" || o.Password != "tunpw" ||
		o.DstAddr != "10.1.1.1" || o.DstPort != 9043 || o.PrivateKey != "" {
		t.Fatalf("tunnel %+v", o)
	}
	if r.cql.connects[0].TunnelID != "tun-1" {
		t.Fatalf("no tunnel in %+v", r.cql.connects[0])
	}
	r.send(t, PtyClose, `"conn1"`)
	if len(r.tun.closed) != 1 || len(r.cql.closed) != 1 {
		t.Fatalf("close: tunnels %v sessions %v", r.tun.closed, r.cql.closed)
	}

	// A key that is a path, with no reader for it and no password, cannot be used.
	delete(src.conn.Secrets, "sshPassword")
	r = newCQLRig(t, src)
	replies = r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "cannot be used, select it again [file]") || len(r.tun.reqs) != 0 {
		t.Fatalf("%s", got)
	}
	// A tunnel that opens and a node that does not: the tunnel is closed.
	src.conn.Secrets["sshPassword"] = "enc:tunpw"
	r = newCQLRig(t, src)
	r.cql.connectErr = cqlai.ErrConnect
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if len(r.tun.closed) != 1 {
		t.Fatalf("tunnel left open: %v", r.tun.closed)
	}
}

func TestPtyCreate_AgainReplacesTheSessionAndCloseCancelsAConnect(t *testing.T) {
	r := newCQLRig(t, storedSource())
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if len(r.cql.closed) != 1 || r.cql.closed[0] != "sess-b" {
		t.Fatalf("the first session was not closed: %v", r.cql.closed)
	}

	r = newCQLRig(t, storedSource())
	r.cql.blockConnect = true
	done := make(chan []Reply, 1)
	go func() {
		rep, _ := r.svc.Send(context.Background(), PtyCreate, json.RawMessage(`{"id":"conn1","workspaceID":"ws1"}`))
		done <- rep
	}()
	<-r.cql.started
	if got := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`); !strings.Contains(asJSON(t, got[0].Payload), "too many open sessions") {
		t.Fatalf("a second create while connecting: %s", asJSON(t, got[0].Payload))
	}
	r.send(t, PtyClose, `"conn1"`)
	select {
	case rep := <-done:
		if got := asJSON(t, rep[0].Payload); !strings.Contains(got, `"connected":false`) {
			t.Fatalf("%s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close did not cancel the connect")
	}
	if _, ok := r.h.session(Call{Window: WindowMain}, "conn1"); ok {
		t.Fatal("a canceled connect left a session")
	}
}

func TestPtyCreate_SessionCap(t *testing.T) {
	r := newCQLRig(t, storedSource())
	for i := 0; i < cqlMaxSessions; i++ {
		id := "c" + string(rune('a'+i))
		if got := asJSON(t, r.send(t, PtyCreate, `{"id":"`+id+`","workspaceID":"ws1"}`)[0].Payload); !strings.Contains(got, `"connected":true`) {
			t.Fatalf("%d: %s", i, got)
		}
	}
	if got := asJSON(t, r.send(t, PtyCreate, `{"id":"cz","workspaceID":"ws1"}`)[0].Payload); !strings.Contains(got, "too many open sessions [limit]") {
		t.Fatalf("over the cap: %s", got)
	}
	// Replacing a session of the same ID is not over the cap.
	if got := asJSON(t, r.send(t, PtyCreate, `{"id":"ca","workspaceID":"ws1"}`)[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatalf("replace at the cap: %s", got)
	}
}

// ---- statements ----

func openSession(t *testing.T, r *cqlRig) {
	t.Helper()
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
}

func TestPtyCommand_SelectIsAnOrderedTableWithPagingFields(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.execRes = cqlai.ExecuteResult{
		Columns: []cqlai.Column{{Name: "zeta", Type: "text"}, {Name: "alpha", Type: "int"}},
		Rows:    [][]any{{"a", 1}, {"b", 2}},
		Cursor:  "cur-1",
	}
	replies := r.send(t, PtyCommand, `{"id":"conn1","cmd":"select * from ks.t;","blockID":"blk1"}`)
	if replies[0].Channel != "pty:data:conn1" {
		t.Fatalf("channel %s", replies[0].Channel)
	}
	want := `{"output":{"success":true,"identifier":"SELECT","secondToken":"*","thirdToken":"from","allCompleted":false,` +
		`"data":{"rows":[{"zeta":"a","alpha":1},{"zeta":"b","alpha":2}],"hasMore":true,"queryId":"cur-1"}},"blockID":"blk1"}`
	if got := asJSON(t, replies[0].Payload); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	if e := r.cql.execs[0]; e.Statement != "select * from ks.t;" || e.PageSize != 100 {
		t.Fatalf("execute %+v", e)
	}
}

func TestPtyCommand_LastPageAndNonSelect(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.execRes = cqlai.ExecuteResult{Columns: []cqlai.Column{{Name: "a", Type: "int"}}, Rows: [][]any{{1}}}
	got := asJSON(t, r.send(t, PtyCommand, `{"id":"conn1","cmd":"SELECT a FROM t","blockID":"b"}`)[0].Payload)
	if !strings.Contains(got, `"allCompleted":true`) || !strings.Contains(got, `"hasMore":false`) || strings.Contains(got, "queryId") {
		t.Fatalf("last page: %s", got)
	}
	r.cql.execRes = cqlai.ExecuteResult{}
	got = asJSON(t, r.send(t, PtyCommand, `{"id":"conn1","cmd":"create table t (a int primary key)","blockID":"b"}`)[0].Payload)
	if !strings.Contains(got, `"identifier":"CREATE"`) || !strings.Contains(got, `"allCompleted":true`) || strings.Contains(got, "hasMore") || !strings.Contains(got, `"rows":[]`) {
		t.Fatalf("ddl: %s", got)
	}
}

func TestPtyCommand_ServerErrorsAreDataAndOtherFailuresAreFixedTexts(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.execRes = cqlai.ExecuteResult{Error: &cqlai.StatementError{Code: 8704, Message: "line 1:7 no viable alternative at input 'foo'"}}
	got := asJSON(t, r.send(t, PtyCommand, `{"id":"conn1","cmd":"foo bar","blockID":"b"}`)[0].Payload)
	if !strings.Contains(got, `"success":false`) || !strings.Contains(got, `"code":8704`) || !strings.Contains(got, "no viable alternative") {
		t.Fatalf("statement error: %s", got)
	}
	r.cql.execRes = cqlai.ExecuteResult{}
	r.cql.execErr = errors.New("write tcp " + cqlHost + ": broken pipe " + cqlPass)
	got = asJSON(t, r.send(t, PtyCommand, `{"id":"conn1","cmd":"select 1","blockID":"b"}`)[0].Payload)
	if !strings.Contains(got, "the request failed [failed]") || strings.Contains(got, cqlHost) || strings.Contains(got, cqlPass) {
		t.Fatalf("driver error: %s", got)
	}
	r.cql.execErr = cqlai.ErrBusy
	if got = asJSON(t, r.send(t, PtyCommand, `{"id":"conn1","cmd":"select 1","blockID":"b"}`)[0].Payload); !strings.Contains(got, "session is busy [busy]") {
		t.Fatalf("busy: %s", got)
	}
}

func TestPtyCommand_QuitIsSilentAndSourceAndEmptyAreRefused(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	for _, c := range []string{"quit", "EXIT;", "  exit  "} {
		if rep := r.send(t, PtyCommand, `{"id":"conn1","cmd":"`+c+`"}`); len(rep) != 0 {
			t.Errorf("%q answered", c)
		}
	}
	got0 := asJSON(t, r.send(t, PtyCommand, `{"id":"conn1","cmd":"   ","blockID":"b"}`)[0].Payload)
	if !strings.Contains(got0, `"success":false`) || !strings.Contains(got0, "not valid [invalid]") {
		t.Errorf("empty: %s", got0)
	}
	if len(r.cql.execs) != 0 {
		t.Fatal("a refused command reached the service")
	}
	// No session: answered, not dropped.
	got := asJSON(t, r.send(t, PtyCommand, `{"id":"nope","cmd":"select 1","blockID":"b"}`)[0].Payload)
	if !strings.Contains(got, "no such session [session]") {
		t.Fatalf("no session: %s", got)
	}
}

func TestPtyCommand_BadPayloads(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	for _, body := range []string{
		`null`, `{}`, `{"id":"a:b","cmd":"x"}`, `{"id":"conn1","cmd":"x","blockID":"a b"}`,
		`{"id":"conn1","cmd":"x","extra":true}`, `{"id":"conn1","cmd":7}`,
		`{"id":"conn1","cmd":"` + strings.Repeat("a", cqlMaxCommand) + `"}`,
	} {
		if _, err := r.svc.Send(context.Background(), PtyCommand, json.RawMessage(body)); err == nil {
			t.Errorf("%.60s accepted", body)
		}
	}
}

func TestPtyCommand_SessionsBelongToTheWindowThatMadeThem(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	res, err := r.h.command(context.Background(), Call{Window: "elsewhere"}, commandPayload{ID: "conn1", Cmd: "select 1", BlockID: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if got := asJSON(t, res.Replies[0].Payload); !strings.Contains(got, "no such session") || len(r.cql.execs) != 0 {
		t.Fatalf("%s", got)
	}
	if _, err := r.h.closeSession(context.Background(), Call{Window: "elsewhere"}, "conn1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.h.session(Call{Window: WindowMain}, "conn1"); !ok {
		t.Fatal("another window closed the session")
	}
}

func TestPtyFetchNextAndPaging(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.send(t, PtySetPaging, `{"id":"conn1","value":25}`)
	r.cql.nextRes = cqlai.ExecuteResult{Columns: []cqlai.Column{{Name: "a", Type: "int"}}, Rows: [][]any{{3}}}
	replies := r.send(t, PtyFetchNext, `{"id":"conn1","queryID":"cur-1","blockID":"b1","subOutputID":"s1"}`)
	got := asJSON(t, replies[0].Payload)
	want := `{"output":{"success":true,"identifier":"SELECT","allCompleted":true,"data":{"rows":[{"a":3}],"hasMore":false}},"blockID":"b1","subOutputID":"s1","fromNextPage":true}`
	if replies[0].Channel != "pty:data:conn1" || got != want || r.cql.nexts[0] != "cur-1" {
		t.Fatalf("%s %s", replies[0].Channel, got)
	}
	r.send(t, PtyCommand, `{"id":"conn1","cmd":"select 1","blockID":"b"}`)
	if r.cql.execs[len(r.cql.execs)-1].PageSize != 25 {
		t.Fatalf("page size %+v", r.cql.execs)
	}
	for _, body := range []string{`{"id":"conn1","queryID":"","blockID":"b","subOutputID":"s"}`, `{"id":"conn1","queryID":"c","blockID":"a b","subOutputID":"s"}`, `{"id":"conn1"}`} {
		if _, err := r.svc.Send(context.Background(), PtyFetchNext, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", body, err)
		}
	}
	for _, body := range []string{`{"id":"conn1","value":0}`, `{"id":"conn1","value":5001}`, `{"id":"x:y","value":5}`, `{"id":"conn1","value":"5"}`} {
		if _, err := r.svc.Send(context.Background(), PtySetPaging, json.RawMessage(body)); err == nil {
			t.Errorf("%s accepted", body)
		}
	}
}

func TestPtyGetInfo(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.execRes = cqlai.ExecuteResult{
		Columns: []cqlai.Column{{Name: "cluster_name", Type: "text"}, {Name: "data_center", Type: "text"}, {Name: "rack", Type: "text"}},
		Rows:    [][]any{{"Test Cluster", "dc1", "rack1"}},
	}
	v, err := r.svc.Invoke(context.Background(), PtyGetInfo, json.RawMessage(`"conn1"`))
	if err != nil {
		t.Fatal(err)
	}
	got := asJSON(t, v)
	for _, want := range []string{`"success":true`, `"clusterName":"Test Cluster"`, `"datacenter":"dc1"`, `"rack":"rack1"`, `"username":"saved-user"`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if strings.Contains(got, "saved-pass") || strings.Contains(got, "enc:") {
		t.Fatalf("password or ciphertext in %s", got)
	}
	v, _ = r.svc.Invoke(context.Background(), PtyGetInfo, json.RawMessage(`"nope"`))
	if asJSON(t, v) != `{"success":false}` {
		t.Fatalf("no session: %s", asJSON(t, v))
	}
	if _, err := r.svc.Invoke(context.Background(), PtyGetInfo, json.RawMessage(`"a:b"`)); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("%v", err)
	}
}

func TestPtyGetInfo_UsernameTypedInThePromptIsShown(t *testing.T) {
	r := newCQLRig(t, fakeSource{conn: storedConnection{CQLSHRC: storedRC}})
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":{"username":"typed-user","password":"typed-pass"}}`)
	r.cql.execRes = cqlai.ExecuteResult{Columns: []cqlai.Column{{Name: "cluster_name", Type: "text"}}, Rows: [][]any{{"c"}}}
	v, err := r.svc.Invoke(context.Background(), PtyGetInfo, json.RawMessage(`"conn1"`))
	if err != nil {
		t.Fatal(err)
	}
	got := asJSON(t, v)
	if !strings.Contains(got, `"username":"typed-user"`) || strings.Contains(got, "typed-pass") {
		t.Fatalf("%s", got)
	}
}

func TestPtyGetInfo_NoAuthenticationShowsNoUsername(t *testing.T) {
	r := newCQLRig(t, fakeSource{conn: storedConnection{CQLSHRC: storedRC}})
	openSession(t, r)
	r.cql.execRes = cqlai.ExecuteResult{Columns: []cqlai.Column{{Name: "cluster_name", Type: "text"}}, Rows: [][]any{{"c"}}}
	v, _ := r.svc.Invoke(context.Background(), PtyGetInfo, json.RawMessage(`"conn1"`))
	if got := asJSON(t, v); !strings.Contains(got, `"username":""`) {
		t.Fatalf("%s", got)
	}
}

func TestParseRC(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want rcTarget
		bad  bool
	}{
		{"defaults", "[connection]\nhostname = h1\n", rcTarget{Host: "h1", Port: 9042, Validate: true}, false},
		{"all", "; c\n# c\n[connection]\nHostname=h2\nport : 9142\nssl = TRUE\n[ssl]\nvalidate = False\n", rcTarget{Host: "h2", Port: 9142, TLS: true}, false},
		{"other section host ignored", "[cql]\nhostname = nope\n", rcTarget{}, true},
		{"empty", "", rcTarget{}, true},
		{"bad port", "[connection]\nhostname = h\nport = abc\n", rcTarget{}, true},
		{"timeouts", "[connection]\nhostname = h\nconnect_timeout = 7\nrequest_timeout = 12.5\n", rcTarget{Host: "h", Port: 9042, Validate: true, ConnectTimeout: 7, RequestTimeout: 13}, false},
		{"client_timeout is the request timeout", "[connection]\nhostname = h\nclient_timeout = 20\n", rcTarget{Host: "h", Port: 9042, Validate: true, RequestTimeout: 20}, false},
		{"request_timeout wins over client_timeout", "[connection]\nhostname = h\nrequest_timeout = 5\nclient_timeout = 20\n", rcTarget{Host: "h", Port: 9042, Validate: true, RequestTimeout: 5}, false},
		{"unusable timeouts are ignored", "[connection]\nhostname = h\nconnect_timeout = -1\nrequest_timeout = abc\nclient_timeout = 99999\n",
			rcTarget{Host: "h", Port: 9042, Validate: true, Ignored: []string{"connection.client_timeout", "connection.connect_timeout", "connection.request_timeout"}}, false},
		{"unsupported options are named", "[connection]\nhostname = h\nfoo = bar\n[ui]\ncolor = on\nfloat_precision = 5\n[cql]\nversion = 3.4.0\n[preconnect]\nx = y\n[other]\nk = v\n",
			rcTarget{Host: "h", Port: 9042, Validate: true, Ignored: []string{"connection.foo", "cql.version", "preconnect.x", "ui.color", "ui.float_precision"}}, false},
		{"odd option names are not echoed", "[connection]\nhostname = h\n[ui]\n/etc/passwd = 1\nAbC%s = 2\n", rcTarget{Host: "h", Port: 9042, Validate: true}, false},
		{"port range", "[connection]\nhostname = h\nport = 70000\n", rcTarget{}, true},
	}
	for _, c := range cases {
		got, err := parseRC(c.in)
		if (err != nil) != c.bad || (!c.bad && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
}

func TestFailureText_NeverPassesErrorTextThrough(t *testing.T) {
	for _, err := range []error{
		errors.New("secret " + cqlHost), cqlai.ErrExecute, cqlai.ErrNoTrace, cqlai.ErrNotFound, nil,
		sshtunnel.ErrHandshake, sshtunnel.ErrListen, sshtunnel.ErrNotFound, context.Canceled,
	} {
		got := failureText(err)
		if strings.Contains(got, cqlHost) || !strings.HasSuffix(got, "]") {
			t.Errorf("%v -> %q", err, got)
		}
	}
}

// With the real store and the real encryption: a connection saved through the
// connections channels is what pty:create opens, and what reaches the service
// is the decrypted credential, found nowhere in the answers.
func TestPtyCreate_WithTheRealStoreAndEncryption(t *testing.T) {
	rig := newConnRig(t)
	if _, err := rig.save(t, "Prod", "connection-real0001", map[string]string{"username": testUser, "password": testPassword}, ""); err != nil {
		t.Fatal(err)
	}
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: rig.dir}})
	if err != nil {
		t.Fatal(err)
	}
	f := files.NewService(mgr)
	store := &connectionStore{fs: f, ws: newWorkspaceStore(f), kc: keychain.NewService(rig.kc), enc: crypto.NewService(rig.mgr)}
	r := newCQLRig(t, store)
	r.h.crypto = crypto.NewService(rig.mgr)

	replies := r.send(t, PtyCreate, `{"id":"connection-real0001","workspaceID":"`+testWS+`"}`)
	got := asJSON(t, replies[0].Payload)
	if !strings.Contains(got, `"connected":true`) || strings.Contains(got, testPassword) || strings.Contains(got, testUser) {
		t.Fatalf("status %s", got)
	}
	req := r.cql.connects[0]
	if req.Host != "10.0.0.5" || req.Port != 9042 || req.Username != testUser || req.Password != testPassword {
		t.Fatalf("service got %+v", req)
	}

	// Another connection ID or workspace is not found, and says nothing else.
	for _, body := range []string{
		`{"id":"connection-other001","workspaceID":"` + testWS + `"}`,
		`{"id":"connection-real0001","workspaceID":"workspace-nope0000"}`,
	} {
		got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload)
		if !strings.Contains(got, `"connected":false`) || strings.Contains(got, testPassword) {
			t.Errorf("%s: %s", body, got)
		}
	}
}

// ---- the connection card: test by ID, tunnel close ----

const cardTestBody = `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1"}`

func TestPtyTest_SavedConnectionByIDReadsHostCredentialsAndTunnelFromTheStore(t *testing.T) {
	src := fakeSource{conn: storedConnection{
		CQLSHRC: storedRC,
		SSH:     &sshFile{Host: "bastion.example", Port: "2222"},
		Secrets: map[string]string{"username": "enc:saved-user", "password": "enc:saved-pass", "sshUsername": "enc:tun", "sshPassword": "enc:tunpw"},
	}}
	r := newCQLRig(t, src)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3", Datacenter: "dc1", Datacenters: []string{"dc1"}}
	replies := r.send(t, PtyTestConnection, cardTestBody)
	got := asJSON(t, replies[0].Payload)
	if !strings.Contains(got, `"connected":true`) || !strings.Contains(got, `"requestID":"req1"`) {
		t.Fatalf("reply %s", got)
	}
	for _, secret := range []string{"saved-pass", "tunpw", cqlHost, "bastion"} {
		if strings.Contains(got, secret) {
			t.Fatalf("reply carries %q: %s", secret, got)
		}
	}
	req := r.cql.tests[0]
	if req.Host != cqlHost || req.Port != 9142 || req.Username != "saved-user" || req.Password != "saved-pass" || req.TunnelID != "tun-1" || !req.SSL.Enabled {
		t.Fatalf("request %+v", req)
	}
	if o := r.tun.reqs[0]; o.Host != "bastion.example" || o.Port != 2222 || o.Username != "tun" || o.Password != "tunpw" || o.DstAddr != cqlHost || o.DstPort != 9142 {
		t.Fatalf("tunnel %+v", o)
	}
	if len(r.tun.closed) != 1 {
		t.Fatalf("the test's tunnel was left open: %v", r.tun.closed)
	}
}

func TestPtyTest_SavedConnectionByIDFailuresAreFixedTexts(t *testing.T) {
	for _, c := range []struct {
		name string
		src  connectionSource
		want string
	}{
		{"missing", fakeSource{err: ErrConnectionNotFound}, "saved connection was not found [not-found]"},
		{"no host", fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nport = 9042\n"}}, "no usable host [invalid]"},
		{"bad ciphertext", fakeSource{conn: storedConnection{CQLSHRC: storedRC, Secrets: map[string]string{"password": "plain"}}}, "saved credentials are not available [credentials]"},
		{"no store", nil, "saved credentials are not available [credentials]"},
	} {
		r := newCQLRig(t, c.src)
		replies := r.send(t, PtyTestConnection, cardTestBody)
		got := asJSON(t, replies[0].Payload)
		if !strings.Contains(got, c.want) || !strings.Contains(got, `"connected":false`) {
			t.Errorf("%s: %s", c.name, got)
		}
		if strings.Contains(got, cqlHost) || len(r.cql.tests) != 0 {
			t.Errorf("%s: host leaked or the node was tried: %s", c.name, got)
		}
	}
}

func TestPtyTest_SavedConnectionTunnelFailureIsAnsweredAndNothingIsLeftOpen(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: storedRC, SSH: &sshFile{Host: "bastion.example"}, Secrets: map[string]string{"sshPassword": "enc:tunpw"}}}
	r := newCQLRig(t, src)
	r.tun.err = sshtunnel.ErrAuth
	got := asJSON(t, r.send(t, PtyTestConnection, cardTestBody)[0].Payload)
	if !strings.Contains(got, "SSH authentication failed [ssh-auth]") || strings.Contains(got, "bastion") || len(r.cql.tests) != 0 {
		t.Fatalf("%s", got)
	}
}

func TestSSHTunnelClose_ClosesTheTunnelOfTheWindowsOwnSession(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: storedRC, SSH: &sshFile{Host: "bastion.example"}, Secrets: map[string]string{"sshPassword": "enc:tunpw"}}}
	r := newCQLRig(t, src)
	openSession(t, r)

	// Another window, a malformed ID and an unknown ID change nothing.
	if _, err := r.h.closeTunnelOf(context.Background(), Call{Window: "elsewhere"}, "conn1"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.closeTunnelOf(context.Background(), Call{Window: WindowMain}, "no/such id"); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("malformed ID: %v", err)
	}
	r.send(t, SSHTunnelClose, `"nope"`)
	if len(r.tun.closed) != 0 {
		t.Fatalf("closed %v", r.tun.closed)
	}

	r.send(t, SSHTunnelClose, `"conn1"`)
	if len(r.tun.closed) != 1 || r.tun.closed[0] != "tun-1" {
		t.Fatalf("tunnel not closed: %v", r.tun.closed)
	}
	// Once; closing the session afterwards does not close it a second time.
	r.send(t, SSHTunnelClose, `"conn1"`)
	r.send(t, PtyClose, `"conn1"`)
	if len(r.tun.closed) != 1 || len(r.cql.closed) != 1 {
		t.Fatalf("tunnels %v sessions %v", r.tun.closed, r.cql.closed)
	}
}

func TestSSHTunnelClose_RefusesOtherWindowsAndNonStrings(t *testing.T) {
	r := newCQLRig(t, storedSource())
	other := serviceOf(t, "elsewhere", r.h.entries())
	if _, err := other.Send(context.Background(), SSHTunnelClose, json.RawMessage(`"conn1"`)); err == nil {
		t.Fatal("a window other than the main one reached the channel")
	}
	for _, bad := range []string{`{"id":"conn1"}`, `42`, `null`, `""`, `"` + strings.Repeat("a", 65) + `"`} {
		if _, err := r.svc.Send(context.Background(), SSHTunnelClose, json.RawMessage(bad)); err == nil {
			t.Errorf("payload %s accepted", bad)
		}
	}
}

const sourceBody = `{"id":"conn1","cmd":"/home/u/secret/x.cql","blockID":"b","isSourceCommand":true,"stopOnError":true}`

func TestPtyCommand_SourceIsRefusedCompleteOnTheFileChannel(t *testing.T) {
	for name, withSession := range map[string]bool{"a session": true, "no session": false} {
		t.Run(name, func(t *testing.T) {
			r := newCQLRig(t, storedSource())
			if withSession {
				openSession(t, r)
			}
			rep := r.send(t, PtyCommand, sourceBody)
			if len(rep) != 1 || rep[0].Channel != "cql:file:execute:data:conn1" {
				t.Fatalf("replies %+v", rep)
			}
			got := asJSON(t, rep[0].Payload)
			want := `{"blockID":"b","output":{"cancelled":false,"errors":["running a file of CQL statements is not available in this build"],"isComplete":true,"statementsFailed":1,"statementsRun":0,"statementsTotal":0,"success":false}}`
			if got != want {
				t.Fatalf("\n got %s\nwant %s", got, want)
			}
			if strings.Contains(got, "/home/u") || strings.Contains(got, "x.cql") {
				t.Fatalf("the answer repeats the path: %s", got)
			}
			if len(r.cql.execs) != 0 {
				t.Fatal("a file run reached the service")
			}
		})
	}
}

func TestPtyStopSource_CancelsWhatTheSessionRunsAndAlwaysAnswers(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	r.cql.cancelRes = true
	rep := r.send(t, PtyStopSource, `"conn1"`)
	if len(rep) != 1 || rep[0].Channel != "pty:stop-source-execution:conn1" {
		t.Fatalf("replies %+v", rep)
	}
	if got := asJSON(t, rep[0].Payload); got != `{"output":{"success":true,"cancelled":true}}` {
		t.Fatalf("answer %s", got)
	}
	if len(r.cql.cancels) != 1 {
		t.Fatalf("cancels %v", r.cql.cancels)
	}
	// Nothing running: the same answer shape, cancelled false.
	r.cql.cancelRes = false
	if got := asJSON(t, r.send(t, PtyStopSource, `"conn1"`)[0].Payload); got != `{"output":{"success":true,"cancelled":false}}` {
		t.Fatalf("idle answer %s", got)
	}
	// An unknown session is answered the same and the service is not asked.
	before := len(r.cql.cancels)
	if got := asJSON(t, r.send(t, PtyStopSource, `"nope"`)[0].Payload); got != `{"output":{"success":true,"cancelled":false}}` {
		t.Fatalf("unknown answer %s", got)
	}
	if len(r.cql.cancels) != before {
		t.Fatal("an unknown session reached the service")
	}
}

func TestPtyStopSource_AWindowCannotStopAnotherWindowsSession(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	other := serviceOf(t, WindowIntro, r.h.entries())
	if _, err := other.Send(context.Background(), PtyStopSource, json.RawMessage(`"conn1"`)); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("err %v", err)
	}
	if len(r.cql.cancels) != 0 {
		t.Fatal("cancelled")
	}
}

func TestPtyStopSource_RefusesBadIDs(t *testing.T) {
	r := newCQLRig(t, storedSource())
	for _, body := range []string{`""`, `"a:b"`, `5`, `{"id":"x"}`, `null`, `"` + strings.Repeat("a", 65) + `"`} {
		if _, err := r.svc.Send(context.Background(), PtyStopSource, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestPtyQueryTracing_RefusesBadRequestIDs(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openSession(t, r)
	for _, body := range []string{
		`{"id":"a:b","connectionID":"conn1","sessionID":"abc"}`,
		`{"id":"r","connectionID":"c:1","sessionID":"abc"}`,
		`{"id":"","connectionID":"conn1","sessionID":"abc"}`,
		`{"id":"r","connectionID":"conn1","sessionID":"abc","x":1}`,
	} {
		if _, err := r.svc.Send(context.Background(), PtyQueryTracing, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", body, err)
		}
	}
	if r.cql.traceN != 0 {
		t.Fatal("the cluster was asked")
	}
}

func TestPtyCreate_AppliesTheTimeoutsAndNamesTheIgnoredOptions(t *testing.T) {
	rc := "[connection]\nhostname = " + cqlHost + "\nconnect_timeout = 7\nrequest_timeout = 40\n[ui]\nfloat_precision = 5\n[certfiles]\nglobal = /secret/path/ca.pem\n"
	r := newCQLRig(t, fakeSource{conn: storedConnection{CQLSHRC: rc}})
	lg := &fakeLogger{}
	r.h.logger = lg
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	req := r.cql.connects[0]
	if req.ConnectTimeoutSeconds != 7 || req.RequestTimeoutSeconds != 40 {
		t.Fatalf("timeouts %+v", req)
	}
	if len(lg.entries) != 1 || lg.entries[0].Log != "cqlsh.rc options not applied: certfiles.global, ui.float_precision" {
		t.Fatalf("log %+v", lg.entries)
	}
	if strings.Contains(lg.entries[0].Log, "/secret") || strings.Contains(lg.entries[0].Log, "ipc:") {
		t.Fatalf("log leaks %q", lg.entries[0].Log)
	}
}

func TestPtyCreate_AWorkingFileLogsNothingWhenAllOptionsAreApplied(t *testing.T) {
	r := newCQLRig(t, fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = " + cqlHost + "\n"}})
	lg := &fakeLogger{}
	r.h.logger = lg
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if len(lg.entries) != 0 {
		t.Fatalf("log %+v", lg.entries)
	}
}
