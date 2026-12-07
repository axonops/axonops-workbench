package sshtunnel

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func silentReq(port int) OpenRequest {
	return OpenRequest{Host: "127.0.0.1", Port: port, Username: "u", Password: "p", DstPort: 9042}
}

func entriesCount(m *Manager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

func labelCount(m *Manager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.labels)
}

func TestLabels_AnOpenTunnelIsEndedByItsLabel(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	before := goroutines()
	res, err := m.OpenLabeled(context.Background(), "main/proc1", srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, res.LocalPort)
	if !m.Terminate("main/proc1") {
		t.Fatal("Terminate found nothing")
	}
	if _, err := m.Status(context.Background(), res.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status after terminate: %v", err)
	}
	if !portClosed(res.LocalPort) || entriesCount(m) != 0 || labelCount(m) != 0 {
		t.Fatalf("not released: entries %d labels %d", entriesCount(m), labelCount(m))
	}
	settle(t, before)
}

func TestLabels_TerminateAbortsACreationUnderWay(t *testing.T) {
	port := silentServer(t)
	m := newTestManager(t, WithLimits(Limits{MaxTunnels: 1}))
	errc := make(chan error, 1)
	go func() {
		_, err := m.OpenLabeled(context.Background(), "main/req1", silentReq(port))
		errc <- err
	}()
	waitFor(t, func() bool { return labelCount(m) == 1 })
	if !m.Terminate("main/req1") {
		t.Fatal("Terminate found nothing")
	}
	if err := <-errc; !errors.Is(err, ErrTerminated) {
		t.Fatalf("Open = %v, want ErrTerminated", err)
	}
	waitFor(t, func() bool { return entriesCount(m) == 0 && labelCount(m) == 0 })
	// The slot and the label are free again.
	errc2 := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, err := m.OpenLabeled(ctx, "main/req1", silentReq(port)); errc2 <- err }()
	waitFor(t, func() bool { return labelCount(m) == 1 })
	cancel()
	if err := <-errc2; !errors.Is(err, context.Canceled) {
		t.Fatalf("reuse: %v", err)
	}
}

func TestLabels_ATerminateBeforeTheCreationIsRemembered(t *testing.T) {
	port := silentServer(t)
	m := newTestManager(t)
	if !m.Terminate("main/early") {
		t.Fatal("not queued")
	}
	if _, err := m.OpenLabeled(context.Background(), "main/early", silentReq(port)); !errors.Is(err, ErrTerminated) {
		t.Fatalf("Open = %v, want ErrTerminated", err)
	}
	if entriesCount(m) != 0 || labelCount(m) != 0 {
		t.Fatal("the refused creation left state")
	}
	// The queue entry is used up: the same label can be opened now.
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := m.OpenLabeled(ctx, "main/early", silentReq(port)); errc <- err }()
	waitFor(t, func() bool { return labelCount(m) == 1 })
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("second Open = %v", err)
	}
}

func TestLabels_TheQueueExpiresAndIsBounded(t *testing.T) {
	m := newTestManager(t)
	now := time.Now()
	m.now = func() time.Time { return now }
	if !m.Terminate("a") {
		t.Fatal("not queued")
	}
	now = now.Add(queueTTL + time.Second)
	port := silentServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := m.OpenLabeled(ctx, "a", silentReq(port)); errc <- err }()
	waitFor(t, func() bool { return labelCount(m) == 1 })
	cancel()
	if err := <-errc; errors.Is(err, ErrTerminated) {
		t.Fatal("an expired request still ended the creation")
	}

	m2 := newTestManager(t)
	for i := 0; i < maxQueued; i++ {
		if !m2.Terminate("q" + itoa(i)) {
			t.Fatalf("entry %d refused", i)
		}
	}
	if m2.Terminate("overflow") {
		t.Fatal("the queue is not bounded")
	}
	if !m2.Terminate("q0") {
		t.Fatal("a label already queued is refused")
	}
}

