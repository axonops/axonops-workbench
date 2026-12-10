package sshtunnel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestOpen_Password_ForwardsAndCloseCleansUp(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	before := goroutines()

	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	if res.ID == "" || res.LocalPort == 0 {
		t.Fatalf("result = %+v", res)
	}
	roundTrip(t, res.LocalPort)
	roundTrip(t, res.LocalPort)
	st, err := m.Status(context.Background(), res.ID)
	if err != nil || st.State != StateOpen || st.LocalPort != res.LocalPort {
		t.Fatalf("status = %+v, %v", st, err)
	}

	if err := m.Close(context.Background(), res.ID); err != nil {
		t.Fatal(err)
	}
	if !portClosed(res.LocalPort) {
		t.Fatal("listener still open after Close")
	}
	if _, err := m.Status(context.Background(), res.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Status after Close = %v", err)
	}
	if err := m.Close(context.Background(), res.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Close = %v", err)
	}
	settle(t, before)
}

func TestOpen_ListensOnLoopbackOnly(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	addr := m.entries[res.ID].t.ln.Addr().(*net.TCPAddr)
	m.mu.Unlock()
	if !addr.IP.IsLoopback() {
		t.Fatalf("listening on %v", addr)
	}
}

func TestOpen_PrivateKey(t *testing.T) {
	echo := echoServer(t)
	signer, priv := newSigner(t)
	srv := newServer(t, srvOpts{clientKey: signer.PublicKey(), allowDst: echo})
	_, otherPriv := newSigner(t)
	plain := pemKey(t, priv, "")
	enc := pemKey(t, priv, "hunter2")

	tests := []struct {
		name string
		mod  func(*OpenRequest)
		keys fakeKeys
		want error
	}{
		{"content", func(r *OpenRequest) { r.PrivateKey = plain }, fakeKeys{}, nil},
		{"encrypted content", func(r *OpenRequest) { r.PrivateKey = enc; r.Passphrase = "hunter2" }, fakeKeys{}, nil},
		{"grant", func(r *OpenRequest) { r.KeyGrant = "tok" }, fakeKeys{map[string][]byte{"tok": []byte(plain)}}, nil},
		{"encrypted grant", func(r *OpenRequest) { r.KeyGrant = "tok"; r.Passphrase = "hunter2" }, fakeKeys{map[string][]byte{"tok": []byte(enc)}}, nil},
		{"wrong passphrase", func(r *OpenRequest) { r.PrivateKey = enc; r.Passphrase = "nope" }, fakeKeys{}, ErrKey},
		{"missing passphrase", func(r *OpenRequest) { r.PrivateKey = enc }, fakeKeys{}, ErrKey},
		{"not a key", func(r *OpenRequest) { r.PrivateKey = "garbage" }, fakeKeys{}, ErrKey},
		{"unknown grant", func(r *OpenRequest) { r.KeyGrant = "other" }, fakeKeys{}, ErrGrant},
		{"oversized grant", func(r *OpenRequest) { r.KeyGrant = "big" }, fakeKeys{map[string][]byte{"big": make([]byte, maxKeyBytes+1)}}, ErrGrant},
		{"key the server does not know", func(r *OpenRequest) { r.PrivateKey = pemKey(t, otherPriv, "") }, fakeKeys{}, ErrAuth},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t, WithKeyReader(tc.keys))
			req := srv.req(echo)
			req.Password = ""
			tc.mod(&req)
			res, err := m.Open(context.Background(), req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if err == nil {
				roundTrip(t, res.LocalPort)
			}
			assertNoSecrets(t, err, plain, enc, "hunter2", "nope", "tok")
		})
	}
}

func TestOpen_KeyGrantWithoutReader(t *testing.T) {
	m := newTestManager(t)
	_, err := m.Open(context.Background(), OpenRequest{Host: "h", Username: "u", KeyGrant: "x", DstPort: 1})
	if !errors.Is(err, ErrGrant) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpen_WrongPassword(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	req := srv.req(echo)
	req.Password = "wrong-password-value"
	_, err := m.Open(context.Background(), req)
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v", err)
	}
	assertNoSecrets(t, err, "wrong-password-value", testPass, testUser, "127.0.0.1")
	if n := len(m.entries); n != 0 {
		t.Fatalf("%d slots held after failure", n)
	}
}

