//go:build bdd

package bdd_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"golang.org/x/crypto/ssh"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

// sshConfigMap is the app config as the tunnels read it.
type sshConfigMap map[string]string

func (c sshConfigMap) Get(_ context.Context, section, key string) (string, bool, error) {
	v, ok := c[section+"."+key]
	return v, ok, nil
}

// sshLog records the session log lines the tunnels write.
type sshLog struct {
	mu sync.Mutex
	l  []string
}

func (s *sshLog) AddLog(_ context.Context, _, msg string) error {
	s.mu.Lock()
	s.l = append(s.l, msg)
	s.mu.Unlock()
	return nil
}

func (s *sshLog) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.l...)
}

// pendingTunnel is an Open call still waiting for the SSH server.
type pendingTunnel struct {
	cancel context.CancelFunc
	done   chan struct{}
	res    sshtunnel.OpenResult
	err    error
}

// sshState is the SSH tunnel part of a scenario.
type sshState struct {
	echoAddr string
	echoStop func()
	srv      *sshServer
	silent   *silentServer
	nonSSH   *nonSSHServer
	password string // the password the SSH server accepts

	keys map[string]ed25519.PrivateKey

	req       sshtunnel.OpenRequest
	reqInit   bool
	secrets   []string
	cancelled bool

	limits sshtunnel.Limits
	cfg    sshConfigMap
	logs   *sshLog

	hostFile string
	damaged  string // last damaged known-hosts line written by a step
	store    *sshtunnel.FileHostKeys
	files    *files.Manager
	dlg      *fakeDialogs
	outside  string

	mgr *sshtunnel.Manager
	svc *sshtunnel.Service

	tunnels  []sshtunnel.OpenResult // successful opens, in order
	last     sshtunnel.OpenResult   // result of the last Open call
	status   sshtunnel.Status
	elapsed  time.Duration
	baseline int // goroutines before the first Open of the scenario
	conns    map[string]net.Conn
	pending  *pendingTunnel

	decoded   sshtunnel.OpenRequest
	renamed   bool
	decodeErr error
}

// ---- bounded polling ----

