package cqlai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	sort.Strings(got)
	want := []string{
		"Ask", "Cancel", "Close", "CloseAll", "Connect", "DDL", "Execute", "Keyspaces", "Metadata", "NextPage",
		"Objects", "QueryTrace", "Reply", "Status", "Table", "Tables", "TestConnection", "Trace", "UseKeyspace",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bound methods = %v, want %v", got, want)
	}
	if _, ok := reflect.TypeOf(Service{}).FieldByName("Manager"); ok {
		t.Fatal("Service must not embed Manager")
	}
	// Nothing the facade returns can carry a page state or a credential.
	for _, v := range []any{ExecuteResult{}, ConnectResult{}, Status{}} {
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if f.IsExported() && (strings.Contains(strings.ToLower(f.Name), "pass") || strings.Contains(strings.ToLower(f.Name), "pagestate")) {
				t.Fatalf("%s.%s may leak", typ.Name(), f.Name)
			}
		}
	}
}

func TestService_ErrorsAreBareSentinels(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	s := NewService(m)
	ctx := context.Background()

	if _, err := s.Connect(ctx, ConnectRequest{}); err != ErrInvalidRequest {
		t.Fatalf("err = %v", err)
	}
	if err := s.Close(ctx, "nope"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Execute(ctx, "nope", ExecuteRequest{Statement: "SELECT 1"}); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Status(ctx, "nope"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	if got := public(errors.New("dial tcp " + testHost + ":9042: refused user=cassandra")); got != ErrExecute {
		t.Fatalf("public = %v", got)
	}
	if got := public(context.Canceled); got != ErrCanceled {
		t.Fatalf("public(canceled) = %v", got)
	}
	if got := public(context.DeadlineExceeded); got != ErrTimeout {
		t.Fatalf("public(deadline) = %v", got)
	}
	// A context error that carries library text is not passed on.
	if got := public(fmt.Errorf("dial %s:9042 user=cassandra: %w", testHost, context.DeadlineExceeded)); got != ErrTimeout {
		t.Fatalf("public(wrapped deadline) = %v", got)
	}
	if got := public(errors.Join(errors.New("secret "+testPass), context.Canceled)); got != ErrCanceled {
		t.Fatalf("public(joined canceled) = %v", got)
	}
	var se *StatementError
	if got := public(se); got != ErrExecute {
		t.Fatalf("a statement error must not reach the webview as an error: %v", got)
	}
}

// Nothing secret appears in what the webview sees or in the log.
func TestCredentialsNeverLeak(t *testing.T) {
	pem := "-----BEGIN PRIVATE KEY-----\nTOPSECRETKEYMATERIAL\n-----END PRIVATE KEY-----\n"
	log := &memLog{}
	sec := &fakeSecrets{entries: map[string]string{"c1": `{"username":"saveduser","password":"` + testPass + `-saved"}`}}
	d := &fakeDriver{}
	d.open = func(_ context.Context, p ConnectParams) (Session, error) {
		if p.Keyspace == "fail" {
			return nil, errors.New("connect " + testHost + " as " + p.Username + " password " + p.Password)
		}
		return d.add(&fakeSession{version: "5.0"}), nil
	}
	m := newTestManager(t, d, WithLogger(log), WithSecrets(sec), WithTunnels(fakeTunnels{"t": 4000}))
	s := NewService(m)
	ctx := context.Background()

	var seen []string
	note := func(v any, err error) {
		b, _ := json.Marshal(v)
		seen = append(seen, string(b))
		if err != nil {
			seen = append(seen, err.Error())
		}
	}

	req := ConnectRequest{Host: testHost, Username: "alice", Password: testPass, SSL: SSLRequest{Enabled: true, ClientCert: "-----BEGIN CERTIFICATE-----", ClientKey: pem}}
	r, err := s.Connect(ctx, req)
	note(r, err)
	req.Keyspace = "fail"
	_, err = s.Connect(ctx, req)
	note(nil, err)
	r2, err := s.Connect(ctx, ConnectRequest{TunnelID: "t", SecretsID: "c1"})
	note(r2, err)
	_, err = s.Connect(ctx, ConnectRequest{Host: testHost, SecretsID: "missing"})
	note(nil, err)
	_, err = s.Connect(ctx, ConnectRequest{Host: testHost, SecretsID: "c1", VaultPath: "secret/x"})
	note(nil, err)

	fs := d.session(0)
	fs.query = func(context.Context, PageRequest) (Page, error) {
		return Page{}, errors.New("failed on " + testHost + " with " + testPass)
	}
	_, err = s.Execute(ctx, r.ID, ExecuteRequest{Statement: "SELECT 1"})
	note(nil, err)
	st, err := s.Status(ctx, r.ID)
	note(st, err)
	_, _ = s.Cancel(ctx, r.ID)
	_ = s.Close(ctx, r.ID)
	_ = s.CloseAll(ctx)

	all := strings.Join(seen, "\n") + "\n" + log.text()
	for _, secret := range []string{testPass, "TOPSECRETKEYMATERIAL", "saveduser", testHost, "alice", "4000"} {
		if strings.Contains(all, secret) {
			t.Errorf("%q leaked in:\n%s", secret, all)
		}
	}
	if log.text() == "" {
		t.Error("nothing logged")
	}
}
