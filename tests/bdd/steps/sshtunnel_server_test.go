//go:build bdd

package bdd_test

import (
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
)

// The servers below are the other side of the tunnel: an in-process SSH
// server that forwards direct-tcpip channels, an echo service to forward to,
// and a server that accepts TCP connections but never speaks SSH. They listen
// on 127.0.0.1 only and are closed by the scenario's After hook.

const sshUser = "tunneler"

// sshServer is an SSH server whose behaviour can change between connections:
// every accepted connection reads the current settings, so a scenario can
// swap the host key without rebinding the port.
type sshServer struct {
	ln   net.Listener
	host string
	port int
	wg   sync.WaitGroup

	attempts atomic.Int32 // TCP connections accepted

	mu          sync.Mutex
	conns       []net.Conn
	password    string
	clientKeys  []ssh.PublicKey
	hostSigners []ssh.Signer
	allowDst    string
	stallOpen   bool // channel opens are neither accepted nor rejected
	silentReqs  bool // global requests (keepalive) are never answered
}

func startSSHServer(allowDst string, host ssh.Signer) (*sshServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &sshServer{
		ln:          ln,
		host:        "127.0.0.1",
		port:        ln.Addr().(*net.TCPAddr).Port,
		allowDst:    allowDst,
		hostSigners: []ssh.Signer{host},
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.attempts.Add(1)
			s.mu.Lock()
			s.conns = append(s.conns, c)
			stall, silent := s.stallOpen, s.silentReqs
			s.mu.Unlock()
			cfg := s.config()
			s.wg.Add(1)
			go func() { defer s.wg.Done(); s.serve(c, cfg, stall, silent) }()
		}
	}()
	return s, nil
}

func (s *sshServer) config() *ssh.ServerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := &ssh.ServerConfig{}
	for _, h := range s.hostSigners {
		cfg.AddHostKey(h)
	}
	if pw := s.password; pw != "" {
		cfg.PasswordCallback = func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if c.User() == sshUser && string(p) == pw {
				return nil, nil
			}
			return nil, io.EOF
		}
	}
	if keys := append([]ssh.PublicKey(nil), s.clientKeys...); len(keys) > 0 {
		cfg.PublicKeyCallback = func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() != sshUser {
				return nil, io.EOF
			}
			for _, a := range keys {
				if string(a.Marshal()) == string(k.Marshal()) {
					return nil, nil
				}
			}
			return nil, io.EOF
		}
	}
	return cfg
}

func (s *sshServer) setPassword(p string) {
	s.mu.Lock()
	s.password = p
	s.mu.Unlock()
}

func (s *sshServer) acceptKey(k ssh.PublicKey) {
	s.mu.Lock()
	s.clientKeys = append(s.clientKeys, k)
	s.mu.Unlock()
}

func (s *sshServer) setHostSigners(h ...ssh.Signer) {
	s.mu.Lock()
	s.hostSigners = h
	s.mu.Unlock()
}

func (s *sshServer) setStall(v bool) {
	s.mu.Lock()
	s.stallOpen = v
	s.mu.Unlock()
}

func (s *sshServer) setSilentRequests(v bool) {
	s.mu.Lock()
	s.silentReqs = v
	s.mu.Unlock()
}

func (s *sshServer) stop() {
	s.ln.Close()
	s.dropAll()
	s.wg.Wait()
}

func (s *sshServer) dropAll() {
	s.mu.Lock()
	for _, c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
}

func (s *sshServer) serve(c net.Conn, cfg *ssh.ServerConfig, stall, silent bool) {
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
			if r.WantReply && !silent {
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
		if stall {
			continue
		}
		dst := net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port)))
		if dst != s.allowDst {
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

// startEcho returns a TCP service that answers every byte with the same byte.
func startEcho() (addr string, stop func(), err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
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
	return ln.Addr().String(), func() { ln.Close(); wg.Wait() }, nil
}

// silentServer accepts TCP connections and never speaks SSH. accepted gets
// one value per connection so a scenario can act once the client is waiting,
// without sleeping.
type silentServer struct {
	ln       net.Listener
	port     int
	accepted chan struct{}
	wg       sync.WaitGroup
}

func startSilent() (*silentServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &silentServer{ln: ln, port: ln.Addr().(*net.TCPAddr).Port, accepted: make(chan struct{}, 64)}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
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
			select {
			case s.accepted <- struct{}{}:
			default:
			}
		}
	}()
	return s, nil
}

func (s *silentServer) stop() { s.ln.Close(); s.wg.Wait() }

// freePort returns a TCP port that nothing listens on.
func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		return 0, fmt.Errorf("closing the probe listener: %w", err)
	}
	return port, nil
}

// nonSSHServer answers every connection with an HTTP error and hangs up, as a
// web server on the wrong port would.
type nonSSHServer struct {
	ln   net.Listener
	port int
	wg   sync.WaitGroup
}

func startNonSSH() (*nonSSHServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &nonSSHServer{ln: ln, port: ln.Addr().(*net.TCPAddr).Port}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
			c.Close()
		}
	}()
	return s, nil
}

func (s *nonSSHServer) stop() { s.ln.Close(); s.wg.Wait() }