func TestOpen_HostUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	m := newTestManager(t)
	_, err = m.Open(context.Background(), OpenRequest{Host: "127.0.0.1", Port: port, Username: "u", Password: "p", DstPort: 9042})
	if !errors.Is(err, ErrConnect) {
		t.Fatalf("err = %v", err)
	}
	assertNoSecrets(t, err, "127.0.0.1")
}

func TestOpen_HandshakeTimeout(t *testing.T) {
	port := silentServer(t)
	m := newTestManager(t, WithConfig(fakeConfig{"sshtunnel.readyTimeout": "1000"}))
	start := time.Now()
	_, err := m.Open(context.Background(), OpenRequest{Host: "127.0.0.1", Port: port, Username: "u", Password: "p", DstPort: 9042})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestOpen_CancelWhileConnecting_ReleasesSlot(t *testing.T) {
	port := silentServer(t)
	m := newTestManager(t, WithLimits(Limits{MaxTunnels: 1}))
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := m.Open(ctx, OpenRequest{Host: "127.0.0.1", Port: port, Username: "u", Password: "p", DstPort: 9042})
		errc <- err
	}()
	waitFor(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.entries) == 1 })
	if _, err := m.Open(context.Background(), OpenRequest{Host: "h", Username: "u", Password: "p", DstPort: 1}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("second Open = %v", err)
	}
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	waitFor(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.entries) == 0 })
}

func TestCloseAll_AbortsConnectingAndClosesOpen(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	silent := silentServer(t)
	m := newTestManager(t)
	before := goroutines()

	a, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := m.Open(context.Background(), OpenRequest{Host: "127.0.0.1", Port: silent, Username: "u", Password: "p", DstPort: 1})
		errc <- err
	}()
	waitFor(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.entries) == 2 })
	if err := m.CloseAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("pending Open = %v", err)
	}
	if !portClosed(a.LocalPort) {
		t.Fatal("listener still open")
	}
	settle(t, before)
}

func TestOpen_DestinationRefused(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	req := srv.req(echo)
	req.DstPort = 1
	_, err := m.Open(context.Background(), req)
	if !errors.Is(err, ErrForward) {
		t.Fatalf("err = %v", err)
	}
	if len(m.entries) != 0 {
		t.Fatal("slot held after failed probe")
	}
}

func TestOpen_TunnelCap(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t, WithLimits(Limits{MaxTunnels: 2}))
	var ids []string
	for i := 0; i < 2; i++ {
		r, err := m.Open(context.Background(), srv.req(echo))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	if _, err := m.Open(context.Background(), srv.req(echo)); !errors.Is(err, ErrTooMany) {
		t.Fatalf("err = %v", err)
	}
	if err := m.Close(context.Background(), ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(context.Background(), srv.req(echo)); err != nil {
		t.Fatalf("after Close: %v", err)
	}
}

func TestTunnel_ConnectionCap(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t, WithLimits(Limits{MaxConns: 1}))
	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	addr := net.JoinHostPort("127.0.0.1", itoa(res.LocalPort))
	first, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	waitFor(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.entries[res.ID].t.sem) == 1 })
	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_ = second.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := second.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("second connection was not closed: %v", err)
	}
}

func TestTunnel_ServerDropsConnection_BecomesLost(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t, WithLimits(Limits{MaxTunnels: 1}))
	before := goroutines()
	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	srv.dropAll()
	waitFor(t, func() bool { st, _ := m.Status(context.Background(), res.ID); return st.State == StateLost })
	waitFor(t, func() bool { return portClosed(res.LocalPort) })
	// The slot stays until Close, so the renderer sees the loss.
	if _, err := m.Open(context.Background(), srv.req(echo)); !errors.Is(err, ErrTooMany) {
		t.Fatalf("err = %v", err)
	}
	if err := m.Close(context.Background(), res.ID); err != nil {
		t.Fatal(err)
	}
	settle(t, before)
}

func TestTunnel_KeepAliveTimeout_BecomesLost(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo, silentReqs: true})
	m := newTestManager(t, WithLimits(Limits{KeepAliveInterval: 50 * time.Millisecond, KeepAliveTimeout: 100 * time.Millisecond}))
	before := goroutines()
	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { st, _ := m.Status(context.Background(), res.ID); return st.State == StateLost })
	_ = m.Close(context.Background(), res.ID)
	settle(t, before)
}