// eventually polls cond for up to 10 seconds. It is used only where the API
// has no call that returns when the thing happens (a dropped connection
// noticed, a port released, goroutines ended).
func eventually(what string, cond func() bool) error {
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			return fmt.Errorf("gave up waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// ---- set-up ----

func (w *world) aDestinationServiceThatEchoes() error {
	addr, stop, err := startEcho()
	if err != nil {
		return err
	}
	var once sync.Once
	s := &w.tun
	s.echoAddr = addr
	s.echoStop = func() { once.Do(stop) }
	w.onCleanup(s.echoStop)
	return nil
}

func (w *world) anSSHServerInFrontOfTheDestination() error {
	s := &w.tun
	if s.echoAddr == "" {
		return errors.New("start the destination service first")
	}
	host, err := newEd25519Signer()
	if err != nil {
		return err
	}
	srv, err := startSSHServer(s.echoAddr, host)
	if err != nil {
		return err
	}
	s.srv = srv
	w.onCleanup(srv.stop)
	return nil
}

func (w *world) theSSHServerAcceptsThePassword(p string) error {
	w.tun.password = p
	w.tun.srv.setPassword(p)
	return nil
}

func (w *world) keyPair(name string) (ed25519.PrivateKey, error) {
	s := &w.tun
	if s.keys == nil {
		s.keys = map[string]ed25519.PrivateKey{}
	}
	if k, ok := s.keys[name]; ok {
		return k, nil
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	s.keys[name] = priv
	return priv, nil
}

func (w *world) theSSHServerAcceptsTheKeyPair(name string) error {
	priv, err := w.keyPair(name)
	if err != nil {
		return err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return err
	}
	w.tun.srv.acceptKey(signer.PublicKey())
	return nil
}

func (w *world) aKeyPairTheServerDoesNotKnow(name string) error {
	_, err := w.keyPair(name)
	return err
}

func (w *world) aSilentServer() error {
	srv, err := startSilent()
	if err != nil {
		return err
	}
	w.tun.silent = srv
	w.onCleanup(srv.stop)
	return nil
}

func (w *world) theFilesServiceIsConnected() error {
	s := &w.tun
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	s.outside = filepath.Join(w.dir, "outside")
	if err := os.MkdirAll(s.outside, 0o700); err != nil {
		return err
	}
	s.dlg = &fakeDialogs{}
	specs := files.DefaultRoots("linux", true, "", w.dir, filepath.Join(w.dir, "logs"), filepath.Join(w.dir, "temp"))
	m, err := files.NewManager(specs, files.WithDialogs(s.dlg))
	if err != nil {
		return err
	}
	for _, sp := range specs {
		if dir, ok := m.RootDir(sp.Name); !ok || !strings.HasPrefix(dir, w.dir+string(filepath.Separator)) {
			return fmt.Errorf("root %q is at %q, outside the scenario folder: refusing to run", sp.Name, dir)
		}
	}
	s.files = m
	return nil
}

func (w *world) beforeFirstUse(what string) error {
	if w.tun.svc != nil {
		return fmt.Errorf("%s must be set before the first tunnel is opened", what)
	}
	return nil
}

func (w *world) atMostTunnels(n int) error {
	if err := w.beforeFirstUse("the tunnel limit"); err != nil {
		return err
	}
	w.tun.limits.MaxTunnels = n
	return nil
}

func (w *world) eachTunnelMayCarry(n int) error {
	if err := w.beforeFirstUse("the connection limit"); err != nil {
		return err
	}
	w.tun.limits.MaxConns = n
	return nil
}

func (w *world) keepalives(every, within int) error {
	if err := w.beforeFirstUse("the keepalive timing"); err != nil {
		return err
	}
	w.tun.limits.KeepAliveInterval = time.Duration(every) * time.Millisecond
	w.tun.limits.KeepAliveTimeout = time.Duration(within) * time.Millisecond
	return nil
}

func (w *world) timeoutIs(key string, ms int) error {
	if err := w.beforeFirstUse("the timeout"); err != nil {
		return err
	}
	if w.tun.cfg == nil {
		w.tun.cfg = sshConfigMap{}
	}
	w.tun.cfg["sshtunnel."+key] = strconv.Itoa(ms)
	return nil
}

func (w *world) theSessionLogIsRecorded() error {
	if w.tun.logs == nil {
		w.tun.logs = &sshLog{}
	}
	return nil
}

func (w *world) theRequestIsMadeWithACancelledContext() error {
	w.tun.cancelled = true
	w.cd.cancelled = true
	return nil
}

// tunnelService builds the tunnel manager on first use, so Given steps can adjust
// limits, config and the key reader before it exists.
func (w *world) tunnelService() (*sshtunnel.Service, error) {
	s := &w.tun
	if s.svc != nil {
		return s.svc, nil
	}
	opts := []sshtunnel.Option{sshtunnel.WithLimits(s.limits)}
	if s.cfg != nil {
		opts = append(opts, sshtunnel.WithConfig(s.cfg))
	}
	if s.logs == nil {
		s.logs = &sshLog{}
	}
	opts = append(opts, sshtunnel.WithLogger(s.logs))
	if s.files != nil {
		opts = append(opts, sshtunnel.WithKeyReader(s.files))
	}
	var hosts sshtunnel.HostKeyStore // a nil store keeps keys in memory
	if s.store != nil {
		hosts = s.store
	}
	s.mgr = sshtunnel.NewManager(hosts, opts...)
	w.onCleanup(s.mgr.Shutdown)
	s.svc = sshtunnel.NewService(s.mgr)
	return s.svc, nil
}

func (w *world) ctx() (context.Context, context.CancelFunc) {
	if w.tun.cancelled {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, cancel
	}
	return context.WithCancel(context.Background())
}

// request returns the request being built. It points at the SSH server and
// the destination, with no credentials yet.
func (s *sshState) request() *sshtunnel.OpenRequest {
	if !s.reqInit {
		s.req = s.fresh()
		s.reqInit = true
	}
	return &s.req
}

func (s *sshState) fresh() sshtunnel.OpenRequest {
	r := sshtunnel.OpenRequest{Host: "127.0.0.1", Username: sshUser}
	if s.srv != nil {
		r.Host, r.Port = s.srv.host, s.srv.port
	}
	if host, port, err := net.SplitHostPort(s.echoAddr); err == nil {
		r.DstAddr = host
		r.DstPort, _ = strconv.Atoi(port)
	}
	return r
}

func (s *sshState) secret(v ...string) { s.secrets = append(s.secrets, v...) }

// ---- credentials ----

func (w *world) signInWithPassword(p string) error {
	w.tun.request().Password = p
	w.tun.secret(p)
	return nil
}

func pemOf(priv ed25519.PrivateKey, passphrase string) (string, error) {
	var (
		blk *pem.Block
		err error
	)
	if passphrase == "" {
		blk, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		blk, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(blk)), nil
}

func (w *world) signInWithKey(name, protect, give string, giveNone bool) error {
	priv, ok := w.tun.keys[name]
	if !ok {
		return fmt.Errorf("no key pair %q was created", name)
	}
	text, err := pemOf(priv, protect)
	if err != nil {
		return err
	}
	r := w.tun.request()
	r.PrivateKey, r.KeyGrant = text, ""
	if !giveNone {
		r.Passphrase = give
	} else {
		r.Passphrase = ""
	}
	w.tun.secret(text, protect, give)
	return nil
}

func (w *world) signInWithTheKeyPair(name string) error {
	return w.signInWithKey(name, "", "", false)
}

func (w *world) signInWithTheEncryptedKeyPair(name, pass string) error {
	return w.signInWithKey(name, pass, pass, false)
}

func (w *world) signInWithTheKeyPairAndAWrongPassphrase(name, pass, given string) error {
	return w.signInWithKey(name, pass, given, false)
}

func (w *world) signInWithTheKeyPairAndNoPassphrase(name, pass string) error {
	return w.signInWithKey(name, pass, "", true)
}

// pickKey writes the key to a file outside every files root and has the user
// "pick" it in the scripted dialog, which yields a one-time grant token.
func (w *world) pickKey(name, pass string) error {
	s := &w.tun
	if s.files == nil {
		return errors.New("connect the files service first")
	}
	priv, ok := s.keys[name]
	if !ok {
		return fmt.Errorf("no key pair %q was created", name)
	}
	text, err := pemOf(priv, pass)
	if err != nil {
		return err
	}
	path := filepath.Join(s.outside, name+".pem")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	s.dlg.queue(path)
	grants, err := s.files.ChooseOpenFile(context.Background(), files.ChooseOptions{})
	if err != nil {
		return err
	}
	if len(grants) != 1 {
		return fmt.Errorf("the dialog gave %d grants, want 1", len(grants))
	}
	r := s.request()
	r.PrivateKey, r.KeyGrant, r.Passphrase = "", grants[0].Token, pass
	s.secret(text, pass, grants[0].Token)
	return nil
}

func (w *world) signInWithTheKeyPairPicked(name string) error { return w.pickKey(name, "") }

func (w *world) signInWithTheEncryptedKeyPairPicked(name, pass string) error {
	return w.pickKey(name, pass)
}

func (w *world) signInWithNotAKey() error {
	r := w.tun.request()
	r.PrivateKey, r.KeyGrant = "this is not a private key", ""
	w.tun.secret(r.PrivateKey)
	return nil
}

func (w *world) signInWithAnUnissuedGrant() error {
	r := w.tun.request()
	r.PrivateKey, r.KeyGrant = "", forgedToken
	w.tun.secret(forgedToken)
	return nil
}

// ---- opening ----

func (w *world) noteBaseline() {
	if w.tun.baseline == 0 {
		w.tun.baseline = runtime.NumGoroutine()
	}
}

func (w *world) openWith(r sshtunnel.OpenRequest) (sshtunnel.OpenResult, error) {
	svc, err := w.tunnelService()
	if err != nil {
		return sshtunnel.OpenResult{}, err
	}
	w.noteBaseline()
	ctx, cancel := w.ctx()
	defer cancel()
	start := time.Now()
	res, err := svc.Open(ctx, r)
	w.tun.elapsed = time.Since(start)
	w.tun.last = res
	if err == nil {
		w.tun.tunnels = append(w.tun.tunnels, res)
	}
	return res, err
}

func (w *world) iOpenTheTunnel() error {
	_, err := w.openWith(*w.tun.request())
	return w.record(err)
}

func (w *world) iOpenNTunnels(n int) error {
	for i := 0; i < n; i++ {
		if _, err := w.openWith(*w.tun.request()); err != nil {
			return w.record(fmt.Errorf("tunnel %d of %d: %w", i+1, n, err))
		}
	}
	return w.record(nil)
}

func (w *world) iOpenNTunnelsAtOnce(n int) error {
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	w.noteBaseline()
	req := *w.tun.request()
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := svc.Open(context.Background(), req)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			if err == nil {
				w.tun.tunnels = append(w.tun.tunnels, res)
			}
		}()
	}
	wg.Wait()
	return w.record(firstErr)
}

func (w *world) iAskForTunnelToDestinationPort(port int) error {
	w.tun.request().DstPort = port
	return nil
}

func (w *world) throughAnSSHServerNotListening() error {
	port, err := freePort()
	if err != nil {
		return err
	}
	w.tun.request().Port = port
	return nil
}

func (w *world) aNonSSHServer() error {
	srv, err := startNonSSH()
	if err != nil {
		return err
	}
	w.tun.nonSSH = srv
	w.onCleanup(srv.stop)
	return nil
}

func (w *world) throughTheNonSSHServer() error {
	if w.tun.nonSSH == nil {
		return errors.New("start the non-SSH server first")
	}
	w.tun.request().Port = w.tun.nonSSH.port
	return nil
}

func (w *world) throughTheSilentServer() error {
	if w.tun.silent == nil {
		return errors.New("start the silent server first")
	}
	w.tun.request().Port = w.tun.silent.port
	return nil
}

func (w *world) theDestinationIsNotRunning() error {
	w.tun.echoStop()
	return nil
}

func (w *world) theServerNeverAnswersDestinationRequests() error {
	w.tun.srv.setStall(true)
	return nil
}

func (w *world) theServerNeverAnswersKeepalives() error {
	w.tun.srv.setSilentRequests(true)
	return nil
}

func (w *world) theServerDropsEveryConnection() error {
	w.tun.srv.dropAll()
	return nil
}

func (w *world) theApplicationShutsTheTunnelsDown() error {
	if _, err := w.tunnelService(); err != nil {
		return err
	}
	w.tun.mgr.Shutdown()
	return nil
}

// ---- pending opens ----

func (w *world) iStartOpeningToTheSilentServer() error {
	s := &w.tun
	if s.silent == nil {
		return errors.New("start the silent server first")
	}
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	w.noteBaseline()
	req := *s.request()
	req.Port = s.silent.port
	ctx, cancel := context.WithCancel(context.Background())
	p := &pendingTunnel{cancel: cancel, done: make(chan struct{})}
	s.pending = p
	w.onCleanup(cancel)
	go func() {
		defer close(p.done)
		p.res, p.err = svc.Open(ctx, req)
	}()
	// The server has accepted the connection, so the open is now waiting for
	// a handshake that will never come.
	select {
	case <-s.silent.accepted:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("the attempt never reached the silent server")
	}
}

func (w *world) iCancelThePendingOpen() error {
	if w.tun.pending == nil {
		return errors.New("no open is pending")
	}
	w.tun.pending.cancel()
	return nil
}

func (w *world) thePendingOpenFailsWith(kind string) error {
	p := w.tun.pending
	if p == nil {
		return errors.New("no open is pending")
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		return errors.New("the pending open did not end")
	}
	return kindError(p.err, kind)
}

func (w *world) openingAnotherTunnelFailsWith(kind string) error {
	_, err := w.openWith(w.workingRequest())
	return kindError(err, kind)
}

// workingRequest is a request that should succeed against the SSH server.
func (w *world) workingRequest() sshtunnel.OpenRequest {
	r := w.tun.fresh()
	r.Password = w.tun.password
	return r
}

func (w *world) aTunnelCanThenBeOpened() error {
	_, err := w.openWith(w.workingRequest())
	if err != nil {
		return fmt.Errorf("opening a tunnel through the working SSH server failed: %w", err)
	}
	return nil
}

func kindError(err error, kind string) error {
	want, ok := failureKinds[kind]
	if !ok {
		return fmt.Errorf("unknown failure kind %q", kind)
	}
	if err == nil {
		return fmt.Errorf("expected %s, but the call succeeded", kind)
	}
	if !errors.Is(err, want) {
		return fmt.Errorf("expected %s (%v), got: %v", kind, want, err)
	}
	return nil
}

// ---- status and closing ----

func (w *world) currentTunnel() (sshtunnel.OpenResult, error) {
	if len(w.tun.tunnels) == 0 {
		return sshtunnel.OpenResult{}, errors.New("no tunnel has been opened")
	}
	return w.tun.tunnels[len(w.tun.tunnels)-1], nil
}

func (w *world) nthTunnel(i int) (sshtunnel.OpenResult, error) {
	if i >= len(w.tun.tunnels) {
		return sshtunnel.OpenResult{}, fmt.Errorf("tunnel %d was not opened", i+1)
	}
	return w.tun.tunnels[i], nil
}

func (w *world) statusOf(id string) error {
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	st, err := svc.Status(context.Background(), id)
	w.tun.status = st
	return w.record(err)
}

func (w *world) iAskForTheStatusOfTheTunnel() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	return w.statusOf(t.ID)
}

