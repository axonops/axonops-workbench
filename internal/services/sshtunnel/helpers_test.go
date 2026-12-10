package sshtunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	testUser = "tunneler"
	testPass = "s3cret-pass-word"
)

type srvOpts struct {
	password   string
	clientKey  ssh.PublicKey
	hostSigner ssh.Signer
	moreHosts  []ssh.Signer // further host keys of other types
	stallOpen  bool         // neither accept nor reject channel opens
	allowDst   string       // only this destination is forwarded
	silentReqs bool         // never answer global requests (keepalive)
}

type testServer struct {
	t    *testing.T
	ln   net.Listener
	host string
	port int
	wg   sync.WaitGroup

	mu    sync.Mutex
	conns []net.Conn
}

func newSigner(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, priv
}

func pemKey(t *testing.T, priv ed25519.PrivateKey, passphrase string) string {
	t.Helper()
	var blk *pem.Block
	var err error
	if passphrase == "" {
		blk, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		blk, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(blk))
}

func newServer(t *testing.T, o srvOpts) *testServer {
	t.Helper()
	if o.hostSigner == nil {
		o.hostSigner, _ = newSigner(t)
	}
	cfg := &ssh.ServerConfig{}
	cfg.AddHostKey(o.hostSigner)
	for _, h := range o.moreHosts {
		cfg.AddHostKey(h)
	}
	if o.password != "" {
		cfg.PasswordCallback = func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if c.User() == testUser && string(p) == o.password {
				return nil, nil
			}
			return nil, io.EOF
		}
	}
	if o.clientKey != nil {
		cfg.PublicKeyCallback = func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == testUser && string(k.Marshal()) == string(o.clientKey.Marshal()) {
				return nil, nil
			}
			return nil, io.EOF
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{t: t, ln: ln, host: "127.0.0.1", port: ln.Addr().(*net.TCPAddr).Port}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, c)
			s.mu.Unlock()
			s.wg.Add(1)
			go func() { defer s.wg.Done(); s.serve(c, cfg, o) }()
		}
	}()
	t.Cleanup(s.stop)
	return s
}

func (s *testServer) stop() {
	s.ln.Close()
	s.dropAll()
	s.wg.Wait()
}

func (s *testServer) dropAll() {
	s.mu.Lock()
	for _, c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
}

func (s *testServer) serve(c net.Conn, cfg *ssh.ServerConfig, o srvOpts) {
	defer c.Close()
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for r := range reqs {
			if r.WantReply && !o.silentReqs {
				_ = r.Reply(false, nil)
			}
		}
	}()
	for nc := range chans {
		if nc.ChannelType() != "direct-tcpip" {
			_ = nc.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		var p struct {
			Host     string
			Port     uint32
			OrigHost string
			OrigPort uint32
		}
		if err := ssh.Unmarshal(nc.ExtraData(), &p); err != nil {
			_ = nc.Reject(ssh.ConnectionFailed, "bad")
			continue
		}
		if o.stallOpen {
			continue // the channel is never answered
		}
		dst := net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port)))
		if dst != o.allowDst {
			_ = nc.Reject(ssh.Prohibited, "no")
			continue
		}
		back, err := net.Dial("tcp", dst)
		if err != nil {
			_ = nc.Reject(ssh.ConnectionFailed, "refused")
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			back.Close()
			continue
		}
		go ssh.DiscardRequests(chReqs)
		wg.Add(1)
		go func() {
			defer wg.Done()
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(back, ch); done <- struct{}{} }()
			go func() { _, _ = io.Copy(ch, back); done <- struct{}{} }()
			<-done
			ch.Close()
			back.Close()
			<-done
		}()
	}
	sc.Close()
	wg.Wait()
}

// echoServer answers every byte it reads with the same byte.
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() { defer wg.Done(); defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	t.Cleanup(func() { ln.Close(); wg.Wait() })
	return ln.Addr().String()
}

// silentServer accepts TCP connections and never speaks SSH.
func silentServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		var held []net.Conn
		defer func() {
			for _, c := range held {
				c.Close()
			}
		}()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()
	t.Cleanup(func() { close(stop); ln.Close(); wg.Wait() })
	return ln.Addr().(*net.TCPAddr).Port
}

type fakeConfig map[string]string

func (f fakeConfig) Get(_ context.Context, section, key string) (string, bool, error) {
	v, ok := f[section+"."+key]
	return v, ok, nil
}

type fakeKeys struct {
	content map[string][]byte
}

func (f fakeKeys) ReadGrant(_ context.Context, token string) ([]byte, error) {
	b, ok := f.content[token]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	return b, nil
}

func (s *testServer) req(dst string) OpenRequest {
	host, port, _ := net.SplitHostPort(dst)
	p, _ := strconv.Atoi(port)
	return OpenRequest{Host: s.host, Port: s.port, Username: testUser, Password: testPass, DstAddr: host, DstPort: p}
}

func newTestManager(t *testing.T, opts ...Option) *Manager {
	t.Helper()
	m := NewManager(nil, opts...)
	t.Cleanup(m.Shutdown)
	return m
}

// roundTrip dials the tunnel's local port and checks the echo.
func roundTrip(t *testing.T, port int) {
	t.Helper()
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
}

func portClosed(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return true
	}
	c.Close()
	return false
}

// settle waits for goroutines started during a test to end.
func settle(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := runtime.NumGoroutine()
		if n <= before {
			return
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			buf = buf[:runtime.Stack(buf, true)]
			t.Fatalf("goroutines: %d before, %d after\n%s", before, n, buf)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func goroutines() int { return runtime.NumGoroutine() }

func runtimeUnixPerms() bool { return runtime.GOOS != "windows" }

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// assertNoSecrets fails if the error text contains any of the strings.
func assertNoSecrets(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(err.Error(), s) {
			t.Fatalf("error %q contains %q", err, s)
		}
	}
}
