package sshtunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	stOpen int32 = iota + 1
	stLost
	stClosed
)

// tunnel is one SSH connection with its local listener. Every goroutine it
// starts is counted in wg and ends once shutdown has run.
type tunnel struct {
	client  *ssh.Client
	ln      net.Listener
	port    int
	dst     string
	forward time.Duration
	limits  Limits

	ctx    context.Context
	cancel context.CancelFunc
	st     atomic.Int32
	once   sync.Once
	wg     sync.WaitGroup
	sem    chan struct{}

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func newTunnel(c *ssh.Client, ln net.Listener, dst string, forward time.Duration, l Limits) *tunnel {
	ctx, cancel := context.WithCancel(context.Background())
	t := &tunnel{
		client: c, ln: ln, dst: dst, forward: forward, limits: l,
		ctx: ctx, cancel: cancel,
		sem:   make(chan struct{}, l.MaxConns),
		conns: make(map[net.Conn]struct{}),
	}
	t.port = ln.Addr().(*net.TCPAddr).Port
	t.st.Store(stOpen)
	return t
}

func (t *tunnel) state() string {
	switch t.st.Load() {
	case stOpen:
		return StateOpen
	case stLost:
		return StateLost
	}
	return "closed"
}

func (t *tunnel) start() {
	t.wg.Add(3)
	go func() { defer t.wg.Done(); t.accept() }()
	go func() { defer t.wg.Done(); t.watch() }()
	go func() { defer t.wg.Done(); t.keepAlive() }()
}

// shutdown stops the listener, the forwarded connections and the SSH
// connection. The first caller decides the final state.
func (t *tunnel) shutdown(final int32) {
	t.once.Do(func() {
		t.st.Store(final)
		t.cancel()
		t.ln.Close()
		t.client.Close()
		t.mu.Lock()
		for c := range t.conns {
			c.Close()
		}
		t.mu.Unlock()
	})
}

// Close shuts the tunnel down and waits for its goroutines.
func (t *tunnel) Close() {
	t.shutdown(stClosed)
	t.wg.Wait()
}

// watch notices the server dropping the connection.
func (t *tunnel) watch() {
	_ = t.client.Wait()
	t.shutdown(stLost)
}

// keepAlive sends a request on an interval; a reply that does not come in
// time, or an error, ends the tunnel (a half-dead TCP connection would
// otherwise block forwarded connections until the OS gives up).
func (t *tunnel) keepAlive() {
	tick := time.NewTicker(t.limits.KeepAliveInterval)
	defer tick.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-tick.C:
		}
		res := make(chan error, 1)
		go func() {
			_, _, err := t.client.SendRequest("keepalive@openssh.com", true, nil)
			res <- err
		}()
		timer := time.NewTimer(t.limits.KeepAliveTimeout)
		select {
		case err := <-res:
			timer.Stop()
			if err != nil {
				t.shutdown(stLost)
				return
			}
		case <-timer.C:
			t.shutdown(stLost)
			<-res // closing the client unblocks the request
			return
		case <-t.ctx.Done():
			timer.Stop()
			<-res
			return
		}
	}
}

func (t *tunnel) track(c net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil {
		return false
	}
	t.conns[c] = struct{}{}
	return true
}

func (t *tunnel) untrack(c net.Conn) {
	t.mu.Lock()
	delete(t.conns, c)
	t.mu.Unlock()
}

func (t *tunnel) accept() {
	for {
		c, err := t.ln.Accept()
		if err != nil {
			if t.ctx.Err() == nil {
				t.shutdown(stLost) // the listener failed
			}
			return
		}
		select {
		case t.sem <- struct{}{}:
		default:
			c.Close()
			continue
		}
		if !t.track(c) {
			c.Close()
			<-t.sem
			continue
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			defer func() { <-t.sem }()
			t.handle(c)
		}()
	}
}

func (t *tunnel) handle(local net.Conn) {
	defer t.untrack(local)
	defer local.Close()
	fctx, cancel := context.WithTimeout(t.ctx, t.forward)
	remote, err := dialVia(fctx, t.client, t.dst)
	cancel()
	if err != nil {
		if errors.Is(err, ErrTimeout) {
			// As ssh2 did, a forward that times out ends the tunnel; this
			// also releases the goroutine still waiting on the channel.
			t.shutdown(stLost)
		}
		return
	}
	defer remote.Close()
	var once sync.Once
	closeBoth := func() { once.Do(func() { local.Close(); remote.Close() }) }
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		_, _ = io.Copy(remote, local)
		closeBoth()
	}()
	_, _ = io.Copy(local, remote)
	closeBoth()
}
