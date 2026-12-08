package cql

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeSession struct {
	mu     sync.Mutex
	closed bool
	res    *Result
	err    error
}

func (f *fakeSession) Query(_ context.Context, _ string, _ int) (*Result, error) {
	return f.res, f.err
}

func (f *fakeSession) Close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *fakeSession) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func okOpener(s Session) Opener {
	return func(context.Context, ConnectParams) (Session, error) { return s, nil }
}

func TestConnect_InvalidParams_ReturnsError(t *testing.T) {
	tests := []struct {
		name string
		p    ConnectParams
		want error
	}{
		{"no hosts", ConnectParams{Port: 9042}, ErrNoHosts},
		{"empty host", ConnectParams{Hosts: []string{""}, Port: 9042}, ErrNoHosts},
		{"port zero", ConnectParams{Hosts: []string{"h"}}, ErrBadPort},
		{"port too high", ConnectParams{Hosts: []string{"h"}, Port: 70000}, ErrBadPort},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			svc := NewService(func(context.Context, ConnectParams) (Session, error) {
				called = true
				return &fakeSession{}, nil
			})
			err := svc.Connect(context.Background(), tt.p)
			if !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
			if called {
				t.Fatal("opener must not run for invalid params")
			}
		})
	}
}

func TestConnect_OpenerFails_WrapsError(t *testing.T) {
	boom := errors.New("boom")
	svc := NewService(func(context.Context, ConnectParams) (Session, error) { return nil, boom })
	err := svc.Connect(context.Background(), ConnectParams{Hosts: []string{"h"}, Port: 9042})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v, want wrapped boom", err)
	}
	if _, qerr := svc.Query(context.Background(), "SELECT 1"); !errors.Is(qerr, ErrNotConnected) {
		t.Fatalf("failed connect must leave service disconnected, got %v", qerr)
	}
}

func TestQuery_Scenarios(t *testing.T) {
	want := &Result{Columns: []string{"release_version"}, Rows: [][]any{{"5.0.0"}}}
	tests := []struct {
		name      string
		connect   bool
		sess      *fakeSession
		stmt      string
		wantErr   error
		wantAnyEr bool
	}{
		{name: "ok", connect: true, sess: &fakeSession{res: want}, stmt: "SELECT release_version FROM system.local"},
		{name: "empty statement", connect: true, sess: &fakeSession{}, stmt: "", wantErr: ErrEmptyQuery},
		{name: "not connected", stmt: "SELECT 1", wantErr: ErrNotConnected},
		{name: "driver error", connect: true, sess: &fakeSession{err: errors.New("syntax")}, stmt: "SELEC", wantAnyEr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewService(okOpener(tt.sess))
			if tt.connect {
				if err := svc.Connect(context.Background(), ConnectParams{Hosts: []string{"h"}, Port: 9042}); err != nil {
					t.Fatal(err)
				}
			}
			got, err := svc.Query(context.Background(), tt.stmt)
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("got %v, want %v", err, tt.wantErr)
				}
			case tt.wantAnyEr:
				if err == nil {
					t.Fatal("expected error")
				}
			default:
				if err != nil || got != want {
					t.Fatalf("got %v, %v", got, err)
				}
			}
		})
	}
}

func TestConnect_Twice_ClosesPreviousSession(t *testing.T) {
	first, second := &fakeSession{}, &fakeSession{}
	sessions := []Session{first, second}
	svc := NewService(func(context.Context, ConnectParams) (Session, error) {
		s := sessions[0]
		sessions = sessions[1:]
		return s, nil
	})
	p := ConnectParams{Hosts: []string{"h"}, Port: 9042}
	for range 2 {
		if err := svc.Connect(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	if !first.isClosed() || second.isClosed() {
		t.Fatalf("first closed=%v second closed=%v", first.isClosed(), second.isClosed())
	}
	svc.Close()
	if !second.isClosed() {
		t.Fatal("Close must close the active session")
	}
	svc.Close() // idempotent
}

func TestService_ConcurrentUse_NoRace(t *testing.T) {
	svc := NewService(okOpener(&fakeSession{res: &Result{}}))
	p := ConnectParams{Hosts: []string{"h"}, Port: 9042}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = svc.Connect(context.Background(), p)
			_, _ = svc.Query(context.Background(), "SELECT 1")
			svc.Close()
		}()
	}
	wg.Wait()
}

func TestJSONSafe(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	tests := []struct {
		name string
		in   any
		want any
	}{
		{"nil", nil, nil},
		{"int", int64(7), int64(7)},
		{"string", "a", "a"},
		{"bytes", []byte{0xde, 0xad}, "0xdead"},
		{"time utc", ts, "2026-01-02T02:04:05Z"},
		{"slice fallback", []int{1, 2}, "[1 2]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := JSONSafe(tt.in); got != tt.want {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestOpenGocql_CancelledContext_ReturnsPromptly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	// 192.0.2.1 is TEST-NET-1 and never answers; the short timeout only bounds the abandoned dial.
	_, err := OpenGocql(ctx, ConnectParams{Hosts: []string{"192.0.2.1"}, Port: 9042, TimeoutMs: 300})
	if err == nil {
		t.Fatal("expected error")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}