func (w *world) iAskForTheStatusOfTunnelNamed(id string) error { return w.statusOf(id) }

func (w *world) closeID(id string) error {
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	return w.record(svc.Close(context.Background(), id))
}

func (w *world) iCloseTheTunnel() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	return w.closeID(t.ID)
}

func (w *world) iCloseTheFirstTunnel() error {
	t, err := w.nthTunnel(0)
	if err != nil {
		return err
	}
	return w.closeID(t.ID)
}

func (w *world) iCloseTunnelNamed(id string) error { return w.closeID(id) }

func (w *world) iCloseAllTunnels() error {
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	return w.record(svc.CloseAll(context.Background()))
}

func (w *world) theTunnelIsReportedAs(state string) error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	if w.tun.status.State != state {
		return fmt.Errorf("the tunnel is %q, want %q", w.tun.status.State, state)
	}
	if w.tun.status.LocalPort != t.LocalPort {
		return fmt.Errorf("status reports port %d, Open returned %d", w.tun.status.LocalPort, t.LocalPort)
	}
	return nil
}

func (w *world) theTunnelIsEventuallyReportedAs(state string) error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	return eventually("the tunnel to be reported as "+state, func() bool {
		st, err := svc.Status(context.Background(), t.ID)
		return err == nil && st.State == state
	})
}

