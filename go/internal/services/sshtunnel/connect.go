package sshtunnel

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// hostCheck records what the host key callback decided, so a failed
// handshake can be told apart by stage without reading library error text.
type hostCheck struct {
	mu      sync.Mutex
	seen    bool // the server's key was presented
	changed bool
	store   bool
	key     ssh.PublicKey // presented key, when the host had no stored key
}

func (h *hostCheck) set(f func()) {
	h.mu.Lock()
	f()
	h.mu.Unlock()
}

// callback is the ssh.HostKeyCallback. It only verifies against stored keys
// and records the presented key of a host never seen; the key is pinned by
// pin once authentication has succeeded.
func (m *Manager) callback(addr string, h *hostCheck) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		m.hostMu.Lock()
		defer m.hostMu.Unlock()
		h.set(func() { h.seen = true })
		known, err := m.hosts.Known(addr)
		if err != nil {
			h.set(func() { h.store = true })
			return ErrHostKeyStore
		}
		if len(known) == 0 {
			h.set(func() { h.key = key })
			return nil
		}
		for _, k := range known {
			if bytes.Equal(k.Marshal(), key.Marshal()) {
				return nil
			}
		}
		h.set(func() { h.changed = true })
		return ErrHostKeyChanged
	}
}

// pin stores the key a first-use server presented, now that the handshake and
// authentication succeeded. Known is checked again under hostMu so two first
// connections cannot store different keys: the loser gets ErrHostKeyChanged.
func (m *Manager) pin(ctx context.Context, addr string, key ssh.PublicKey) error {
	m.hostMu.Lock()
	defer m.hostMu.Unlock()
	known, err := m.hosts.Known(addr)
	if err != nil {
		return ErrHostKeyStore
	}
	if len(known) == 0 {
		if err := m.hosts.Trust(addr, key); err != nil {
			if errors.Is(err, errKnownFull) {
				m.logf(ctx, "SSH host key not stored: known hosts full")
			}
			return ErrHostKeyStore
		}
		return nil
	}
	for _, k := range known {
		if bytes.Equal(k.Marshal(), key.Marshal()) {
			return nil
		}
	}
	return ErrHostKeyChanged
}

// connect dials, handshakes, authenticates, probes the destination and
// starts the local listener. readyTimeout bounds the first three together.
func (m *Manager) connect(ctx context.Context, r OpenRequest) (*tunnel, error) {
	ready, forward := m.timeouts(ctx)

	signer, err := m.signer(ctx, r)
	if err != nil {
		return nil, err
	}
	var methods []ssh.AuthMethod
	if signer != nil {
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if r.Password != "" {
		methods = append(methods, ssh.Password(r.Password))
	}

	addr := net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
	known, err := m.hosts.Known(addr)
	if err != nil {
		return nil, ErrHostKeyStore
	}
	hc := &hostCheck{}
	cfg := &ssh.ClientConfig{
		User:              r.Username,
		Auth:              methods,
		HostKeyCallback:   m.callback(addr, hc),
		HostKeyAlgorithms: algorithmsFor(known),
	}

	rctx, cancel := context.WithTimeout(ctx, ready)
	defer cancel()
	client, err := m.handshake(rctx, addr, cfg, hc)
	if err != nil {
		if perr := ctx.Err(); perr != nil {
			return nil, perr
		}
		return nil, err
	}

	fctx, fcancel := context.WithTimeout(ctx, forward)
	defer fcancel()
	dst := net.JoinHostPort(r.DstAddr, strconv.Itoa(r.DstPort))
	probe, err := dialVia(fctx, client, dst)
	if err != nil {
		client.Close()
		if perr := ctx.Err(); perr != nil {
			return nil, perr
		}
		return nil, err
	}
	probe.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		client.Close()
		return nil, ErrListen
	}
	t := newTunnel(client, ln, dst, forward, m.limits)
	t.start()
	return t, nil
}

// handshake opens the TCP connection and runs the SSH handshake and
// authentication, all under ctx's deadline. Closing the connection when ctx
// ends is what unblocks NewClientConn.
func (m *Manager) handshake(ctx context.Context, addr string, cfg *ssh.ClientConfig, hc *hostCheck) (*ssh.Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil || isTimeout(err) {
			return nil, timeoutOr(ctx)
		}
		return nil, ErrConnect
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	pinned := len(cfg.HostKeyAlgorithms) > 0
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if !stop() && err == nil {
		// ctx ended after the handshake finished; the conn is closed.
		c.Close()
		return nil, timeoutOr(ctx)
	}
	if err != nil {
		conn.Close()
		hc.mu.Lock()
		seen, changed, store := hc.seen, hc.changed, hc.store
		hc.mu.Unlock()
		switch {
		case changed:
			return nil, ErrHostKeyChanged
		case store:
			return nil, ErrHostKeyStore
		case ctx.Err() != nil || isTimeout(err):
			return nil, timeoutOr(ctx)
		case pinned && noCommonHostKey(err):
			// The server no longer offers the key type we pinned.
			return nil, ErrHostKeyChanged
		case seen:
			return nil, ErrAuth
		}
		return nil, ErrHandshake
	}
	hc.mu.Lock()
	first := hc.key
	hc.mu.Unlock()
	if first != nil {
		if err := m.pin(ctx, addr, first); err != nil {
			c.Close()
			return nil, err
		}
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

// timeoutOr maps an ended ctx to ErrTimeout for a deadline and to the context
// error for a cancel.
func timeoutOr(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || ctx.Err() == nil {
		return ErrTimeout
	}
	return ctx.Err()
}

// dialVia opens a connection from the SSH server to dst, giving up when ctx
// ends. ssh.Client.Dial takes no context, so it runs in a goroutine that
// ends when the call returns; closing the client unblocks it.
func dialVia(ctx context.Context, c *ssh.Client, dst string) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := c.Dial("tcp", dst)
		ch <- result{conn, err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			return nil, ErrForward
		}
		return res.conn, nil
	case <-ctx.Done():
		go func() {
			if res := <-ch; res.conn != nil {
				res.conn.Close()
			}
		}()
		return nil, timeoutOr(ctx)
	}
}

func noCommonHostKey(err error) bool {
	var ane *ssh.AlgorithmNegotiationError
	return errors.As(err, &ane) && ane.What == "host key"
}
