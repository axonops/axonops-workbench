//go:build cqlai_public && cqlai_integration

package cqlai

// Tests of the real driver against a running Cassandra. They are behind the
// build tags cqlai_public and cqlai_integration and do nothing unless
// CQLAI_TEST_HOST is set, so the offline suite is not affected:
//
//	CQLAI_TEST_HOST=127.0.0.1 go test -count=1 -tags 'cqlai_public cqlai_integration' -run TestIntegration ./internal/services/cqlai
//
// Settings (environment): CQLAI_TEST_PORT (9042), CQLAI_TEST_USER and
// CQLAI_TEST_PASSWORD (cassandra, cassandra), CQLAI_TEST_WAIT (seconds to wait
// for the server to accept a connection, 180), CQLAI_TEST_AUTH=1 when the
// server requires a password (the wrong-password test runs only then).
// Everything is made in a keyspace of its own and dropped at the end.
//
// The comparisons of values are loose (the text form of a value): they were
// written without a server at hand. Tighten them after the first CI run.

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
)

type itEnv struct {
	t    *testing.T
	d    *CQLAIDriver
	host string
	port int
	user string
	pass string
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func newITEnv(t *testing.T) *itEnv {
	t.Helper()
	host := os.Getenv("CQLAI_TEST_HOST")
	if host == "" {
		t.Skip("CQLAI_TEST_HOST is not set: no Cassandra to test against")
	}
	port, err := strconv.Atoi(envOr("CQLAI_TEST_PORT", "9042"))
	if err != nil {
		t.Fatal("CQLAI_TEST_PORT is not a number")
	}
	for _, k := range []string{"CASSANDRA_USERNAME", "CASSANDRA_PASSWORD", "CQLAI_USERNAME", "CQLAI_PASSWORD", "CQLSH_RC", "CQLAI_VAULT_PATH"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", t.TempDir())
	d, err := NewDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return &itEnv{t: t, d: d, host: host, port: port, user: envOr("CQLAI_TEST_USER", "cassandra"), pass: envOr("CQLAI_TEST_PASSWORD", "cassandra")}
}

func (e *itEnv) params() ConnectParams {
	return ConnectParams{
		Host: e.host, Port: e.port, Username: e.user, Password: e.pass,
		ConnectTimeout: 20 * time.Second, RequestTimeout: 30 * time.Second,
	}
}

// open waits for the server, a bounded time, then returns a session.
func (e *itEnv) open() Session {
	e.t.Helper()
	wait, _ := strconv.Atoi(envOr("CQLAI_TEST_WAIT", "180"))
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		s, err := e.d.Open(context.Background(), e.params())
		if err == nil {
			e.t.Cleanup(s.Close)
			return s
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the server did not accept a connection in %ds: %v", wait, err)
		}
		time.Sleep(3 * time.Second)
	}
}

func run(t *testing.T, s Session, stmt string) Page {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p, err := s.Query(ctx, PageRequest{PageSize: 100, Statement: stmt})
	if err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
	return p
}

func text(v any) string { return fmt.Sprint(v) }

func TestIntegration_Connect(t *testing.T) {
	e := newITEnv(t)
	s := e.open()
	ctx := context.Background()
	if s.Version() == "" {
		t.Fatal("no version")
	}
	info, err := s.Info(ctx)
	if err != nil || info.Version == "" || info.Datacenter == "" {
		t.Fatalf("info: %+v %v", info, err)
	}

	t.Run("a refused port", func(t *testing.T) {
		p := e.params()
		p.Port = 1
		p.ConnectTimeout = 5 * time.Second
		if _, err := e.d.Open(ctx, p); !errors.Is(err, ErrConnect) {
			t.Fatalf("err = %v, want ErrConnect", err)
		}
	})
	t.Run("a wrong password", func(t *testing.T) {
		if os.Getenv("CQLAI_TEST_AUTH") != "1" {
			t.Skip("the server does not ask for a password (CQLAI_TEST_AUTH is not 1)")
		}
		p := e.params()
		p.Password = "not-the-password"
		if _, err := e.d.Open(ctx, p); !errors.Is(err, ErrAuth) {
			t.Fatalf("err = %v, want ErrAuth", err)
		}
	})
}

func TestIntegration_Statements(t *testing.T) {
	e := newITEnv(t)
	s := e.open()
	ctx := context.Background()
	ks := fmt.Sprintf("wb_it_%d", rand.Uint32())
	run(t, s, "CREATE KEYSPACE "+ks+" WITH replication = {'class':'SimpleStrategy','replication_factor':1}")
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, _ = s.Query(c, PageRequest{PageSize: 100, Statement: "DROP KEYSPACE IF EXISTS " + ks})
	})
	run(t, s, "CREATE TYPE "+ks+".addr (street text, no int)")
	run(t, s, "CREATE TABLE "+ks+".types (id uuid PRIMARY KEY, t text, i int, b blob, ts timestamp, d decimal, dur duration, "+
		"l list<int>, m map<text,int>, st set<text>, u frozen<addr>, tp tuple<int,text>, bo boolean, f double, bi bigint, ip inet, dt date)")

	t.Run("types round trip", func(t *testing.T) {
		run(t, s, "INSERT INTO "+ks+".types (id,t,i,b,ts,d,dur,l,m,st,u,tp,bo,f,bi,ip,dt) VALUES "+
			"(11111111-1111-1111-1111-111111111111,'hello',42,0xcafe,'2024-05-06 07:08:09+0000',12.50,1h30m,[1,2,3],{'a':1},{'x','y'},"+
			"{street:'main',no:7},(5,'five'),true,1.5,9000000000,'10.0.0.1','2024-05-06')")
		p := run(t, s, "SELECT * FROM "+ks+".types")
		if len(p.Rows) != 1 || len(p.Rows[0]) != len(p.Columns) {
			t.Fatalf("rows %v columns %v", p.Rows, p.Columns)
		}
		cols := map[string]string{}
		vals := map[string]string{}
		for i, c := range p.Columns {
			cols[c.Name] = c.Type
			vals[c.Name] = text(p.Rows[0][i])
		}
		for name, want := range map[string]string{"t": "text", "i": "int", "b": "blob", "ts": "timestamp", "d": "decimal", "dur": "duration", "bo": "boolean", "bi": "bigint", "ip": "inet", "dt": "date", "id": "uuid"} {
			got := cols[name]
			if want == "text" && got == "varchar" {
				got = want // the driver names text varchar
			}
			if !strings.Contains(got, want) {
				t.Errorf("column %s has type %q, want %q", name, cols[name], want)
			}
		}
		for name, want := range map[string]string{"t": "hello", "i": "42", "bo": "true", "bi": "9000000000", "ip": "10.0.0.1"} {
			if vals[name] != want {
				t.Errorf("value of %s is %q, want %q", name, vals[name], want)
			}
		}
		for _, name := range []string{"b", "ts", "d", "dur", "l", "m", "st", "u", "tp", "dt"} {
			if vals[name] == "" || vals[name] == "<nil>" {
				t.Errorf("value of %s is empty: %q", name, vals[name])
			}
		}
		if !strings.Contains(vals["u"], "main") || !strings.Contains(vals["l"], "2") || !strings.Contains(vals["m"], "a") {
			t.Errorf("collection or UDT values lost: u=%q l=%q m=%q", vals["u"], vals["l"], vals["m"])
		}
	})

	t.Run("a vector (Cassandra 5)", func(t *testing.T) {
		if major, _, _ := strings.Cut(s.Version(), "."); major < "5" {
			t.Skipf("vectors need Cassandra 5, this is %s", s.Version())
		}
		run(t, s, "CREATE TABLE "+ks+".vec (id int PRIMARY KEY, v vector<float, 3>)")
		run(t, s, "INSERT INTO "+ks+".vec (id, v) VALUES (1, [0.1, 0.2, 0.3])")
		p := run(t, s, "SELECT v FROM "+ks+".vec")
		if len(p.Rows) != 1 || !strings.Contains(text(p.Rows[0][0]), "0.2") {
			t.Fatalf("vector: %v", p.Rows)
		}
	})

	t.Run("paging", func(t *testing.T) {
		run(t, s, "CREATE TABLE "+ks+".many (id int PRIMARY KEY, v text)")
		for i := 0; i < 250; i++ {
			run(t, s, fmt.Sprintf("INSERT INTO %s.many (id, v) VALUES (%d, 'row')", ks, i))
		}
		total, pages := 0, 0
		var state []byte
		for {
			p, err := s.Query(ctx, PageRequest{Statement: "SELECT id FROM " + ks + ".many", PageSize: 100, PageState: state})
			if err != nil {
				t.Fatal(err)
			}
			total += len(p.Rows)
			pages++
			if p.PageState == nil {
				break
			}
			state = p.PageState
			if pages > 10 {
				t.Fatal("too many pages")
			}
		}
		if total != 250 || pages != 3 {
			t.Fatalf("total %d rows in %d pages, want 250 in 3", total, pages)
		}
	})

	t.Run("a statement error is the server's answer", func(t *testing.T) {
		_, err := s.Query(ctx, PageRequest{PageSize: 100, Statement: "SELECT * FROM " + ks + ".missing"})
		var se *StatementError
		if !errors.As(err, &se) {
			t.Fatalf("err = %v, want a StatementError", err)
		}
		_, err = s.Query(ctx, PageRequest{PageSize: 100, Statement: "SELEC nonsense"})
		if !errors.As(err, &se) {
			t.Fatalf("syntax error = %v, want a StatementError", err)
		}
	})

	t.Run("cancel leaves the session usable", func(t *testing.T) {
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := s.Query(c, PageRequest{PageSize: 100, Statement: "SELECT * FROM " + ks + ".many"}); err == nil {
			t.Fatal("a canceled call succeeded")
		}
		short, cancel2 := context.WithTimeout(ctx, time.Millisecond)
		defer cancel2()
		if _, err := s.Query(short, PageRequest{PageSize: 100, Statement: "SELECT * FROM " + ks + ".many"}); err == nil {
			t.Log("a 1ms call finished in time")
		}
		if p := run(t, s, "SELECT release_version FROM system.local"); len(p.Rows) != 1 {
			t.Fatalf("session not usable after cancel: %v", p.Rows)
		}
	})

	t.Run("metadata", func(t *testing.T) {
		kss, err := s.Keyspaces(ctx)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, k := range kss {
			found = found || k.Name == ks
		}
		if !found {
			t.Fatalf("keyspace %s not listed: %v", ks, kss)
		}
		tabs, err := s.Tables(ctx, ks)
		if err != nil || len(tabs) < 2 {
			t.Fatalf("tables: %v %v", tabs, err)
		}
		det, err := s.Table(ctx, ks, "many")
		if err != nil || len(det.PartitionKeys) != 1 || det.PartitionKeys[0] != "id" {
			t.Fatalf("table: %+v %v", det, err)
		}
		ddl, err := s.DDL(ctx, "tables", ks, "many")
		if err != nil || !strings.Contains(strings.ToUpper(ddl), "CREATE TABLE") {
			t.Fatalf("ddl: %q %v", ddl, err)
		}
		objs, err := s.Objects(ctx, ks)
		if err != nil || len(objs["types"]) != 1 {
			t.Fatalf("objects: %v %v", objs, err)
		}
		if err := s.Use(ctx, ks); err != nil {
			t.Fatalf("use: %v", err)
		}
	})

	t.Run("tracing", func(t *testing.T) {
		p, err := s.Query(ctx, PageRequest{PageSize: 100, Statement: "SELECT id FROM " + ks + ".many LIMIT 5", Trace: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.TraceID) != 36 {
			t.Fatalf("trace id %q (cqlai may have renamed its field, see TestLastTraceIDFieldsExist)", p.TraceID)
		}
		var qt QueryTrace
		for i := 0; i < 10; i++ {
			if qt, err = s.QueryTrace(ctx, p.TraceID); err == nil && qt.Complete {
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil || !qt.Complete || len(qt.Events) == 0 || qt.Session.Duration <= 0 {
			t.Fatalf("trace: %v complete %v events %d duration %d", err, qt.Complete, len(qt.Events), qt.Session.Duration)
		}

		// A trace the coordinator has not closed has no duration yet.
		id := gocql.TimeUUID()
		rs := s.(*realSession)
		for _, q := range []string{
			"INSERT INTO system_traces.sessions (session_id, coordinator, request, started_at) VALUES (?, '127.0.0.1', 'open', toTimestamp(now()))",
			"INSERT INTO system_traces.events (session_id, event_id, activity, source) VALUES (?, now(), 'Parsing', '127.0.0.1')",
		} {
			if err := rs.s.Query(q, id).WithContext(ctx).Exec(); err != nil {
				t.Fatal(err)
			}
		}
		if qt, err = s.QueryTrace(ctx, id.String()); err != nil || qt.Complete || len(qt.Events) != 1 {
			t.Fatalf("open trace: %v complete %v events %d", err, qt.Complete, len(qt.Events))
		}
	})
}
