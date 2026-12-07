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

// lateUse is a keyspace switch the driver cannot cancel: it blocks until
// released, then swaps the inner session handle, as cqlai's SetKeyspace does.
type lateUse struct {
	started chan struct{}
	release chan struct{}
	fs      *fakeSession
}

func newLateUse(fs *fakeSession) *lateUse {
	u := &lateUse{started: make(chan struct{}, 4), release: make(chan struct{}), fs: fs}
	fs.use = func(context.Context, string) error {
		u.started <- struct{}{}
		<-u.release
		fs.handle = new(int) // the late session; an unsynchronised write
		return nil
	}
	return u
}

func (u *lateUse) finish(t *testing.T) {
	t.Helper()
	close(u.release)
	waitFor(t, "late session closed", func() bool { return u.fs.closed.Load() >= 1 })
	// Give a stray second Close the chance to show.
	time.Sleep(10 * time.Millisecond)
	if n := u.fs.closed.Load(); n != 1 {
		t.Fatalf("driver session closed %d times, want 1", n)
	}
	if u.fs.closeDuringCall.Load() {
		t.Fatal("the driver session was closed while the switch was still running")
	}
}

func TestUseKeyspace_LateSession_ClosedByTheCall(t *testing.T) {
	steps := []struct {
		name  string
		limit Limits
		stop  func(t *testing.T, m *Manager, id string, errc <-chan error) error
	}{
		{"timeout", Limits{ConnectTimeout: 30 * time.Millisecond}, func(t *testing.T, m *Manager, id string, errc <-chan error) error {
			return <-errc
		}},
		{"cancel", Limits{}, func(t *testing.T, m *Manager, id string, errc <-chan error) error {
			if ok, err := m.Cancel(context.Background(), id); err != nil || !ok {
				t.Fatalf("Cancel = %v, %v", ok, err)
			}
			return <-errc
		}},
		{"close", Limits{}, func(t *testing.T, m *Manager, id string, errc <-chan error) error {
			if err := m.Close(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			return <-errc
		}},
		{"shutdown", Limits{}, func(t *testing.T, m *Manager, id string, errc <-chan error) error {
			m.Shutdown()
			return <-errc
		}},
		{"close all", Limits{}, func(t *testing.T, m *Manager, id string, errc <-chan error) error {
			if err := m.CloseAll(context.Background()); err != nil {
				t.Fatal(err)
			}
			return <-errc
		}},
	}
	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDriver{}
			m := newTestManager(t, d, WithLimits(tc.limit))
			id, fs := connect(t, m, d)
			u := newLateUse(fs)
			errc := make(chan error, 1)
			go func() { errc <- m.UseKeyspace(context.Background(), id, "shop") }()
			<-u.started

			err := tc.stop(t, m, id, errc)
			if err == nil {
				t.Fatal("UseKeyspace succeeded although it was stopped")
			}
			// The switch is still inside the driver: nothing may close the
			// session yet, and the call still holds its slot.
			if n := fs.closed.Load(); n != 0 {
				t.Fatalf("session closed %d times while the switch ran", n)
			}
			if len(m.calls) != 1 {
				t.Fatalf("call slots in use = %d, want 1", len(m.calls))
			}
			if _, err := m.Status(context.Background(), id); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrClosed) {
				t.Fatalf("session still reachable: %v", err)
			}

			u.finish(t)
			waitFor(t, "call slot freed", func() bool { return len(m.calls) == 0 })
		})
	}
}

func TestUseKeyspace_Success_KeepsTheSessionOpen(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.use = func(context.Context, string) error { fs.handle = new(int); return nil }
	if err := m.UseKeyspace(context.Background(), id, "shop"); err != nil {
		t.Fatal(err)
	}
	if fs.closed.Load() != 0 {
		t.Fatal("a successful switch closed the session")
	}
	m.Shutdown()
	if fs.closed.Load() != 1 {
		t.Fatalf("closed %d times", fs.closed.Load())
	}
}

func TestShutdown_RunningQuery_ClosesAfterTheDriverReturns(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	b := newBlocker()
	fs.query = b.deaf
	errc := make(chan error, 1)
	go func() {
		_, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
		errc <- err
	}()
	<-b.started
	m.Shutdown()
	<-errc
	if fs.closed.Load() != 0 {
		t.Fatal("closed under a running call")
	}
	close(b.release)
	waitFor(t, "closed", func() bool { return fs.closed.Load() == 1 })
	if fs.closeDuringCall.Load() {
		t.Fatal("closed while the call was in flight")
	}
	waitFor(t, "slot freed", func() bool { return len(m.calls) == 0 })
}