func (w *world) askingForAnyTunnelIsUnknown() error {
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	for i, t := range w.tun.tunnels {
		if _, err := svc.Status(context.Background(), t.ID); !errors.Is(err, sshtunnel.ErrNotFound) {
			return fmt.Errorf("status of tunnel %d = %v, want an unknown tunnel error", i+1, err)
		}
	}
	return nil
}

// ---- observing the tunnel ----

func portAccepts(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func echoOnce(c net.Conn) error {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		return err
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	if string(buf) != "ping" {
		return fmt.Errorf("got %q back, want %q", buf, "ping")
	}
	return nil
}

func dialLocal(port int) (net.Conn, error) {
	return net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 5*time.Second)
}

func (w *world) dataComesBackFrom(t sshtunnel.OpenResult) error {
	c, err := dialLocal(t.LocalPort)
	if err != nil {
		return err
	}
	defer c.Close()
	return echoOnce(c)
}

func (w *world) dataComesBack() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	return w.dataComesBackFrom(t)
}

func (w *world) theSecondTunnelStillCarriesData() error {
	t, err := w.nthTunnel(1)
	if err != nil {
		return err
	}
	return w.dataComesBackFrom(t)
}

func (w *world) theTunnelHasAPortAndAnID() error {
	r := w.tun.last
	if r.ID == "" || r.LocalPort < 1 || r.LocalPort > 65535 {
		return fmt.Errorf("result = %+v", r)
	}
	return nil
}

func (w *world) noTunnelWasCreated() error {
	if r := w.tun.last; r != (sshtunnel.OpenResult{}) {
		return fmt.Errorf("the failed call returned %+v", r)
	}
	return nil
}

func (w *world) tunnelsAreDistinct() error {
	if len(w.tun.tunnels) < 2 {
		return errors.New("fewer than two tunnels were opened")
	}
	ids, ports := map[string]bool{}, map[int]bool{}
	for _, t := range w.tun.tunnels {
		if ids[t.ID] || ports[t.LocalPort] {
			return fmt.Errorf("tunnel %+v repeats an identifier or a port", t)
		}
		ids[t.ID], ports[t.LocalPort] = true, true
	}
	return nil
}

func (w *world) localPortReachableOnLoopback() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	if !portAccepts(t.LocalPort) {
		return fmt.Errorf("port %d does not accept connections on 127.0.0.1", t.LocalPort)
	}
	return nil
}

// theLocalPortIsNotReachableElsewhere dials the port on every other address
// this machine has. An address only counts if a listener can be bound to it,
// so the check cannot pass just because the address does not exist; if none
// qualifies the scenario fails instead of passing vacuously.
func (w *world) theLocalPortIsNotReachableElsewhere() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	candidates := []string{"127.0.0.2", "::1"}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
				candidates = append(candidates, ipn.IP.String())
			}
		}
	}
	probed := 0
	for _, ip := range candidates {
		l, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
		if err != nil {
			continue // not an address this machine can use
		}
		l.Close()
		probed++
		c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(t.LocalPort)), 2*time.Second)
		if err == nil {
			c.Close()
			return fmt.Errorf("port %d accepts connections on %s", t.LocalPort, ip)
		}
	}
	if probed == 0 {
		return errors.New("this machine has no usable address besides 127.0.0.1, so the check would prove nothing")
	}
	return nil
}

func (w *world) theTunnelsPortNoLongerAccepts() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	return noAccept(t.LocalPort)
}

func (w *world) theFirstTunnelsPortNoLongerAccepts() error {
	t, err := w.nthTunnel(0)
	if err != nil {
		return err
	}
	return noAccept(t.LocalPort)
}

func (w *world) noTunnelPortAccepts() error {
	for i, t := range w.tun.tunnels {
		if err := noAccept(t.LocalPort); err != nil {
			return fmt.Errorf("tunnel %d: %w", i+1, err)
		}
	}
	return nil
}

func noAccept(port int) error {
	if portAccepts(port) {
		return fmt.Errorf("port %d still accepts connections", port)
	}
	return nil
}

func (w *world) theTunnelsPortEventuallyNoLongerAccepts() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	return eventually("the local port to be released", func() bool { return !portAccepts(t.LocalPort) })
}

// everyGoroutineHasEnded compares with the count taken just before the first
// tunnel of the scenario, once the servers were already running. Goroutines of
// earlier scenarios can only make the count fall, never rise, so this cannot
// fail spuriously.
func (w *world) everyGoroutineHasEnded() error {
	if w.tun.baseline == 0 {
		return errors.New("no tunnel was ever opened in this scenario")
	}
	var n int
	err := eventually("the tunnel goroutines to end", func() bool {
		n = runtime.NumGoroutine()
		return n <= w.tun.baseline
	})
	if err != nil {
		buf := make([]byte, 1<<16)
		return fmt.Errorf("%w: %d goroutines, %d before the first tunnel\n%s", err, n, w.tun.baseline, buf[:runtime.Stack(buf, true)])
	}
	return nil
}

func (w *world) theAttemptEndedWithin(seconds int) error {
	if limit := time.Duration(seconds) * time.Second; w.tun.elapsed > limit {
		return fmt.Errorf("the attempt took %v, more than %v", w.tun.elapsed, limit)
	}
	return nil
}

func (w *world) theSSHServerSawNoConnection() error {
	if n := w.tun.srv.attempts.Load(); n != 0 {
		return fmt.Errorf("the SSH server saw %d connection attempts", n)
	}
	return nil
}

// ---- connections to the local port ----

func (w *world) iOpenConnection(name string) error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	c, err := dialLocal(t.LocalPort)
	if err != nil {
		return err
	}
	if w.tun.conns == nil {
		w.tun.conns = map[string]net.Conn{}
	}
	w.tun.conns[name] = c
	w.onCleanup(func() { c.Close() })
	return nil
}

func (w *world) connection(name string) (net.Conn, error) {
	c, ok := w.tun.conns[name]
	if !ok {
		return nil, fmt.Errorf("connection %q was not opened", name)
	}
	return c, nil
}

func (w *world) connectionGetsDataBack(name string) error {
	c, err := w.connection(name)
	if err != nil {
		return err
	}
	return echoOnce(c)
}

