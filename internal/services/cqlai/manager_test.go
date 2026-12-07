package cqlai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConnect_HappyPath_ResolvesDefaults(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	r, err := m.Connect(context.Background(), ConnectRequest{Host: "Node1.Example", Username: "u", Password: testPass})
	if err != nil {
		t.Fatal(err)
	}
	if r.ID == "" || r.Version != "" && r.Version != "5.0.4" {
		t.Fatalf("result = %+v", r)
	}
	p := d.lastParams(t)
	if p.Host != "node1.example" || p.Port != 9042 || p.Consistency != "LOCAL_ONE" ||
		p.ConnectTimeout != 30*time.Second || p.RequestTimeout != 2*time.Minute || p.SSL.Enabled {
		t.Fatalf("params = %+v", p)
	}
	st, err := m.Status(context.Background(), r.ID)
	if err != nil || st.State != "idle" || st.Version != "5.0.4" {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestConnect_InvalidRequests(t *testing.T) {
	long := strings.Repeat("a", 300)
	tests := map[string]func(*ConnectRequest){
		"no host":           func(r *ConnectRequest) { r.Host = "" },
		"host with space":   func(r *ConnectRequest) { r.Host = "a b" },
		"host too long":     func(r *ConnectRequest) { r.Host = long },
		"port low":          func(r *ConnectRequest) { r.Port = -1 },
		"port high":         func(r *ConnectRequest) { r.Port = 70000 },
		"bad consistency":   func(r *ConnectRequest) { r.Consistency = "SERIAL" },
		"NUL in password":   func(r *ConnectRequest) { r.Password = "a\x00b" },
		"password too long": func(r *ConnectRequest) { r.Password = strings.Repeat("p", 5000) },
		"bad utf8 user":     func(r *ConnectRequest) { r.Username = "\xff" },
		"keyspace control":  func(r *ConnectRequest) { r.Keyspace = "a\nb" },
		"negative timeout":  func(r *ConnectRequest) { r.ConnectTimeoutSeconds = -1 },
		"negative request":  func(r *ConnectRequest) { r.RequestTimeoutSeconds = -1 },
		"secrets id slash":  func(r *ConnectRequest) { r.SecretsID = "a/b" },
		"tunnel id control": func(r *ConnectRequest) { r.TunnelID = "a\x01" },
		"ssl pem and grant": func(r *ConnectRequest) { r.SSL = SSLRequest{Enabled: true, CACert: "-----BEGIN X", CACertGrant: "g"} },
		"ssl not pem":       func(r *ConnectRequest) { r.SSL = SSLRequest{Enabled: true, CACert: "hello"} },
		"ssl cert w/o key":  func(r *ConnectRequest) { r.SSL = SSLRequest{Enabled: true, ClientCert: "-----BEGIN CERTIFICATE-----"} },
		"ssl pem too large": func(r *ConnectRequest) {
			r.SSL = SSLRequest{Enabled: true, CACert: "-----BEGIN " + strings.Repeat("x", 70000)}
		},
	}
	for name, mut := range tests {
		t.Run(name, func(t *testing.T) {
			d := &fakeDriver{}
			m := newTestManager(t, d)
			req := okReq()
			mut(&req)
			_, err := m.Connect(context.Background(), req)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
			if len(d.params) != 0 {
				t.Fatal("driver reached with an invalid request")
			}
		})
	}
}

func TestConnect_VaultPathUnsupported(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	req := okReq()
	req.VaultPath = "secret/data/cass"
	if _, err := m.Connect(context.Background(), req); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
	if len(d.params) != 0 {
		t.Fatal("driver reached")
	}
}

func TestConnect_Tunnel_UsesLoopbackAndLocalPort(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithTunnels(fakeTunnels{"t1": 40123}))
	req := okReq()
	req.Host, req.Port, req.TunnelID = testHost, 9142, "t1"
	if _, err := m.Connect(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if p := d.lastParams(t); p.Host != "127.0.0.1" || p.Port != 40123 {
		t.Fatalf("params = %+v", p)
	}
	req.TunnelID = "nope"
	if _, err := m.Connect(context.Background(), req); !errors.Is(err, ErrTunnel) {
		t.Fatalf("unknown tunnel: %v", err)
	}
	m2 := newTestManager(t, d)
	req.TunnelID = "t1"
	if _, err := m2.Connect(context.Background(), req); !errors.Is(err, ErrTunnel) {
		t.Fatalf("no tunnel source: %v", err)
	}
}

func TestConnect_SavedSecrets(t *testing.T) {
	sec := &fakeSecrets{entries: map[string]string{
		"c1":  `{"username":"saved","password":"savedpw"}`,
		"bad": `not json`,
	}}
	d := &fakeDriver{}
	m := newTestManager(t, d, WithSecrets(sec))

	r := ConnectRequest{Host: testHost, SecretsID: "c1"}
	if _, err := m.Connect(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if p := d.lastParams(t); p.Username != "saved" || p.Password != "savedpw" {
		t.Fatalf("params = %+v", p)
	}
	r.Username = "explicit"
	if _, err := m.Connect(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if p := d.lastParams(t); p.Username != "explicit" || p.Password != "savedpw" {
		t.Fatalf("explicit must win: %+v", p)
	}
	for _, id := range []string{"bad", "missing"} {
		_, err := m.Connect(context.Background(), ConnectRequest{Host: testHost, SecretsID: id})
		if !errors.Is(err, ErrCredentials) {
			t.Fatalf("%s: err = %v", id, err)
		}
		if strings.Contains(err.Error(), testPass) {
			t.Fatal("error leaks the store's text")
		}
	}
	m2 := newTestManager(t, d)
	if _, err := m2.Connect(context.Background(), ConnectRequest{Host: testHost, SecretsID: "c1"}); !errors.Is(err, ErrCredentials) {
		t.Fatalf("no secret source: %v", err)
	}
}

func TestConnect_NoSecretsLookupWhenCredentialsGiven(t *testing.T) {
	sec := &fakeSecrets{entries: map[string]string{"c1": `{"username":"x","password":"y"}`}}
	m := newTestManager(t, &fakeDriver{}, WithSecrets(sec))
	req := okReq()
	req.SecretsID = "c1"
	if _, err := m.Connect(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if len(sec.asked) != 0 {
		t.Fatalf("keychain read although credentials were given: %v", sec.asked)
	}
}

func TestConnect_SSL_PEMAndGrants(t *testing.T) {
	pem := "-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----\n"
	key := "-----BEGIN PRIVATE KEY-----\nxyz\n-----END PRIVATE KEY-----\n"
	d := &fakeDriver{}
	m := newTestManager(t, d, WithGrants(fakeGrants{"g-ca": pem, "g-bad": "no pem here"}))

	req := okReq()
	req.SSL = SSLRequest{Enabled: true, HostVerification: true, CACertGrant: "g-ca", ClientCert: pem, ClientKey: key}
	if _, err := m.Connect(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	p := d.lastParams(t)
	if !p.SSL.Enabled || !p.SSL.HostVerification || string(p.SSL.CACert) != pem ||
		string(p.SSL.ClientCert) != pem || string(p.SSL.ClientKey) != key {
		t.Fatalf("ssl = %+v", p.SSL)
	}

	// Disabled TLS drops any material.
	req.SSL = SSLRequest{Enabled: false, CACert: pem}
	if _, err := m.Connect(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if p := d.lastParams(t); p.SSL.Enabled || p.SSL.CACert != nil {
		t.Fatalf("ssl = %+v", p.SSL)
	}

	for _, g := range []string{"unknown", "g-bad"} {
		req.SSL = SSLRequest{Enabled: true, CACertGrant: g}
		if _, err := m.Connect(context.Background(), req); !errors.Is(err, ErrGrant) {
			t.Fatalf("grant %s: %v", g, err)
		}
	}
	m2 := newTestManager(t, d)
	req.SSL = SSLRequest{Enabled: true, CACertGrant: "g-ca"}
	if _, err := m2.Connect(context.Background(), req); !errors.Is(err, ErrGrant) {
		t.Fatalf("no grant reader: %v", err)
	}
}

func TestConnect_DriverError_Passed(t *testing.T) {
	d := &fakeDriver{open: func(context.Context, ConnectParams) (Session, error) { return nil, ErrAuth }}
	m := newTestManager(t, d)
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v", err)
	}
	// The slot is released.
	m.mu.Lock()
	n := m.connecting
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("connecting = %d", n)
	}
}

func TestConnect_MaxSessions(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxSessions: 2}))
	var ids []string
	for i := 0; i < 2; i++ {
		r, err := m.Connect(context.Background(), okReq())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrTooMany) {
		t.Fatalf("err = %v", err)
	}
	if err := m.Close(context.Background(), ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Connect(context.Background(), okReq()); err != nil {
		t.Fatalf("after close: %v", err)
	}
}

func TestConnect_Timeout_LateSessionIsClosed(t *testing.T) {
	release := make(chan struct{})
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		<-release // ignores ctx, like cqlai's constructor
		return d.add(&fakeSession{version: "5.0"}), nil
	}
	m := newTestManager(t, d, WithLimits(Limits{MaxTimeout: 50 * time.Millisecond, MaxSessions: 1}))
	_, err := m.Connect(context.Background(), okReq())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	// While the constructor runs it still holds the only session slot.
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrTooMany) {
		t.Fatalf("abandoned connect must keep its slot: %v", err)
	}
	close(release)
	waitFor(t, "late session closed", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.sessions) == 1 && d.sessions[0].closed.Load() == 1
	})
	waitFor(t, "slot released", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.connecting == 0 && len(m.sessions) == 0 && len(m.calls) == 0
	})
}