func TestTunnel_KeepAliveAnswered_StaysOpen(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t, WithLimits(Limits{KeepAliveInterval: 30 * time.Millisecond, KeepAliveTimeout: time.Second}))
	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	st, _ := m.Status(context.Background(), res.ID)
	if st.State != StateOpen {
		t.Fatalf("state = %s", st.State)
	}
	roundTrip(t, res.LocalPort)
}

func TestOpen_AfterShutdown(t *testing.T) {
	m := NewManager(nil)
	m.Shutdown()
	_, err := m.Open(context.Background(), OpenRequest{Host: "h", Username: "u", Password: "p", DstPort: 1})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpen_InvalidRequest(t *testing.T) {
	ok := OpenRequest{Host: "ssh.example", Username: "u", Password: "p", DstPort: 9042}
	tests := []struct {
		name string
		mod  func(*OpenRequest)
	}{
		{"no host", func(r *OpenRequest) { r.Host = "" }},
		{"host with space", func(r *OpenRequest) { r.Host = "a b" }},
		{"host with newline", func(r *OpenRequest) { r.Host = "a\nb" }},
		{"long host", func(r *OpenRequest) { r.Host = strings.Repeat("a", 254) }},
		{"no user", func(r *OpenRequest) { r.Username = "" }},
		{"user with NUL", func(r *OpenRequest) { r.Username = "a\x00" }},
		{"port high", func(r *OpenRequest) { r.Port = 70000 }},
		{"port negative", func(r *OpenRequest) { r.Port = -1 }},
		{"no dst port", func(r *OpenRequest) { r.DstPort = 0 }},
		{"dst port high", func(r *OpenRequest) { r.DstPort = 65536 }},
		{"bad dst", func(r *OpenRequest) { r.DstAddr = "a b" }},
		{"no credential", func(r *OpenRequest) { r.Password = "" }},
		{"key and grant", func(r *OpenRequest) { r.PrivateKey = "k"; r.KeyGrant = "g" }},
		{"huge key", func(r *OpenRequest) { r.PrivateKey = strings.Repeat("k", maxKeyBytes+1) }},
		{"huge password", func(r *OpenRequest) { r.Password = strings.Repeat("p", maxPasswordBytes+1) }},
		{"password with NUL", func(r *OpenRequest) { r.Password = "a\x00b" }},
	}
	m := newTestManager(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := ok
			tc.mod(&r)
			if _, err := m.Open(context.Background(), r); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestTimeouts_ConfigSemantics(t *testing.T) {
	tests := []struct {
		name       string
		cfg        ConfigSource
		ready, fwd time.Duration
	}{
		{name: "no config", ready: 60 * time.Second, fwd: 60 * time.Second},
		{name: "values", cfg: fakeConfig{"sshtunnel.readyTimeout": "5000", "sshtunnel.forwardTimeout": " 7000 "}, ready: 5 * time.Second, fwd: 7 * time.Second},
		{name: "zero falls back", cfg: fakeConfig{"sshtunnel.readyTimeout": "0", "sshtunnel.forwardTimeout": "-3"}, ready: 60 * time.Second, fwd: 60 * time.Second},
		{name: "junk falls back", cfg: fakeConfig{"sshtunnel.readyTimeout": "abc"}, ready: 60 * time.Second, fwd: 60 * time.Second},
		{name: "clamped", cfg: fakeConfig{"sshtunnel.readyTimeout": "1", "sshtunnel.forwardTimeout": "99999999999"}, ready: time.Second, fwd: 10 * time.Minute},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager(nil, WithConfig(tc.cfg))
			if tc.cfg == nil {
				m = NewManager(nil)
			}
			r, f := m.timeouts(context.Background())
			if r != tc.ready || f != tc.fwd {
				t.Fatalf("got %v, %v", r, f)
			}
		})
	}
}

func TestHostKeys_TrustOnFirstUseThenPin(t *testing.T) {
	echo := echoServer(t)
	hostA, _ := newSigner(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo, hostSigner: hostA})
	path := filepath.Join(t.TempDir(), "cfg", "known_hosts")
	store := NewFileHostKeys(path)
	m := newTestManager(t, WithLimits(Limits{MaxTunnels: 4}))
	m.hosts = store

	r1, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	_ = m.Close(context.Background(), r1.ID)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtimeUnixPerms() && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode())
	}
	r2, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	_ = m.Close(context.Background(), r2.ID)
	data, _ := os.ReadFile(path)
	if n := strings.Count(string(data), "\n"); n != 1 {
		t.Fatalf("known hosts has %d lines", n)
	}

	// A different server on the same address presents another key.
	hostB, _ := newSigner(t)
	other := NewMemoryHostKeys()
	addr := net.JoinHostPort(srv.host, itoa(srv.port))
	if err := other.Trust(addr, hostB.PublicKey()); err != nil {
		t.Fatal(err)
	}
	m.hosts = other
	_, err = m.Open(context.Background(), srv.req(echo))
	if !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("err = %v", err)
	}
	assertNoSecrets(t, err, srv.host)
	if k, _ := other.Known(addr); len(k) != 1 {
		t.Fatal("changed key was added to the store")
	}
}