func (w *world) connectionIsClosedByTheTunnel(name string) error {
	c, err := w.connection(name)
	if err != nil {
		return err
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Read(make([]byte, 1))
	if err == nil {
		return fmt.Errorf("connection %q received data instead of being closed", name)
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("connection %q was still open after 5 seconds", name)
	}
	return nil
}

func (w *world) iCloseConnection(name string) error {
	c, err := w.connection(name)
	if err != nil {
		return err
	}
	return c.Close()
}

func (w *world) aNewConnectionEventuallyGetsDataBack() error {
	t, err := w.currentTunnel()
	if err != nil {
		return err
	}
	return eventually("a connection slot to be freed", func() bool {
		c, err := dialLocal(t.LocalPort)
		if err != nil {
			return false
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(time.Second))
		if _, err := c.Write([]byte("ping")); err != nil {
			return false
		}
		buf := make([]byte, 4)
		_, err = io.ReadFull(c, buf)
		return err == nil
	})
}

// ---- host keys ----

func newEd25519Signer() (ssh.Signer, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

func (w *world) serverAddr() string {
	return net.JoinHostPort(w.tun.srv.host, strconv.Itoa(w.tun.srv.port))
}

func (w *world) hostKeysAreKeptInAFile() error {
	if err := w.beforeFirstUse("the host key store"); err != nil {
		return err
	}
	s := &w.tun
	s.hostFile = filepath.Join(w.dir, "config", "known_hosts")
	s.store = sshtunnel.NewFileHostKeys(s.hostFile)
	return nil
}

func (w *world) theServerShowsADifferentHostKey() error {
	h, err := newEd25519Signer()
	if err != nil {
		return err
	}
	w.tun.srv.setHostSigners(h)
	return nil
}

func (w *world) theServerShowsOnlyAnotherKeyType() error {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	h, err := ssh.NewSignerFromKey(k)
	if err != nil {
		return err
	}
	w.tun.srv.setHostSigners(h)
	return nil
}

func (w *world) theServerHasHostKeysOfThreeTypes() error {
	ed, err := newEd25519Signer()
	if err != nil {
		return err
	}
	ek, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	es, err := ssh.NewSignerFromKey(ek)
	if err != nil {
		return err
	}
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	rs, err := ssh.NewSignerFromKey(rk)
	if err != nil {
		return err
	}
	w.tun.srv.setHostSigners(ed, es, rs)
	return nil
}

func (w *world) knownHostsKeys(n int) error {
	if w.tun.store == nil {
		return errors.New("host keys are not kept in a file in this scenario")
	}
	keys, err := w.tun.store.Known(w.serverAddr())
	if err != nil {
		return err
	}
	if len(keys) != n {
		return fmt.Errorf("the known hosts file holds %d keys for the SSH server, want %d", len(keys), n)
	}
	return nil
}

func (w *world) knownHostsOwnerOnly() error {
	if runtime.GOOS == "windows" {
		return nil // permission bits do not apply
	}
	st, err := os.Stat(w.tun.hostFile)
	if err != nil {
		return err
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("known hosts file mode is %v, want -rw-------", perm)
	}
	return nil
}

// otherKeyLine is a well formed known-hosts line for server name.
func otherKeyLine(name string, key ssh.PublicKey) string {
	return fmt.Sprintf("%s %s %s\n", name, key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()))
}

func (w *world) appendToKnownHosts(text string) error {
	if w.tun.hostFile == "" {
		return errors.New("host keys are not kept in a file in this scenario")
	}
	if err := os.MkdirAll(filepath.Dir(w.tun.hostFile), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(w.tun.hostFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (w *world) knownHostsEntryCount() (int, error) {
	b, err := os.ReadFile(w.tun.hostFile)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			n++
		}
	}
	return n, nil
}

func (w *world) padKnownHosts(count int) error {
	signer, err := newEd25519Signer()
	if err != nil {
		return err
	}
	var sb strings.Builder
	for i := 0; i < count; i++ {
		sb.WriteString(otherKeyLine(fmt.Sprintf("other-%d.example:22", i), signer.PublicKey()))
	}
	return w.appendToKnownHosts(sb.String())
}

func (w *world) knownHostsAlreadyHolds(n int) error { return w.padKnownHosts(n) }

func (w *world) knownHostsIsFilledTo(total int) error {
	have, err := w.knownHostsEntryCount()
	if err != nil {
		return err
	}
	return w.padKnownHosts(total - have)
}

func (w *world) knownHostsHoldsInAll(n int) error {
	got, err := w.knownHostsEntryCount()
	if err != nil {
		return err
	}
	if got != n {
		return fmt.Errorf("the known hosts file holds %d entries, want %d", got, n)
	}
	return nil
}

func (w *world) knownHostsIsAFolder() error {
	if w.tun.hostFile == "" {
		return errors.New("host keys are not kept in a file in this scenario")
	}
	return os.MkdirAll(w.tun.hostFile, 0o700)
}

func (w *world) knownHostsTrustsAnotherKey() error {
	other, err := newEd25519Signer()
	if err != nil {
		return err
	}
	return w.appendToKnownHosts(otherKeyLine(w.serverAddr(), other.PublicKey()))
}

func (w *world) knownHostsHasADamagedLine(damage string) error {
	addr := w.serverAddr()
	signer, err := newEd25519Signer()
	if err != nil {
		return err
	}
	b64 := base64.StdEncoding.EncodeToString(signer.PublicKey().Marshal())
	var line string
	switch damage {
	case "a key that is not valid base64":
		line = addr + " ssh-ed25519 !!!notbase64"
	case "only two fields":
		line = addr + " ssh-ed25519"
	case "a key that is cut short":
		line = addr + " ssh-ed25519 AAAA"
	case "a key type that does not match its key":
		line = addr + " ssh-rsa " + b64
	case "four fields":
		line = addr + " ssh-ed25519 " + b64 + " extra"
	default:
		return fmt.Errorf("unknown damage %q", damage)
	}
	w.tun.damaged = line
	return w.appendToKnownHosts(line + "\n")
}

func (w *world) knownHostsHasADamagedLineForAnother() error {
	w.tun.damaged = "other.example:22 ssh-ed25519 !!!notbase64"
	return w.appendToKnownHosts(w.tun.damaged + "\n")
}

func (w *world) knownHostsStillHoldsDamagedLine() error {
	b, err := os.ReadFile(w.tun.hostFile)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l == w.tun.damaged {
			return nil
		}
	}
	return fmt.Errorf("the damaged line %q is gone from the known hosts file", w.tun.damaged)
}

// removeServerFromKnownHosts is the documented recovery for a re-keyed
// server: the user deletes the host's line by hand.
func (w *world) removeServerFromKnownHosts() error {
	b, err := os.ReadFile(w.tun.hostFile)
	if err != nil {
		return err
	}
	var keep []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if !strings.HasPrefix(l, w.serverAddr()+" ") {
			keep = append(keep, l)
		}
	}
	return os.WriteFile(w.tun.hostFile, []byte(strings.Join(keep, "\n")+"\n"), 0o600)
}