func TestLabels_RelabelMovesTheNameOnly(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	res, err := m.OpenLabeled(context.Background(), "main/temp", srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.OpenLabeled(context.Background(), "main/other", srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	for name, ok := range map[string]bool{
		"unknown old":    m.Relabel("main/nope", "main/x"),
		"new is taken":   m.Relabel("main/temp", "main/other"),
		"same name":      m.Relabel("main/temp", "main/temp"),
		"empty new":      m.Relabel("main/temp", ""),
		"control in new": m.Relabel("main/temp", "main/\n"),
		"too long new":   m.Relabel("main/temp", strings.Repeat("x", maxLabel+1)),
	} {
		if ok {
			t.Errorf("%s: accepted", name)
		}
	}
	if !m.Relabel("main/temp", "main/final") {
		t.Fatal("Relabel refused")
	}
	// The tunnel is the same: same ID, same port.
	if st, err := m.Status(context.Background(), res.ID); err != nil || st.LocalPort != res.LocalPort || st.State != StateOpen {
		t.Fatalf("status %+v %v", st, err)
	}
	// The old name no longer reaches it and the new one does.
	m2 := m.Terminate("main/temp") // queues, does not end the tunnel
	if _, err := m.Status(context.Background(), res.ID); err != nil {
		t.Fatalf("the old label ended the tunnel: %v (queued=%v)", err, m2)
	}
	if !m.Terminate("main/final") {
		t.Fatal("new label not found")
	}
	if _, err := m.Status(context.Background(), res.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status: %v", err)
	}
	if _, err := m.Status(context.Background(), other.ID); err != nil {
		t.Fatalf("another tunnel was ended: %v", err)
	}
}

func TestLabels_RefusesBadAndDuplicateLabels(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	for _, l := range []string{"", "a\x00b", "a\nb", strings.Repeat("x", maxLabel+1), "\xff\xfe"} {
		if _, err := m.OpenLabeled(context.Background(), l, srv.req(echo)); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("label %q: %v", l, err)
		}
		if m.Terminate(l) {
			t.Errorf("Terminate accepted %q", l)
		}
	}
	if entriesCount(m) != 0 {
		t.Fatal("a refused label left a tunnel")
	}
	if _, err := m.OpenLabeled(context.Background(), "dup", srv.req(echo)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OpenLabeled(context.Background(), "dup", srv.req(echo)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate: %v", err)
	}
	if entriesCount(m) != 1 {
		t.Fatalf("entries %d", entriesCount(m))
	}
}

func TestLabels_CloseAndCloseAllFreeTheLabel(t *testing.T) {
	echo := echoServer(t)
	srv := newServer(t, srvOpts{password: testPass, allowDst: echo})
	m := newTestManager(t)
	a, err := m.OpenLabeled(context.Background(), "a", srv.req(echo))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.OpenLabeled(context.Background(), "b", srv.req(echo)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(context.Background(), a.ID); err != nil {
		t.Fatal(err)
	}
	if labelCount(m) != 1 {
		t.Fatalf("labels %d after Close", labelCount(m))
	}
	_ = m.CloseAll(context.Background())
	if labelCount(m) != 0 || entriesCount(m) != 0 {
		t.Fatalf("labels %d entries %d after CloseAll", labelCount(m), entriesCount(m))
	}
	// A label freed by Close is open to a new tunnel.
	if _, err := m.OpenLabeled(context.Background(), "a", srv.req(echo)); err != nil {
		t.Fatalf("reuse: %v", err)
	}
}

func TestLabels_ErrTerminatedIsAPublicSentinelAndNeverLeaksAnything(t *testing.T) {
	if got := public(ErrTerminated); got != ErrTerminated {
		t.Fatalf("public(ErrTerminated) = %v", got)
	}
	if strings.ContainsAny(ErrTerminated.Error(), "/\\@0123456789") {
		t.Fatalf("the text carries detail: %q", ErrTerminated)
	}
}

// What a page can reach is unchanged: no label field in the request it sends
// and no label method on the bound service.
func TestLabels_NotPartOfTheBoundSurface(t *testing.T) {
	var fields []string
	rt := reflect.TypeOf(OpenRequest{})
	for i := 0; i < rt.NumField(); i++ {
		fields = append(fields, rt.Field(i).Name)
	}
	sort.Strings(fields)
	want := []string{"DstAddr", "DstPort", "Host", "KeyGrant", "Passphrase", "Password", "Port", "PrivateKey", "Username"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("OpenRequest fields = %v", fields)
	}
	st := reflect.TypeOf(&Service{})
	for _, name := range []string{"OpenLabeled", "Relabel", "Terminate"} {
		if _, ok := st.MethodByName(name); ok {
			t.Errorf("Service has %s", name)
		}
	}
}