func TestConnect_CallerCancel(t *testing.T) {
	release := make(chan struct{})
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		<-release
		return d.add(&fakeSession{}), nil
	}
	m := newTestManager(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if _, err := m.Connect(ctx, okReq()); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	waitFor(t, "late session closed", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.sessions) == 1 && d.sessions[0].closed.Load() == 1
	})
	if _, err := m.Connect(canceled(), okReq()); !errors.Is(err, context.Canceled) {
		t.Fatalf("already canceled: %v", err)
	}
}

func canceled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestConnect_DriverPanic(t *testing.T) {
	d := &fakeDriver{open: func(context.Context, ConnectParams) (Session, error) { panic("boom " + testPass) }}
	m := newTestManager(t, d)
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrConnect) {
		t.Fatalf("err = %v", err)
	}
}

func TestConnect_MaxCalls(t *testing.T) {
	release := make(chan struct{})
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		<-release
		return d.add(&fakeSession{}), nil
	}
	m := newTestManager(t, d, WithLimits(Limits{MaxCalls: 1, MaxTimeout: 30 * time.Millisecond}))
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrTimeout) {
		t.Fatal(err)
	}
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrBusy) {
		t.Fatalf("second connect with the only call slot held: %v", err)
	}
	close(release)
}

func TestExecute_HappyPath_And_Cursors(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)

	var seen []PageRequest
	fs.query = func(_ context.Context, req PageRequest) (Page, error) {
		seen = append(seen, req)
		if req.PageState == nil {
			return Page{
				Columns: []Column{{"id", "int"}, {"name", "text"}}, Rows: [][]any{{1, "a"}, {2, "b"}},
				PageState: []byte("secret-page-state-1"), Keyspace: "ks", Warnings: []string{"w"},
			}, nil
		}
		return Page{Columns: []Column{{"id", "int"}}, Rows: [][]any{{3}}}, nil
	}
	res, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT * FROM t", Consistency: "quorum", Trace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || res.Cursor == "" || res.Keyspace != "ks" || len(res.Warnings) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if seen[0].PageSize != 100 || seen[0].Consistency != "QUORUM" || !seen[0].Trace {
		t.Fatalf("request = %+v", seen[0])
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "secret-page-state") || strings.Contains(string(b), "nextState") {
		t.Fatalf("page state leaves Go: %s", b)
	}

	res2, err := m.NextPage(context.Background(), id, res.Cursor, 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(seen[1].PageState) != "secret-page-state-1" || seen[1].Statement != "SELECT * FROM t" ||
		seen[1].Consistency != "QUORUM" || seen[1].Trace {
		t.Fatalf("next request = %+v", seen[1])
	}
	if res2.Cursor != "" || len(res2.Rows) != 1 {
		t.Fatalf("last page = %+v", res2)
	}
	if _, err := m.NextPage(context.Background(), id, res.Cursor, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cursor reuse: %v", err)
	}
}