// ---- request validation ----

func describedText(desc string) (string, error) {
	switch desc {
	case "empty":
		return "", nil
	case "containing a space":
		return "a b", nil
	case "containing a line break":
		return "a\nb", nil
	case "containing a NUL byte":
		return "a\x00b", nil
	}
	var n int
	if _, err := fmt.Sscanf(desc, "of %d characters", &n); err == nil && n > 0 {
		return strings.Repeat("a", n), nil
	}
	return "", fmt.Errorf("unknown text description %q", desc)
}

func (w *world) iAskForATunnelWhoseTextFieldIs(field, desc string) error {
	v, err := describedText(desc)
	if err != nil {
		return err
	}
	r := w.tun.request()
	switch field {
	case "host":
		r.Host = v
	case "destination address":
		r.DstAddr = v
	case "username":
		r.Username = v
	case "password":
		r.Password = v
	case "passphrase":
		r.Passphrase = v
	case "private key":
		r.PrivateKey = v
	default:
		return fmt.Errorf("unknown field %q", field)
	}
	return nil
}

func (w *world) iAskForATunnelWhosePortIs(field string, port int) error {
	r := w.tun.request()
	switch field {
	case "SSH port":
		r.Port = port
	case "destination port":
		r.DstPort = port
	default:
		return fmt.Errorf("unknown field %q", field)
	}
	return nil
}

func (w *world) iAskForATunnelWithNoCredentials() error {
	r := w.tun.request()
	r.Password, r.PrivateKey, r.KeyGrant = "", "", ""
	return nil
}

func (w *world) iAskForATunnelWithKeyAndGrant() error {
	r := w.tun.request()
	r.PrivateKey, r.KeyGrant = "some key", "some grant"
	return nil
}