func TestUseKeyspace_Success_DropsCursors(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Rows: [][]any{{1}}, PageState: []byte("state")}, nil
	}
	first, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT * FROM t"})
	if err != nil || first.Cursor == "" {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	if err := m.UseKeyspace(context.Background(), id, "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.NextPage(context.Background(), id, first.Cursor, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a cursor of the old keyspace survived: %v", err)
	}
	m.mu.Lock()
	ss := m.sessions[id]
	m.mu.Unlock()
	ss.mu.Lock()
	n, o := len(ss.cursors), len(ss.order)
	ss.mu.Unlock()
	if n != 0 || o != 0 {
		t.Fatalf("cursors = %d, order = %d", n, o)
	}
	// Cursors made after the switch work.
	second, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT * FROM t"})
	if err != nil || second.Cursor == "" {
		t.Fatalf("second: %+v, %v", second, err)
	}
	if _, err := m.NextPage(context.Background(), id, second.Cursor, 0); err != nil {
		t.Fatalf("new cursor: %v", err)
	}
}

func TestUseKeyspace_Refused_KeepsCursors(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{Rows: [][]any{{1}}, PageState: []byte("state")}, nil
	}
	first, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT * FROM t"})
	if err != nil {
		t.Fatal(err)
	}
	fs.use = func(context.Context, string) error { return &StatementError{Code: 8704, Message: "no such keyspace"} }
	if err := m.UseKeyspace(context.Background(), id, "nope"); err == nil {
		t.Fatal("refused switch succeeded")
	}
	if _, err := m.NextPage(context.Background(), id, first.Cursor, 0); err != nil {
		t.Fatalf("cursor lost on a switch that did not happen: %v", err)
	}
}

func TestCursor_OfAnOlderGeneration_IsRefused(t *testing.T) {
	ss := newSession("s", &fakeSession{version: "5"}, DefaultLimits)
	old := cursor{gen: ss.generation()}
	ss.dropCursors()

	if _, err := ss.putCursor(old); !errors.Is(err, ErrCanceled) {
		t.Fatalf("putCursor of an old generation: %v", err)
	}
	// A cursor taken before the switch and given back after it is dropped.
	ss.restoreCursor("old", old)
	if _, ok := ss.takeCursor("old"); ok {
		t.Fatal("a stale cursor was restored")
	}

	cur := cursor{gen: ss.generation()}
	id, err := ss.putCursor(cur)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := ss.takeCursor(id)
	if !ok {
		t.Fatal("current cursor lost")
	}
	ss.restoreCursor(id, c)
	if _, ok := ss.takeCursor(id); !ok {
		t.Fatal("a current cursor was not restored")
	}
}

func TestNextPage_CursorOfAnOlderGeneration_NeverQueries(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	var queries atomic.Int32
	fs.query = func(context.Context, PageRequest) (Page, error) { queries.Add(1); return Page{}, nil }
	m.mu.Lock()
	ss := m.sessions[id]
	m.mu.Unlock()
	stale := cursor{req: PageRequest{Statement: "SELECT * FROM t"}, gen: ss.generation()}
	ss.dropCursors()
	if _, err := m.page(context.Background(), ss, time.Second, stale.req, &stale); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if queries.Load() != 0 {
		t.Fatal("the old cursor was replayed")
	}
}