type failingStore struct{ trust bool }

func (f failingStore) Known(string) ([]ssh.PublicKey, error) {
	if !f.trust {
		return nil, errors.New("disk on fire /secret/path")
	}
	return nil, nil
}
func (f failingStore) Trust(string, ssh.PublicKey) error {
	return errors.New("disk on fire /secret/path")
}

func TestHostKeys_StoreFailureRefusesConnection(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	for _, trust := range []bool{false, true} {
		m := NewManager(failingStore{trust: trust})
		_, err := m.Open(context.Background(), srv.req(echo))
		if !errors.Is(err, ErrHostKeyStore) {
			t.Fatalf("trust=%v: err = %v", trust, err)
		}
		if strings.Contains(public(err).Error(), "secret") {
			t.Fatal("store error text leaked")
		}
	}
}

func TestHostKeys_ServerWithSeveralKeysUsesStoredAlgorithm(t *testing.T) {
	echo := echoServer(t)
	ed, _ := newSigner(t)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ssh.NewSignerFromKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	// By default the client prefers ECDSA over Ed25519; the stored key is the
	// Ed25519 one, so it must be the one requested.
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo, hostSigner: ec, moreHosts: []ssh.Signer{ed}})
	store := NewMemoryHostKeys()
	_ = store.Trust(net.JoinHostPort(srv.host, itoa(srv.port)), ed.PublicKey())
	m := NewManager(store)
	defer m.Shutdown()
	if _, err := m.Open(context.Background(), srv.req(echo)); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestHostKeys_PinnedKeyTypeNoLongerOffered_IsChanged(t *testing.T) {
	echo := echoServer(t)
	ed, _ := newSigner(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo, hostSigner: ed})
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := ssh.NewSignerFromKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryHostKeys()
	_ = store.Trust(net.JoinHostPort(srv.host, itoa(srv.port)), rs.PublicKey())
	m := NewManager(store)
	defer m.Shutdown()
	if _, err := m.Open(context.Background(), srv.req(echo)); !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("err = %v", err)
	}
}

func TestAlgorithmsFor(t *testing.T) {
	if got := algorithmsFor([]ssh.PublicKey{mustPub(t)}); len(got) != 1 || got[0] != ssh.KeyAlgoED25519 {
		t.Fatalf("algorithms = %v", got)
	}
	rs := algorithmsFor([]ssh.PublicKey{rsaPub(t)})
	if !reflect.DeepEqual(rs, []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}) {
		t.Fatalf("rsa algorithms = %v", rs)
	}
	if got := algorithmsFor(nil); got != nil {
		t.Fatalf("no keys: %v", got)
	}
}

func TestOpen_ForwardTimeout(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo, stallOpen: true})
	m := newTestManager(t, WithConfig(fakeConfig{"sshtunnel.forwardTimeout": "1000"}))
	before := goroutines()
	start := time.Now()
	_, err := m.Open(context.Background(), srv.req(echo))
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
	if len(m.entries) != 0 {
		t.Fatal("slot held")
	}
	srv.dropAll()
	settle(t, before)
}