func TestExecute_EmptyResult_HasNonNilSlices(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, _ := connect(t, m, d)
	res, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "USE ks"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"columns":[]`) || !strings.Contains(string(b), `"rows":[]`) {
		t.Fatalf("json = %s", b)
	}
}

func TestExecute_InvalidRequests(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxStatementBytes: 100}))
	id, fs := connect(t, m, d)
	fs.query = func(context.Context, PageRequest) (Page, error) { t.Fatal("reached the session"); return Page{}, nil }
	tests := map[string]ExecuteRequest{
		"empty":            {Statement: ""},
		"blank":            {Statement: " \n\t"},
		"too long":         {Statement: strings.Repeat("a", 101)},
		"NUL":              {Statement: "SELECT \x00"},
		"bad utf8":         {Statement: "SELECT \xff"},
		"bad consistency":  {Statement: "SELECT 1", Consistency: "MOST"},
		"negative page":    {Statement: "SELECT 1", PageSize: -1},
		"negative timeout": {Statement: "SELECT 1", TimeoutSeconds: -1},
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := m.Execute(context.Background(), id, req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if _, err := m.Execute(context.Background(), "unknown", ExecuteRequest{Statement: "SELECT 1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
	if _, err := m.NextPage(context.Background(), id, "", 0); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty cursor: %v", err)
	}
}

func TestExecute_PageSizeIsCapped(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxPageRows: 50}))
	id, fs := connect(t, m, d)
	var got int
	fs.query = func(_ context.Context, r PageRequest) (Page, error) { got = r.PageSize; return Page{}, nil }
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1", PageSize: 1_000_000}); err != nil {
		t.Fatal(err)
	}
	if got != 50 {
		t.Fatalf("page size = %d", got)
	}
}

func TestExecute_ResultCaps(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxPageRows: 3, MaxResultBytes: 200}))
	id, fs := connect(t, m, d)

	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Columns: []Column{{"a", "int"}}, Rows: [][]any{{1}, {2}, {3}, {4}}}, nil
	}
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}); !errors.Is(err, ErrResultTooLarge) {
		t.Fatalf("rows cap: %v", err)
	}
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Columns: []Column{{"a", "text"}}, Rows: [][]any{{strings.Repeat("x", 500)}}, PageState: []byte("s")}, nil
	}
	_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
	if !errors.Is(err, ErrResultTooLarge) {
		t.Fatalf("bytes cap: %v", err)
	}
	// An oversized page leaves no cursor and the session usable.
	if st, _ := m.Status(context.Background(), id); st.State != "idle" {
		t.Fatalf("state = %s", st.State)
	}
	m.mu.Lock()
	ss := m.sessions[id]
	m.mu.Unlock()
	if len(ss.cursors) != 0 {
		t.Fatal("cursor kept for a refused page")
	}
}

func TestExecute_WarningsAndErrorTextAreCapped(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	var w []string
	for i := 0; i < 40; i++ {
		w = append(w, strings.Repeat("w", 2000))
	}
	fs.query = func(context.Context, PageRequest) (Page, error) { return Page{Warnings: w}, nil }
	res, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
	if err != nil || len(res.Warnings) != 16 || len(res.Warnings[0]) != 512 {
		t.Fatalf("warnings = %d x %d, %v", len(res.Warnings), len(res.Warnings[0]), err)
	}
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{}, &StatementError{Code: 0x2200, Message: strings.Repeat("é", 2000)}
	}
	res, err = m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
	if err != nil || res.Error == nil || len(res.Error.Message) > 1024 || !validUTF8(res.Error.Message) {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func validUTF8(s string) bool { return strings.ToValidUTF8(s, "") == s }

func TestExecute_StatementErrorIsData(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{}, &StatementError{Code: 0x2000, Message: "line 1:7 no viable alternative at input 'FORM'"}
	}
	res, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT * FORM t"})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Error == nil || res.Error.Code != 0x2000 || !strings.Contains(res.Error.Message, "no viable") {
		t.Fatalf("result = %+v", res)
	}
	// The session is still usable.
	fs.query = func(context.Context, PageRequest) (Page, error) { return Page{}, nil }
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
}

func TestExecute_Timeout(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{ExecTimeout: 30 * time.Millisecond}))
	id, fs := connect(t, m, d)
	b := newBlocker()
	fs.query = b.query
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	waitFor(t, "session idle", func() bool { st, _ := m.Status(context.Background(), id); return st.State == "idle" })
}

func TestExecute_RequestTimeoutIsCapped(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxTimeout: 40 * time.Millisecond}))
	id, fs := connect(t, m, d)
	fs.query = newBlocker().query
	start := time.Now()
	_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1", TimeoutSeconds: 3600})
	if !errors.Is(err, ErrTimeout) || time.Since(start) > 2*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}

func TestCancel_AbortsRunningStatement(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	b := newBlocker()
	fs.query = b.query

	if ok, err := m.Cancel(context.Background(), id); err != nil || ok {
		t.Fatalf("idle cancel = %v, %v", ok, err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
		errc <- err
	}()
	<-b.started
	if st, _ := m.Status(context.Background(), id); st.State != "busy" {
		t.Fatalf("state = %s", st.State)
	}
	if ok, err := m.Cancel(context.Background(), id); err != nil || !ok {
		t.Fatalf("cancel = %v, %v", ok, err)
	}
	if err := <-errc; !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	waitFor(t, "idle", func() bool { st, _ := m.Status(context.Background(), id); return st.State == "idle" })
	fs.query = func(context.Context, PageRequest) (Page, error) { return Page{}, nil }
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}); err != nil {
		t.Fatalf("after cancel: %v", err)
	}
	if _, err := m.Cancel(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestExecute_CallerContextEnds(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.query = newBlocker().query
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := m.Execute(ctx, id, ExecuteRequest{Statement: "SELECT 1"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestExecute_BusySessionRefusesSecondCall(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	b := newBlocker()
	fs.query = b.query
	errc := make(chan error, 1)
	go func() {
		_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
		errc <- err
	}()
	<-b.started
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 2"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second execute: %v", err)
	}
	if _, err := m.Keyspaces(context.Background(), id); !errors.Is(err, ErrBusy) {
		t.Fatalf("metadata while busy: %v", err)
	}
	close(b.release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if fs.overlap.Load() {
		t.Fatal("two calls ran on one session at once")
	}
}

func TestCall_AbandonedDriverCallKeepsGateAndSlot(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MetadataTimeout: 30 * time.Millisecond, MaxCalls: 4}))
	id, fs := connect(t, m, d)
	b := newBlocker()
	fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { // ignores ctx
		b.started <- struct{}{}
		<-b.release
		return nil, nil
	}
	if _, err := m.Keyspaces(context.Background(), id); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	<-b.started
	if len(m.calls) != 1 {
		t.Fatalf("calls in flight = %d", len(m.calls))
	}
	if _, err := m.Tables(context.Background(), id, "ks"); !errors.Is(err, ErrBusy) {
		t.Fatalf("the abandoned call must still hold the session: %v", err)
	}
	close(b.release)
	waitFor(t, "slot and gate released", func() bool {
		st, _ := m.Status(context.Background(), id)
		return st.State == "idle" && len(m.calls) == 0
	})
	if fs.overlap.Load() {
		t.Fatal("overlapping calls")
	}
}

func TestCall_PanicBecomesErrExecute_AndReleasesGate(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.query = func(context.Context, PageRequest) (Page, error) { panic("gocql: NULL " + testPass) }
	_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
	if !errors.Is(err, ErrExecute) || strings.Contains(err.Error(), testPass) {
		t.Fatalf("err = %v", err)
	}
	fs.query = nil
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}); err != nil {
		t.Fatalf("after panic: %v", err)
	}
}

func TestCursors_AreBounded_OldestDropped(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxCursors: 2}))
	id, fs := connect(t, m, d)
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Rows: [][]any{{1}}, PageState: []byte("s")}, nil
	}
	var cur []string
	for i := 0; i < 3; i++ {
		r, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: fmt.Sprintf("SELECT %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		cur = append(cur, r.Cursor)
	}
	if _, err := m.NextPage(context.Background(), id, cur[0], 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest cursor survived: %v", err)
	}
	if _, err := m.NextPage(context.Background(), id, cur[2], 0); err != nil {
		t.Fatalf("newest cursor: %v", err)
	}
	m.mu.Lock()
	ss := m.sessions[id]
	m.mu.Unlock()
	if len(ss.cursors) > 2 || len(ss.order) > 2 {
		t.Fatalf("cursors = %d, order = %d", len(ss.cursors), len(ss.order))
	}
}

func TestClose_AbortsRunningStatement_AndClosesOnce(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	b := newBlocker()
	fs.query = b.query
	errc := make(chan error, 1)
	go func() {
		_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
		errc <- err
	}()
	<-b.started
	if err := m.Close(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v", err)
	}
	// The call's goroutine closes the driver session once the driver returns.
	waitFor(t, "driver session closed", func() bool { return fs.closed.Load() >= 1 })
	if fs.closed.Load() != 1 {
		t.Fatalf("closed %d times", fs.closed.Load())
	}
	if err := m.Close(context.Background(), id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second close: %v", err)
	}
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("execute after close: %v", err)
	}
}

func TestCloseAll_And_Shutdown(t *testing.T) {
	d := &fakeDriver{}
	m := NewManager(d)
	for i := 0; i < 3; i++ {
		if _, err := m.Connect(context.Background(), okReq()); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.CloseAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if d.session(i).closed.Load() != 1 {
			t.Fatalf("session %d closed %d times", i, d.session(i).closed.Load())
		}
	}
	// Usable after CloseAll, refused after Shutdown.
	if _, err := m.Connect(context.Background(), okReq()); err != nil {
		t.Fatal(err)
	}
	m.Shutdown()
	m.Shutdown()
	if d.session(3).closed.Load() != 1 {
		t.Fatal("Shutdown did not close the session")
	}
	if _, err := m.Connect(context.Background(), okReq()); !errors.Is(err, ErrClosed) {
		t.Fatalf("connect after shutdown: %v", err)
	}
	if _, err := m.Status(context.Background(), "x"); !errors.Is(err, ErrClosed) {
		t.Fatalf("status after shutdown: %v", err)
	}
}

func TestShutdown_WhileConnecting_ClosesLateSession(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		close(started)
		<-release
		return d.add(&fakeSession{}), nil
	}
	m := NewManager(d)
	errc := make(chan error, 1)
	go func() {
		_, err := m.Connect(context.Background(), okReq())
		errc <- err
	}()
	<-started
	m.Shutdown()
	close(release)
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	if d.session(0).closed.Load() != 1 {
		t.Fatal("late session not closed")
	}
}

func TestMetadata_HappyPath(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) {
		return []KeyspaceInfo{{Name: "ks", Replication: map[string]string{"class": "SimpleStrategy"}}}, nil
	}
	fs.tables = func(_ context.Context, ks string) ([]TableSummary, error) {
		return []TableSummary{{Name: ks + "_t"}}, nil
	}
	fs.objects = func(context.Context, string) (map[string][]string, error) {
		return map[string][]string{"views": {"v"}}, nil
	}
	fs.table = func(_ context.Context, ks, tb string) (TableDetail, error) {
		return TableDetail{Keyspace: ks, Name: tb, Columns: []ColumnInfo{{Name: "id"}}}, nil
	}
	fs.ddl = func(_ context.Context, kind, ks, name string) (string, error) {
		return "CREATE " + kind + " " + ks + "." + name, nil
	}
	fs.trace = func(context.Context) (Trace, error) {
		return Trace{Headers: []string{"Event"}, Rows: [][]string{{"a"}}}, nil
	}
	ctx := context.Background()

	if r, err := m.Keyspaces(ctx, id); err != nil || len(r) != 1 || r[0].Name != "ks" {
		t.Fatalf("keyspaces = %v, %v", r, err)
	}
	if r, err := m.Tables(ctx, id, "ks"); err != nil || r[0].Name != "ks_t" {
		t.Fatalf("tables = %v, %v", r, err)
	}
	if r, err := m.Objects(ctx, id, "ks"); err != nil || r["views"][0] != "v" {
		t.Fatalf("objects = %v, %v", r, err)
	}
	if r, err := m.Table(ctx, id, "ks", "t"); err != nil || r.Name != "t" {
		t.Fatalf("table = %v, %v", r, err)
	}
	if r, err := m.DDL(ctx, id, "views", "ks", "v"); err != nil || r != "CREATE views ks.v" {
		t.Fatalf("ddl = %q, %v", r, err)
	}
	if r, err := m.Trace(ctx, id); err != nil || len(r.Rows) != 1 {
		t.Fatalf("trace = %v, %v", r, err)
	}
}

func TestMetadata_InvalidInput(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, _ := connect(t, m, d)
	ctx := context.Background()
	bad := []string{"", "a\nb", strings.Repeat("k", 300), "\xff"}
	for _, n := range bad {
		if _, err := m.Tables(ctx, id, n); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("Tables(%q): %v", n, err)
		}
		if _, err := m.Objects(ctx, id, n); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("Objects(%q): %v", n, err)
		}
		if _, err := m.Table(ctx, id, "ks", n); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("Table(%q): %v", n, err)
		}
		if _, err := m.DDL(ctx, id, "views", n, "v"); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("DDL ks %q: %v", n, err)
		}
	}
	for _, kind := range []string{"", "keyspace ", "views;drop", "Tables"} {
		if _, err := m.DDL(ctx, id, kind, "ks", "v"); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("DDL kind %q: %v", kind, err)
		}
	}
	// Each kind takes exactly the fields it needs.
	for _, c := range []struct{ kind, ks, name string }{
		{"cluster", "ks", ""}, {"cluster", "", "x"}, {"keyspace", "", ""}, {"keyspace", "ks", "x"},
		{"tables", "ks", ""}, {"tables", "", "t"}, {"views", "", ""},
	} {
		if _, err := m.DDL(ctx, id, c.kind, c.ks, c.name); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("DDL %+v: %v", c, err)
		}
	}
	for _, c := range []struct{ kind, ks, name string }{
		{"cluster", "", ""}, {"keyspace", "ks", ""}, {"tables", "ks", "t"}, {"triggers", "ks", "t.trg"},
	} {
		if _, err := m.DDL(ctx, id, c.kind, c.ks, c.name); err != nil {
			t.Fatalf("DDL %+v: %v", c, err)
		}
	}
	// Names are what Cassandra allows unquoted; nothing else reaches the driver.
	if _, err := m.Tables(ctx, id, "My_Keyspace1"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"My Keyspace", "ks\"", "ks;DROP", "k-s", "ks.t", "ké", "sh\xffop", "a\nb"} {
		if _, err := m.Tables(ctx, id, bad); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("Tables(%q): %v", bad, err)
		}
		if _, err := m.Table(ctx, id, "ks", bad); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("Table(%q): %v", bad, err)
		}
	}
	// A trigger is table.trigger, any other object a bare name.
	for _, c := range []struct{ kind, name string }{
		{"triggers", "t"}, {"triggers", ".trg"}, {"triggers", "t."}, {"triggers", "a.b.c"}, {"triggers", "t.tr g"},
		{"tables", "t.trg"}, {"views", "v 1"}, {"functions", "f(int)"},
	} {
		if _, err := m.DDL(ctx, id, c.kind, "ks", c.name); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("DDL %+v: %v", c, err)
		}
	}
}

func TestMetadata_ListsAreCapped(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxListItems: 5}))
	id, fs := connect(t, m, d)
	fs.tables = func(context.Context, string) ([]TableSummary, error) { return make([]TableSummary, 100), nil }
	fs.ddl = func(context.Context, string, string, string) (string, error) {
		return strings.Repeat("d", 2<<20), nil
	}
	if r, err := m.Tables(context.Background(), id, "ks"); err != nil || len(r) != 5 {
		t.Fatalf("len = %d, %v", len(r), err)
	}
	if r, err := m.DDL(context.Background(), id, "views", "ks", "v"); err != nil || len(r) != 1<<20 {
		t.Fatalf("ddl len = %d, %v", len(r), err)
	}
}

func TestMetadata_DriverErrors(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.trace = func(context.Context) (Trace, error) { return Trace{}, ErrNoTrace }
	if _, err := m.Trace(context.Background(), id); !errors.Is(err, ErrNoTrace) {
		t.Fatalf("err = %v", err)
	}
	fs.tables = func(context.Context, string) ([]TableSummary, error) {
		return nil, errors.New("read from " + testHost + ": " + testPass)
	}
	_, err := NewService(m).Tables(context.Background(), id, "ks")
	if err != ErrExecute {
		t.Fatalf("service err = %v, want the bare sentinel", err)
	}
}

func TestConcurrentUse_Race(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxSessions: 8, MaxCalls: 64}))
	for i := 0; i < 8; i++ {
		if _, err := m.Connect(context.Background(), okReq()); err != nil {
			t.Fatal(err)
		}
	}
	m.mu.Lock()
	var ids []string
	for id, ss := range m.sessions {
		ids = append(ids, id)
		ss.s.(*fakeSession).query = func(ctx context.Context, r PageRequest) (Page, error) {
			time.Sleep(time.Millisecond)
			return Page{Rows: [][]any{{1}}, PageState: []byte("s")}, nil
		}
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			id := ids[g%len(ids)]
			for i := 0; i < 20; i++ {
				ctx := context.Background()
				switch (g + i) % 5 {
				case 0, 1:
					r, err := m.Execute(ctx, id, ExecuteRequest{Statement: "SELECT 1"})
					if err == nil && r.Cursor != "" {
						_, _ = m.NextPage(ctx, id, r.Cursor, 0)
					}
				case 2:
					_, _ = m.Cancel(ctx, id)
				case 3:
					_, _ = m.Status(ctx, id)
					_, _ = m.Keyspaces(ctx, id)
				case 4:
					if g%8 == 0 && i == 19 {
						_ = m.Close(ctx, id)
					}
				}
			}
		}(g)
	}
	wg.Wait()
	m.mu.Lock()
	for _, ss := range m.sessions {
		if ss.s.(*fakeSession).overlap.Load() {
			t.Error("overlapping calls on one session")
		}
	}
	m.mu.Unlock()
	m.Shutdown()
	waitFor(t, "calls drained", func() bool { return len(m.calls) == 0 })
	for i := 0; i < 8; i++ {
		if n := d.session(i).closed.Load(); n != 1 {
			t.Errorf("session %d closed %d times", i, n)
		}
	}
}

func TestConcurrentConnect_RespectsCap(t *testing.T) {
	d := &fakeDriver{open: func(context.Context, ConnectParams) (Session, error) {
		time.Sleep(5 * time.Millisecond)
		return &fakeSession{}, nil
	}}
	m := newTestManager(t, d, WithLimits(Limits{MaxSessions: 3, MaxCalls: 64}))
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, tooMany := 0, 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.Connect(context.Background(), okReq())
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrTooMany):
				tooMany++
			default:
				t.Errorf("err = %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 3 || tooMany != 17 {
		t.Fatalf("ok = %d, tooMany = %d", ok, tooMany)
	}
}

func TestNextPage_FailureKeepsTheCursor(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithLimits(Limits{MaxResultBytes: 100, ExecTimeout: 50 * time.Millisecond}))
	id, fs := connect(t, m, d)
	fs.query = func(_ context.Context, r PageRequest) (Page, error) {
		if r.PageState == nil {
			return Page{Rows: [][]any{{1}}, PageState: []byte("s1")}, nil
		}
		return Page{Rows: [][]any{{1}}}, nil
	}
	first, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
	if err != nil {
		t.Fatal(err)
	}

	// Busy: another call holds the session.
	b := newBlocker()
	fs.keyspaces = func(ctx context.Context) ([]KeyspaceInfo, error) {
		_, err := b.query(ctx, PageRequest{})
		return nil, err
	}
	go func() { _, _ = m.Keyspaces(context.Background(), id) }()
	<-b.started
	if _, err := m.NextPage(context.Background(), id, first.Cursor, 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}
	close(b.release)
	waitFor(t, "idle", func() bool { st, _ := m.Status(context.Background(), id); return st.State == "idle" })

	// Too large, statement error, timeout: each leaves the cursor in place.
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Rows: [][]any{{strings.Repeat("x", 500)}}}, nil
	}
	if _, err := m.NextPage(context.Background(), id, first.Cursor, 0); !errors.Is(err, ErrResultTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{}, &StatementError{Code: 1, Message: "boom"}
	}
	if r, err := m.NextPage(context.Background(), id, first.Cursor, 0); err != nil || r.Error == nil {
		t.Fatalf("statement error: %+v, %v", r, err)
	}
	fs.query = newBlocker().query
	if _, err := m.NextPage(context.Background(), id, first.Cursor, 0); !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout: %v", err)
	}
	waitFor(t, "idle", func() bool { st, _ := m.Status(context.Background(), id); return st.State == "idle" })
	fs.query = func(context.Context, PageRequest) (Page, error) { return Page{Rows: [][]any{{2}}}, nil }
	if r, err := m.NextPage(context.Background(), id, first.Cursor, 0); err != nil || len(r.Rows) != 1 {
		t.Fatalf("after failures: %+v, %v", r, err)
	}
	if _, err := m.NextPage(context.Background(), id, first.Cursor, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a delivered page uses the cursor up: %v", err)
	}
}

func TestUseKeyspace(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	var got string
	fs.use = func(_ context.Context, ks string) error { got = ks; return nil }
	if err := m.UseKeyspace(context.Background(), id, "My_Ks"); err != nil || got != "My_Ks" {
		t.Fatalf("got %q, %v", got, err)
	}
	if err := m.UseKeyspace(context.Background(), id, ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := m.UseKeyspace(context.Background(), id, "a\nb"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid: %v", err)
	}
	// A failed reconnect leaves nothing usable: the session is dropped.
	fs.use = func(context.Context, string) error { return ErrConnect }
	if err := m.UseKeyspace(context.Background(), id, "ks"); !errors.Is(err, ErrConnect) {
		t.Fatalf("err = %v", err)
	}
	if _, err := m.Status(context.Background(), id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session kept after a failed USE: %v", err)
	}
	if fs.closed.Load() != 1 {
		t.Fatalf("closed %d times", fs.closed.Load())
	}
}

func TestTestConnection(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	r, err := m.TestConnection(context.Background(), okReq())
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "5.0.4" || r.Datacenter != "dc1" || len(r.Datacenters) != 2 {
		t.Fatalf("result = %+v", r)
	}
	if d.session(0).closed.Load() != 1 {
		t.Fatal("the test session was not closed")
	}
	m.mu.Lock()
	n := len(m.sessions)
	m.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d sessions left", n)
	}

	d.open = func(context.Context, ConnectParams) (Session, error) {
		return d.add(&fakeSession{info: func(context.Context) (Info, error) { return Info{}, errors.New("x " + testPass) }}), nil
	}
	if _, err := m.TestConnection(context.Background(), okReq()); !errors.Is(err, ErrExecute) && err == nil {
		t.Fatalf("err = %v", err)
	}
	if d.session(1).closed.Load() != 1 {
		t.Fatal("failed test left its session open")
	}
	if _, err := m.TestConnection(context.Background(), ConnectRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid: %v", err)
	}
}

const testTraceID = "8f1a6b40-0000-11ef-8000-0242ac110002"

func TestQueryTrace_ReadsBoundedEventsOfAValidID(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	var asked []string
	fs.qtrace = func(_ context.Context, traceID string) (QueryTrace, error) {
		asked = append(asked, traceID)
		t := QueryTrace{Session: TraceSession{SessionID: "other", Coordinator: strings.Repeat("c", 5000)}}
		for i := 0; i < maxTraceEvents+50; i++ {
			t.Events = append(t.Events, TraceEvent{Activity: strings.Repeat("a", 9000), SessionID: "other"})
		}
		return t, nil
	}
	got, err := m.QueryTrace(context.Background(), id, strings.ToUpper(testTraceID))
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != testTraceID {
		t.Fatalf("driver asked for %v", asked)
	}
	if len(got.Events) != maxTraceEvents || len(got.Events[0].Activity) != maxTraceText ||
		got.Session.SessionID != testTraceID || got.Events[0].SessionID != testTraceID || len(got.Session.Coordinator) != maxNameBytes {
		t.Fatalf("result not bounded: %d events, %d activity bytes, session %q", len(got.Events), len(got.Events[0].Activity), got.Session.SessionID)
	}
}

func TestQueryTrace_RefusesWhatIsNotAUUID(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.qtrace = func(context.Context, string) (QueryTrace, error) {
		t.Fatal("the driver must not be asked")
		return QueryTrace{}, nil
	}
	for _, bad := range []string{"", "ab", testTraceID + "x", "' OR 1=1 --", "8f1a6b40000011ef800002420ac110002", "8f1a6b40-0000-11ef-8000-0242ac11000g", testTraceID + "\n"} {
		if _, err := m.QueryTrace(context.Background(), id, bad); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("%q: err = %v", bad, err)
		}
	}
	if _, err := m.QueryTrace(context.Background(), "nope", testTraceID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestQueryTrace_NoTraceAndDriverFailure(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	if _, err := m.QueryTrace(context.Background(), id, testTraceID); !errors.Is(err, ErrNoTrace) {
		t.Fatalf("no trace: %v", err)
	}
	fs.qtrace = func(context.Context, string) (QueryTrace, error) { return QueryTrace{}, ErrExecute }
	if _, err := m.QueryTrace(context.Background(), id, testTraceID); !errors.Is(err, ErrExecute) {
		t.Fatalf("failure: %v", err)
	}
}

func TestExecute_CarriesTheTraceSessionOfAValidID(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	traceID := strings.ToUpper(testTraceID)
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Columns: []Column{{"id", "int"}}, Rows: [][]any{{1}}, TraceID: traceID}, nil
	}
	res, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT id FROM t", Trace: true})
	if err != nil || res.TraceID != testTraceID {
		t.Fatalf("trace id = %q, %v", res.TraceID, err)
	}
	traceID = "not a uuid"
	res, err = m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT id FROM t", Trace: true})
	if err != nil || res.TraceID != "" {
		t.Fatalf("trace id = %q, %v", res.TraceID, err)
	}
}