func TestConnectTimeout_IsCapped(t *testing.T) {
	cases := []struct {
		name      string
		limits    Limits
		seconds   int
		wantParam time.Duration
	}{
		{"default cap", Limits{}, 3600, 60 * time.Second},
		{"request under the cap", Limits{}, 10, 10 * time.Second},
		{"default timeout", Limits{}, 0, 30 * time.Second},
		{"custom cap", Limits{MaxConnectTimeout: 2 * time.Second}, 100, 2 * time.Second},
		{"default over the cap", Limits{ConnectTimeout: 10 * time.Minute}, 0, 60 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var deadline time.Time
			var hadDeadline bool
			d := &fakeDriver{}
			d.open = func(ctx context.Context, _ ConnectParams) (Session, error) {
				deadline, hadDeadline = ctx.Deadline()
				return d.add(&fakeSession{version: "5.0.4"}), nil
			}
			m := newTestManager(t, d, WithLimits(tc.limits))
			req := okReq()
			req.ConnectTimeoutSeconds = tc.seconds
			start := time.Now()
			if _, err := m.Connect(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if got := d.lastParams(t).ConnectTimeout; got != tc.wantParam {
				t.Fatalf("ConnectTimeout = %v, want %v", got, tc.wantParam)
			}
			if !hadDeadline {
				t.Fatal("no deadline on the connect context")
			}
			// Three protocol attempts plus slack, from the clamped value.
			max := 3*tc.wantParam + 5*time.Second
			if rem := deadline.Sub(start); rem > max+time.Second || rem < max-time.Second {
				t.Fatalf("connect deadline in %v, want about %v", rem, max)
			}
		})
	}
}

func TestLimits_ConnectTimeoutNeverExceedsItsCaps(t *testing.T) {
	l := Limits{MaxConnectTimeout: time.Hour, MaxTimeout: time.Minute, ConnectTimeout: 10 * time.Minute}.withDefaults()
	if l.MaxConnectTimeout != time.Minute || l.ConnectTimeout != time.Minute {
		t.Fatalf("MaxConnectTimeout = %v, ConnectTimeout = %v", l.MaxConnectTimeout, l.ConnectTimeout)
	}
	if DefaultLimits.MaxConnectTimeout != 60*time.Second {
		t.Fatalf("default MaxConnectTimeout = %v", DefaultLimits.MaxConnectTimeout)
	}
}

func TestConnect_HostValidation(t *testing.T) {
	good := map[string]string{
		"db.example.com":         "db.example.com",
		"DB.Example.COM":         "db.example.com",
		"db_1-a.example":         "db_1-a.example",
		"10.1.2.3":               "10.1.2.3",
		"[::1]":                  "[::1]",
		"fe80::1%eth0":           "fe80::1%eth0",
		"2001:DB8::1":            "2001:db8::1",
		strings.Repeat("a", 253): strings.Repeat("a", 253),
	}
	for in, want := range good {
		d := &fakeDriver{}
		m := newTestManager(t, d)
		req := okReq()
		req.Host = in
		if _, err := m.Connect(context.Background(), req); err != nil {
			t.Fatalf("host %q: %v", in, err)
		}
		if got := d.lastParams(t).Host; got != want {
			t.Fatalf("host %q reached the driver as %q, want %q", in, got, want)
		}
	}
	bad := []string{
		"", "db example", "db\n", "db\t.example", "db\xff.example", "db\xc3.example",
		"db .example", "db .example", "db　.example", "dé.example", "İ.example",
		"db/x", "db@x", "user:pw@db", "db?x", "db#x", "db,other", "db;x", "a\x00b", "db\x7f",
		strings.Repeat("a", 254),
	}
	for _, in := range bad {
		d := &fakeDriver{}
		m := newTestManager(t, d)
		req := okReq()
		req.Host = in
		if _, err := m.Connect(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("host %q: err = %v, want ErrInvalidRequest", in, err)
		}
		d.mu.Lock()
		n := len(d.params)
		d.mu.Unlock()
		if n != 0 {
			t.Fatalf("host %q reached the driver", in)
		}
	}
}

func TestConnect_KeyspaceMustBeAnIdentifier(t *testing.T) {
	for _, ks := range []string{"my keyspace", "ks\n", "sh\xffop", "ks-1", "ké", `ks"`, strings.Repeat("k", 257)} {
		d := &fakeDriver{}
		m := newTestManager(t, d)
		req := okReq()
		req.Keyspace = ks
		if _, err := m.Connect(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("keyspace %q: %v", ks, err)
		}
	}
	d := &fakeDriver{}
	m := newTestManager(t, d)
	req := okReq()
	req.Keyspace = "My_ks1"
	if _, err := m.Connect(context.Background(), req); err != nil {
		t.Fatal(err)
	}
}

type countingGrants struct {
	n atomic.Int32
}

func (g *countingGrants) ReadGrant(context.Context, string) ([]byte, error) {
	g.n.Add(1)
	return []byte("-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n"), nil
}