func rsaPub(t *testing.T) ssh.PublicKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ssh.NewPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func mustPub(t *testing.T) ssh.PublicKey {
	s, _ := newSigner(t)
	return s.PublicKey()
}

func TestFileHostKeys_DamagedLineBlocksItsHostOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kh")
	good := mustPub(t)
	store := NewFileHostKeys(path)
	if err := store.Trust("a:22", good); err != nil {
		t.Fatal(err)
	}
	damaged := "b:22 ssh-ed25519 !!!notbase64\nonly:22 ssh-ed25519\nc:22 ssh-rsa AAAA\nd:22,e:22 x y z w\n"
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(damaged)
	f.Close()
	for _, addr := range []string{"b:22", "only:22", "c:22", "d:22", "e:22"} {
		if k, err := store.Known(addr); !errors.Is(err, ErrHostKeyStore) || len(k) != 0 {
			t.Fatalf("%s: %v %v", addr, k, err)
		}
		if err := store.Trust(addr, good); !errors.Is(err, ErrHostKeyStore) {
			t.Fatalf("%s: Trust err = %v", addr, err)
		}
	}
	// Other hosts keep working, and a write keeps the damaged lines as they were.
	if k, err := store.Known("a:22"); err != nil || len(k) != 1 {
		t.Fatalf("good key: %v %v", k, err)
	}
	if k, err := store.Known("z:22"); err != nil || len(k) != 0 {
		t.Fatalf("unrelated host: %v %v", k, err)
	}
	if err := store.Trust("z:22", good); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), damaged) {
		t.Fatalf("damaged lines changed:\n%s", data)
	}
	if !strings.Contains(string(data), "z:22 ") {
		t.Fatal("new key not stored")
	}
}

func TestOpen_DamagedKnownHostsLine_FailsClosed(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	path := filepath.Join(t.TempDir(), "kh")
	line := net.JoinHostPort(srv.host, itoa(srv.port)) + " ssh-ed25519 !!!notbase64\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(NewFileHostKeys(path))
	defer m.Shutdown()
	if _, err := m.Open(context.Background(), srv.req(echo)); !errors.Is(err, ErrHostKeyStore) {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != line {
		t.Fatalf("file changed: %q", data)
	}
}

func TestOpen_FailedAuth_DoesNotPin(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	store := NewMemoryHostKeys()
	m := NewManager(store)
	defer m.Shutdown()
	addr := net.JoinHostPort(srv.host, itoa(srv.port))
	bad := srv.req(echo)
	bad.Password = "wrong-password-value"
	if _, err := m.Open(context.Background(), bad); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v", err)
	}
	if k, _ := store.Known(addr); len(k) != 0 {
		t.Fatal("a server that refused the credentials was pinned")
	}
	res, err := m.Open(context.Background(), srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	_ = m.Close(context.Background(), res.ID)
	if k, _ := store.Known(addr); len(k) != 1 {
		t.Fatalf("%d keys pinned after a successful connect", len(k))
	}
}

func TestOpen_ForwardFailure_StillPinsAuthenticatedServer(t *testing.T) {
	// Pinning follows authentication, as specified, not the forward probe.
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	store := NewMemoryHostKeys()
	m := NewManager(store)
	defer m.Shutdown()
	req := srv.req(echo)
	req.DstPort = 1 // not allowed by the server
	if _, err := m.Open(context.Background(), req); err == nil {
		t.Fatal("expected a forward failure")
	}
	if k, _ := store.Known(net.JoinHostPort(srv.host, itoa(srv.port))); len(k) != 1 {
		t.Fatalf("%d keys pinned", len(k))
	}
}

func TestPin_LostFirstUseRaceIsChanged(t *testing.T) {
	store := NewMemoryHostKeys()
	m := NewManager(store)
	winner, loser := mustPub(t), mustPub(t)
	if err := m.pin(context.Background(), "h:22", winner); err != nil {
		t.Fatal(err)
	}
	if err := m.pin(context.Background(), "h:22", winner); err != nil {
		t.Fatalf("same key: %v", err)
	}
	if err := m.pin(context.Background(), "h:22", loser); !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("err = %v", err)
	}
	if k, _ := store.Known("h:22"); len(k) != 1 {
		t.Fatal("losing key was stored")
	}
}