// decode runs the JSON decoding the web view's request goes through before
// the service is called.
func (w *world) decode(field string, value any) error {
	body := map[string]any{
		"host": "ssh.example", "port": 22, "username": "u", "password": "p",
		"dstAddr": "10.0.0.5", "dstPort": 9042,
	}
	switch field {
	case "SSH port":
		body["port"] = value
	case "destination port":
		body["dstPort"] = value
	default:
		return fmt.Errorf("unknown field %q", field)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	w.tun.decoded = sshtunnel.OpenRequest{}
	w.tun.decodeErr = json.Unmarshal(raw, &w.tun.decoded)
	return w.record(w.tun.decodeErr)
}

func (w *world) theWebViewSendsPortAsNumber(field string, n int) error { return w.decode(field, n) }
func (w *world) theWebViewSendsPortAsText(field, text string) error    { return w.decode(field, text) }

func (w *world) theDecodedRequestHasSSHPort(n int) error {
	if w.tun.decoded.Port != n {
		return fmt.Errorf("decoded SSH port = %d, want %d", w.tun.decoded.Port, n)
	}
	return nil
}

func (w *world) theRequestIsRefusedBeforeTheService() error {
	var ute *json.UnmarshalTypeError
	if !errors.As(w.tun.decodeErr, &ute) {
		return fmt.Errorf("decoding gave %v, want a type error", w.tun.decodeErr)
	}
	return nil
}

// ---- secrecy ----

func (w *world) iOpenATunnelWith(problem string) error {
	s := &w.tun
	r := s.fresh()
	r.Password = "correct horse"
	s.secret("correct horse")
	var pre func() error
	switch problem {
	case "a wrong password":
		r.Password = "wrong horse"
		s.secret("wrong horse")
	case "an SSH server that is not listening":
		port, err := freePort()
		if err != nil {
			return err
		}
		r.Port = port
	case "a destination that refuses":
		s.echoStop()
	case "text that is not a private key":
		r.Password, r.PrivateKey = "", "this is not a private key"
	case "a wrong passphrase":
		priv, err := w.keyPair("alice")
		if err != nil {
			return err
		}
		text, err := pemOf(priv, "open sesame")
		if err != nil {
			return err
		}
		r.Password, r.PrivateKey, r.Passphrase = "", text, "close sesame"
		s.secret(text, "open sesame", "close sesame")
	case "a key grant that was never issued":
		r.Password, r.KeyGrant = "", forgedToken
		s.secret(forgedToken)
	case "a changed host key":
		pre = func() error {
			if _, err := w.openWith(r); err != nil {
				return err
			}
			if err := w.theServerShowsADifferentHostKey(); err != nil {
				return err
			}
			return w.iCloseAllTunnelsQuietly()
		}
	case "a malformed request":
		r.Host = "not a host"
	default:
		return fmt.Errorf("unknown problem %q", problem)
	}
	if pre != nil {
		if err := pre(); err != nil {
			return err
		}
	}
	_, err := w.openWith(r)
	return w.record(err)
}

func (w *world) iCloseAllTunnelsQuietly() error {
	svc, err := w.tunnelService()
	if err != nil {
		return err
	}
	return svc.CloseAll(context.Background())
}

func (w *world) secretStrings() []string {
	s := &w.tun
	out := []string{"127.0.0.1", sshUser}
	if s.srv != nil {
		out = append(out, strconv.Itoa(s.srv.port))
	}
	for _, v := range s.secrets {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (w *world) theErrorMentionsNothingSecret() error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	for _, v := range w.secretStrings() {
		if strings.Contains(w.err.Error(), v) {
			return fmt.Errorf("the error text %q contains %q", w.err, v)
		}
	}
	return nil
}

func (w *world) theSessionLogHasLines() error {
	if len(w.tun.logs.all()) == 0 {
		return errors.New("nothing was logged")
	}
	return nil
}

func (w *world) noLogLineMentionsAnythingSecret() error {
	for _, line := range w.tun.logs.all() {
		for _, v := range w.secretStrings() {
			if strings.Contains(line, v) {
				return fmt.Errorf("log line %q contains %q", line, v)
			}
		}
	}
	return nil
}

// ---- bound surface ----

func (w *world) theTunnelServiceCanBeCalledOnlyThrough(t *godog.Table) error {
	var want []string
	for _, row := range t.Rows {
		want = append(want, row.Cells[0].Value)
	}
	slices.Sort(want)
	typ := reflect.TypeOf(&sshtunnel.Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	return nil
}

func (w *world) theBoundTunnelServiceEmbedsNothing() error {
	typ := reflect.TypeOf(sshtunnel.Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", typ.Field(i).Type)
		}
	}
	return nil
}

func registerSSHTunnel(sc *godog.ScenarioContext, w *world) {
	// set-up
	sc.Step(`^a destination service that echoes what it receives$`, w.aDestinationServiceThatEchoes)
	sc.Step(`^an SSH server in front of the destination$`, w.anSSHServerInFrontOfTheDestination)
	sc.Step(`^the SSH server accepts the password "([^"]*)"$`, w.theSSHServerAcceptsThePassword)
	sc.Step(`^the SSH server accepts the key pair "([^"]*)"$`, w.theSSHServerAcceptsTheKeyPair)
	sc.Step(`^a key pair "([^"]*)" the server does not know$`, w.aKeyPairTheServerDoesNotKnow)
	sc.Step(`^a server that accepts connections but never speaks SSH$`, w.aSilentServer)
	sc.Step(`^the files service is connected$`, w.theFilesServiceIsConnected)
	sc.Step(`^at most (\d+) tunnels? may be open$`, w.atMostTunnels)
	sc.Step(`^each tunnel may carry (\d+) connections? at a time$`, w.eachTunnelMayCarry)
	sc.Step(`^keepalives are sent every (\d+) milliseconds and must be answered within (\d+) milliseconds$`, w.keepalives)
	sc.Step(`^the ready timeout is (\d+) milliseconds$`, func(ms int) error { return w.timeoutIs("readyTimeout", ms) })
	sc.Step(`^the forward timeout is (\d+) milliseconds$`, func(ms int) error { return w.timeoutIs("forwardTimeout", ms) })
	sc.Step(`^the session log is recorded$`, w.theSessionLogIsRecorded)
	sc.Step(`^the request is made with an already cancelled context$`, w.theRequestIsMadeWithACancelledContext)
	sc.Step(`^the SSH server never answers requests to reach the destination$`, w.theServerNeverAnswersDestinationRequests)
	sc.Step(`^the SSH server never answers keepalives$`, w.theServerNeverAnswersKeepalives)
	sc.Step(`^the destination service is not running$`, w.theDestinationIsNotRunning)

	// credentials
	sc.Step(`^I (?:also )?sign in with the password "([^"]*)"$`, w.signInWithPassword)
	sc.Step(`^I sign in with the key pair "([^"]*)"$`, w.signInWithTheKeyPair)
	sc.Step(`^I sign in with the key pair "([^"]*)" protected by the passphrase "([^"]*)"$`, w.signInWithTheEncryptedKeyPair)
	sc.Step(`^I sign in with the key pair "([^"]*)" protected by the passphrase "([^"]*)" but give the passphrase "([^"]*)"$`, w.signInWithTheKeyPairAndAWrongPassphrase)
	sc.Step(`^I sign in with the key pair "([^"]*)" protected by the passphrase "([^"]*)" but give no passphrase$`, w.signInWithTheKeyPairAndNoPassphrase)
	sc.Step(`^I sign in with the key pair "([^"]*)" picked in a file dialog$`, w.signInWithTheKeyPairPicked)
	sc.Step(`^I sign in with the key pair "([^"]*)" protected by the passphrase "([^"]*)" picked in a file dialog$`, w.signInWithTheEncryptedKeyPairPicked)
	sc.Step(`^I sign in with text that is not a private key$`, w.signInWithNotAKey)
	sc.Step(`^I sign in with a key grant that was never issued$`, w.signInWithAnUnissuedGrant)

	// opening
	sc.Step(`^I open the tunnel$`, w.iOpenTheTunnel)
	sc.Step(`^I open (\d+) tunnels$`, w.iOpenNTunnels)
	sc.Step(`^I open (\d+) tunnels at the same time$`, w.iOpenNTunnelsAtOnce)
	sc.Step(`^I ask for a tunnel to destination port (\d+)$`, w.iAskForTunnelToDestinationPort)
	sc.Step(`^I ask for a tunnel through an SSH server that is not listening$`, w.throughAnSSHServerNotListening)
	sc.Step(`^a server that answers with something other than SSH and hangs up$`, w.aNonSSHServer)
	sc.Step(`^I ask for a tunnel through the non-SSH server$`, w.throughTheNonSSHServer)
	sc.Step(`^I ask for a tunnel through the silent server$`, w.throughTheSilentServer)
	sc.Step(`^I start opening a tunnel to the silent server$`, w.iStartOpeningToTheSilentServer)
	sc.Step(`^I cancel the pending open$`, w.iCancelThePendingOpen)
	sc.Step(`^the pending open fails with (an? [a-z ]+ error)$`, w.thePendingOpenFailsWith)
	sc.Step(`^opening another tunnel fails with (an? [a-z ]+ error)$`, w.openingAnotherTunnelFailsWith)
	sc.Step(`^a tunnel can then be opened through the working SSH server$`, w.aTunnelCanThenBeOpened)
	sc.Step(`^the application shuts the tunnels down$`, w.theApplicationShutsTheTunnelsDown)
	sc.Step(`^the SSH server drops every connection$`, w.theServerDropsEveryConnection)

	// status and closing
	sc.Step(`^I ask for the status of the tunnel$`, w.iAskForTheStatusOfTheTunnel)
	sc.Step(`^I ask for the status of the tunnel "([^"]*)"$`, w.iAskForTheStatusOfTunnelNamed)
	sc.Step(`^I close the tunnel$`, w.iCloseTheTunnel)
	sc.Step(`^I close the first tunnel$`, w.iCloseTheFirstTunnel)
	sc.Step(`^I close the tunnel "([^"]*)"$`, w.iCloseTunnelNamed)
	sc.Step(`^I close all tunnels$`, w.iCloseAllTunnels)
	sc.Step(`^the tunnel is reported as "([^"]*)" on its local port$`, w.theTunnelIsReportedAs)
	sc.Step(`^the tunnel is eventually reported as "([^"]*)"$`, w.theTunnelIsEventuallyReportedAs)
	sc.Step(`^asking for the status of any of the tunnels fails with an unknown tunnel error$`, w.askingForAnyTunnelIsUnknown)

	// observations
	sc.Step(`^the tunnel has a local port and an identifier$`, w.theTunnelHasAPortAndAnID)
	sc.Step(`^no tunnel was created$`, w.noTunnelWasCreated)
	sc.Step(`^the tunnels have different local ports and identifiers$`, w.tunnelsAreDistinct)
	sc.Step(`^data sent through the tunnel's local port comes back from the destination$`, w.dataComesBack)
	sc.Step(`^the second tunnel still carries data$`, w.theSecondTunnelStillCarriesData)
	sc.Step(`^the tunnel's local port is reachable on 127\.0\.0\.1$`, w.localPortReachableOnLoopback)
	sc.Step(`^the tunnel's local port is not reachable on any other address of this machine$`, w.theLocalPortIsNotReachableElsewhere)
	sc.Step(`^the tunnel's local port no longer accepts connections$`, w.theTunnelsPortNoLongerAccepts)
	sc.Step(`^the first tunnel's local port no longer accepts connections$`, w.theFirstTunnelsPortNoLongerAccepts)
	sc.Step(`^none of the tunnels' local ports accepts connections$`, w.noTunnelPortAccepts)
	sc.Step(`^the tunnel's local port eventually no longer accepts connections$`, w.theTunnelsPortEventuallyNoLongerAccepts)
	sc.Step(`^every goroutine started for the tunnels has ended$`, w.everyGoroutineHasEnded)
	sc.Step(`^the attempt ended within (\d+) seconds$`, w.theAttemptEndedWithin)
	sc.Step(`^the SSH server saw no connection attempt$`, w.theSSHServerSawNoConnection)

	// connections
	sc.Step(`^I open connection "([^"]*)" to the tunnel's local port$`, w.iOpenConnection)
	sc.Step(`^connection "([^"]*)" gets its data back$`, w.connectionGetsDataBack)
	sc.Step(`^connection "([^"]*)" is closed by the tunnel$`, w.connectionIsClosedByTheTunnel)
	sc.Step(`^I close connection "([^"]*)"$`, w.iCloseConnection)
	sc.Step(`^a new connection to the tunnel's local port eventually gets its data back$`, w.aNewConnectionEventuallyGetsDataBack)

	// host keys
	sc.Step(`^host keys are kept in a known hosts file$`, w.hostKeysAreKeptInAFile)
	sc.Step(`^the SSH server shows a different host key$`, w.theServerShowsADifferentHostKey)
	sc.Step(`^the SSH server shows only a host key of another type$`, w.theServerShowsOnlyAnotherKeyType)
	sc.Step(`^the SSH server has host keys of three types$`, w.theServerHasHostKeysOfThreeTypes)
	sc.Step(`^the known hosts file holds exactly (\d+) keys? for the SSH server$`, w.knownHostsKeys)
	sc.Step(`^the known hosts file is readable and writable by its owner only$`, w.knownHostsOwnerOnly)
	sc.Step(`^the known hosts file has a damaged line for the SSH server: (.+)$`, w.knownHostsHasADamagedLine)
	sc.Step(`^the known hosts file has a damaged line for another server$`, w.knownHostsHasADamagedLineForAnother)
	sc.Step(`^the known hosts file still holds that damaged line$`, w.knownHostsStillHoldsDamagedLine)
	sc.Step(`^the SSH server's line is removed from the known hosts file$`, w.removeServerFromKnownHosts)
	sc.Step(`^the known hosts file already trusts another key for the SSH server$`, w.knownHostsTrustsAnotherKey)
	sc.Step(`^the known hosts file already holds (\d+) entries for other servers$`, w.knownHostsAlreadyHolds)
	sc.Step(`^the known hosts file is filled to (\d+) entries with other servers$`, w.knownHostsIsFilledTo)
	sc.Step(`^the known hosts file holds (\d+) entr(?:y|ies) in all$`, w.knownHostsHoldsInAll)
	sc.Step(`^the known hosts file is a folder instead of a file$`, w.knownHostsIsAFolder)

	// request validation
	sc.Step(`^I ask for a tunnel whose (host|destination address|username|password|passphrase|private key) is (.+)$`, w.iAskForATunnelWhoseTextFieldIs)
	sc.Step(`^I ask for a tunnel whose (SSH port|destination port) is (-?\d+)$`, w.iAskForATunnelWhosePortIs)
	sc.Step(`^I ask for a tunnel with no credentials$`, w.iAskForATunnelWithNoCredentials)
	sc.Step(`^I ask for a tunnel with both a private key and a key grant$`, w.iAskForATunnelWithKeyAndGrant)
	sc.Step(`^the web view sends the (SSH port|destination port) as the number (\d+)$`, w.theWebViewSendsPortAsNumber)
	sc.Step(`^the web view sends the (SSH port|destination port) as the text "([^"]*)"$`, w.theWebViewSendsPortAsText)
	sc.Step(`^the decoded request has SSH port (\d+)$`, w.theDecodedRequestHasSSHPort)
	sc.Step(`^the request is refused before it reaches the service$`, w.theRequestIsRefusedBeforeTheService)

	// secrecy
	sc.Step(`^I open a tunnel with (.+)$`, w.iOpenATunnelWith)
	sc.Step(`^the error text mentions none of the secrets, the server address or the user name$`, w.theErrorMentionsNothingSecret)
	sc.Step(`^the session log has lines$`, w.theSessionLogHasLines)
	sc.Step(`^no session log line mentions the secrets, the server address or the user name$`, w.noLogLineMentionsAnythingSecret)

	// bound surface
	sc.Step(`^the SSH tunnel service can be called from the web view only through these methods:$`, w.theTunnelServiceCanBeCalledOnlyThrough)
	sc.Step(`^the bound SSH tunnel service embeds nothing$`, w.theBoundTunnelServiceEmbedsNothing)
}