func TestConnect_RefusedForRoom_RedeemsNothing(t *testing.T) {
	secrets := &fakeSecrets{entries: map[string]string{"c1": `{"username":"u","password":"p"}`}}
	req := func() ConnectRequest {
		return ConnectRequest{
			Host: testHost, SecretsID: "c1",
			SSL: SSLRequest{Enabled: true, CACertGrant: "g1", ClientCertGrant: "g2", ClientKeyGrant: "g3"},
		}
	}
	check := func(t *testing.T, g *countingGrants, want error, err error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("err = %v, want %v", err, want)
		}
		if g.n.Load() != 0 {
			t.Fatalf("%d grants redeemed by a refused connect", g.n.Load())
		}
		secrets.mu.Lock()
		defer secrets.mu.Unlock()
		if len(secrets.asked) != 0 {
			t.Fatalf("keychain read by a refused connect: %v", secrets.asked)
		}
	}

	t.Run("too many sessions", func(t *testing.T) {
		g := &countingGrants{}
		d := &fakeDriver{}
		m := newTestManager(t, d, WithLimits(Limits{MaxSessions: 1}), WithGrants(g), WithSecrets(secrets))
		connect(t, m, d)
		_, err := m.Connect(context.Background(), req())
		check(t, g, ErrTooMany, err)
	})
	t.Run("closed", func(t *testing.T) {
		g := &countingGrants{}
		m := NewManager(&fakeDriver{}, WithGrants(g), WithSecrets(secrets))
		m.Shutdown()
		_, err := m.Connect(context.Background(), req())
		check(t, g, ErrClosed, err)
	})
	t.Run("busy", func(t *testing.T) {
		g := &countingGrants{}
		d := &fakeDriver{}
		m := newTestManager(t, d, WithLimits(Limits{MaxCalls: 1}), WithGrants(g), WithSecrets(secrets))
		id, fs := connect(t, m, d)
		b := newBlocker()
		fs.query = b.deaf
		go func() { _, _ = m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"}) }()
		<-b.started
		_, err := m.Connect(context.Background(), req())
		check(t, g, ErrBusy, err)
		close(b.release)
	})
	t.Run("invalid request", func(t *testing.T) {
		g := &countingGrants{}
		m := newTestManager(t, &fakeDriver{}, WithGrants(g), WithSecrets(secrets))
		r := req()
		r.SSL.ClientKeyGrant = "" // certificate without key
		_, err := m.Connect(context.Background(), r)
		check(t, g, ErrInvalidRequest, err)
		r = req()
		r.SSL.CACert = "-----BEGIN CERTIFICATE-----\nx\n" // content and grant both
		_, err = m.Connect(context.Background(), r)
		check(t, g, ErrInvalidRequest, err)
	})
	t.Run("a failure after the checks gives the slots back", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d, WithLimits(Limits{MaxSessions: 1, MaxCalls: 1}), WithSecrets(&fakeSecrets{}))
		r := ConnectRequest{Host: testHost, SecretsID: "missing"}
		if _, err := m.Connect(context.Background(), r); !errors.Is(err, ErrCredentials) {
			t.Fatalf("err = %v", err)
		}
		if len(m.calls) != 0 {
			t.Fatalf("call slots held = %d", len(m.calls))
		}
		m.mu.Lock()
		n := m.connecting
		m.mu.Unlock()
		if n != 0 {
			t.Fatalf("connecting = %d", n)
		}
		if _, err := m.Connect(context.Background(), okReq()); err != nil {
			t.Fatalf("slot not released: %v", err)
		}
	})
}

// A connect that ends at once must always be logged, however the goroutine
// that opens the session and the caller interleave.
func TestConnect_OutcomeIsAlwaysLogged(t *testing.T) {
	for _, fail := range []bool{true, false} {
		d := &fakeDriver{}
		if fail {
			d.open = func(context.Context, ConnectParams) (Session, error) { return nil, ErrAuth }
		}
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 250; j++ {
					log := &memLog{}
					m := NewManager(d, WithLogger(log))
					_, _ = m.Connect(context.Background(), okReq())
					logged := log.text() != ""
					m.Shutdown()
					if !logged {
						t.Error("connect outcome not logged")
						return
					}
				}
			}()
		}
		wg.Wait()
	}
}