func TestStatus_ConcurrentWithOpen_NoRace(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	done := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				m.mu.Lock()
				ids := make([]string, 0, len(m.entries))
				for id := range m.entries {
					ids = append(ids, id)
				}
				m.mu.Unlock()
				for _, id := range ids {
					_, _ = m.Status(context.Background(), id)
				}
			}
		}()
	}
	res, err := m.Open(context.Background(), srv.req(echo))
	close(done)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if st, err := m.Status(context.Background(), res.ID); err != nil || st.LocalPort != res.LocalPort {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestPin_FullStoreLogsDistinctMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kh")
	var sb strings.Builder
	k := mustPub(t)
	for i := 0; i < maxKnownEntries; i++ {
		sb.WriteString("h:22 " + k.Type() + " " + b64(k.Marshal()) + "\n")
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	lg := &memLog{}
	m := NewManager(NewFileHostKeys(path), WithLogger(lg))
	if err := m.pin(context.Background(), "new:22", k); !errors.Is(err, ErrHostKeyStore) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(strings.Join(lg.lines(), "\n"), "known hosts full") {
		t.Fatalf("log = %v", lg.lines())
	}
}

func TestNormalize_Host(t *testing.T) {
	r, err := normalize(OpenRequest{Host: "Example.COM.", Username: "u", Password: "p", DstPort: 9042})
	if err != nil || r.Host != "example.com" {
		t.Fatalf("host = %q, %v", r.Host, err)
	}
}

func TestFileHostKeys_Cap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kh")
	var sb strings.Builder
	k := mustPub(t)
	line := "h:22 " + k.Type() + " " + b64(k.Marshal()) + "\n"
	for i := 0; i < maxKnownEntries; i++ {
		sb.WriteString(line)
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewFileHostKeys(path).Trust("new:22", k); err == nil {
		t.Fatal("Trust past the cap succeeded")
	}
}

func TestHostKeys_ConcurrentFirstUseStoresOneKey(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t, WithLimits(Limits{MaxTunnels: 8}))
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Open(context.Background(), srv.req(echo)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	k, _ := m.hosts.Known(net.JoinHostPort(srv.host, itoa(srv.port)))
	if len(k) != 1 {
		t.Fatalf("%d keys stored", len(k))
	}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	sort.Strings(got)
	want := []string{"Close", "CloseAll", "Open", "Status"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bound methods = %v, want %v", got, want)
	}
	if _, ok := reflect.TypeOf(Service{}).FieldByName("Manager"); ok {
		t.Fatal("Service must not embed Manager")
	}
}

func TestService_ErrorsAreBareSentinels(t *testing.T) {
	m := newTestManager(t)
	s := NewService(m)
	_, err := s.Open(context.Background(), OpenRequest{})
	if err != ErrInvalidRequest {
		t.Fatalf("err = %v", err)
	}
	if err := s.Close(context.Background(), "nope"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Status(context.Background(), "nope"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	wrapped := errors.New("dial tcp 10.1.2.3:22: connect: refused user=root")
	if got := public(wrapped); got != ErrConnect {
		t.Fatalf("public = %v", got)
	}
	if got := public(context.Canceled); got != context.Canceled {
		t.Fatalf("public(canceled) = %v", got)
	}
}

func TestOpen_LogsCarryNoSensitiveData(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	lg := &memLog{}
	m := newTestManager(t, WithLogger(lg))
	if _, err := m.Open(context.Background(), srv.req(echo)); err != nil {
		t.Fatal(err)
	}
	bad := srv.req(echo)
	bad.Password = "nope-nope"
	_, _ = m.Open(context.Background(), bad)
	all := strings.Join(lg.lines(), "\n")
	if all == "" {
		t.Fatal("nothing logged")
	}
	for _, s := range []string{testPass, "nope-nope", testUser, "127.0.0.1", itoa(srv.port)} {
		if strings.Contains(all, s) {
			t.Fatalf("log contains %q: %s", s, all)
		}
	}
}

type memLog struct {
	mu sync.Mutex
	l  []string
}

func (m *memLog) AddLog(_ context.Context, _, msg string) error {
	m.mu.Lock()
	m.l = append(m.l, msg)
	m.mu.Unlock()
	return nil
}
func (m *memLog) lines() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.l...)
}
