package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

// fakeLabels records what the channels ask of the tunnel manager.
type fakeLabels struct {
	mu        sync.Mutex
	opened    []string
	reqs      []sshtunnel.OpenRequest
	relabels  [][2]string
	ended     []string
	openErr   error
	blockOpen chan struct{} // an Open waits on it (and on its context)
	release   chan struct{}
}

func (f *fakeLabels) OpenLabeled(ctx context.Context, label string, req sshtunnel.OpenRequest) (sshtunnel.OpenResult, error) {
	f.mu.Lock()
	f.opened = append(f.opened, label)
	f.reqs = append(f.reqs, req)
	block, err := f.blockOpen, f.openErr
	f.mu.Unlock()
	if block != nil {
		close(f.release)
		select {
		case <-block:
		case <-ctx.Done():
			return sshtunnel.OpenResult{}, ctx.Err()
		}
		return sshtunnel.OpenResult{}, sshtunnel.ErrTerminated
	}
	if err != nil {
		return sshtunnel.OpenResult{}, err
	}
	return sshtunnel.OpenResult{ID: "tun-9", LocalPort: 40009}, nil
}

func (f *fakeLabels) Relabel(o, n string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relabels = append(f.relabels, [2]string{o, n})
	return true
}

func (f *fakeLabels) Terminate(l string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, l)
	if f.blockOpen != nil {
		select {
		case <-f.blockOpen:
		default:
			close(f.blockOpen)
		}
	}
	return true
}

func tunnelSvc(t *testing.T, window string, l TunnelLabels) *Service {
	t.Helper()
	return serviceOf(t, window, sshTunnelEntries(l))
}

func TestSSHTunnel_TerminateEndsTheWindowsOwnTunnelAndAnswersAsElectronDid(t *testing.T) {
	f := &fakeLabels{}
	rep, err := tunnelSvc(t, WindowMain, f).Send(context.Background(), SSHTunnelTerminate, json.RawMessage(`"req-77"`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.ended, []string{"main/req-77"}) {
		t.Fatalf("ended %v", f.ended)
	}
	if len(rep) != 1 || rep[0].Channel != "ssh-tunnel:create:result:req-77" {
		t.Fatalf("replies %+v", rep)
	}
	want := `{"object":null,"port":0,"error":"Creation process has been terminated","terminated":true,"requestID":"req-77"}`
	if got := asJSON(t, rep[0].Payload); got != want {
		t.Fatalf("answer\n got %s\nwant %s", got, want)
	}
}

func TestSSHTunnel_AnUnknownIDAnswersTheSameAndNoManagerIsNotAnError(t *testing.T) {
	// The answer must not say whether a tunnel existed: with no manager it is the same.
	a, err := tunnelSvc(t, WindowMain, nil).Send(context.Background(), SSHTunnelTerminate, json.RawMessage(`"nothing"`))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLabels{}
	b, _ := tunnelSvc(t, WindowMain, f).Send(context.Background(), SSHTunnelTerminate, json.RawMessage(`"nothing"`))
	if asJSON(t, a) != asJSON(t, b) {
		t.Fatalf("answers differ:\n%s\n%s", asJSON(t, a), asJSON(t, b))
	}
}

func TestSSHTunnel_UpdateRenamesWithinTheWindow(t *testing.T) {
	f := &fakeLabels{}
	rep, err := tunnelSvc(t, WindowMain, f).Send(context.Background(), SSHTunnelUpdate, json.RawMessage(`{"oldID":"temp-1","newID":"final-2"}`))
	if err != nil || len(rep) != 0 {
		t.Fatalf("%v %v", rep, err)
	}
	if !reflect.DeepEqual(f.relabels, [][2]string{{"main/temp-1", "main/final-2"}}) {
		t.Fatalf("relabels %v", f.relabels)
	}
}

func TestSSHTunnel_RefusesBadPayloadsAndOtherWindows(t *testing.T) {
	f := &fakeLabels{}
	svc := tunnelSvc(t, WindowMain, f)
	bad := map[string][]string{
		SSHTunnelTerminate: {`""`, `"a:b"`, `"a b"`, `"` + strings.Repeat("a", 65) + `"`, `5`, `{"id":"x"}`, `null`, `["x"]`},
		SSHTunnelUpdate: {
			`{"oldID":"a"}`, `{"newID":"a"}`, `{"oldID":"a","newID":"b:c"}`, `{"oldID":"a","newID":"b","x":1}`,
			`{"oldID":"../x","newID":"b"}`, `"a"`, `null`,
		},
	}
	for ch, bodies := range bad {
		for _, body := range bodies {
			if _, err := svc.Send(context.Background(), ch, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
				t.Errorf("%s %s: %v", ch, body, err)
			}
		}
	}
	for _, ch := range []string{SSHTunnelTerminate, SSHTunnelUpdate} {
		_, err := tunnelSvc(t, WindowIntro, f).Send(context.Background(), ch, json.RawMessage(`"x"`))
		if !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s from the intro window: %v", ch, err)
		}
	}
	if len(f.ended) != 0 || len(f.relabels) != 0 {
		t.Fatalf("a refused call reached the manager: %v %v", f.ended, f.relabels)
	}
}

// ---- the tunnels the cql channels open carry the page's IDs ----

func labelRig(t *testing.T, src connectionSource, f *fakeLabels) *cqlRig {
	t.Helper()
	r := newCQLRig(t, src)
	r.h.labels = f
	return r
}

func TestSSHTunnel_ATestAndASessionOpenTheirTunnelsUnderThePagesIDs(t *testing.T) {
	f := &fakeLabels{}
	r := labelRig(t, unsavedSource(), f)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1",`+typedBody(typedUser, typedPass)+`}`)
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":{"username":"u","password":"p","sshUsername":"su","sshPassword":"sp"}}`)
	if !reflect.DeepEqual(f.opened, []string{"main/proc1", "main/conn1"}) {
		t.Fatalf("labels %v", f.opened)
	}
	if len(r.tun.reqs) != 0 {
		t.Fatal("a labelled manager was bypassed")
	}
}

func TestSSHTunnel_WithoutALabelAPITunnelsAreOpenedPlainly(t *testing.T) {
	r := newCQLRig(t, unsavedSource())
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":{"sshUsername":"su","sshPassword":"sp"}}`)
	if len(r.tun.reqs) != 1 {
		t.Fatalf("plain opens %d", len(r.tun.reqs))
	}
}

func TestSSHTunnel_TerminateCutsATestShortAndItAnswersWithAFixedText(t *testing.T) {
	f := &fakeLabels{blockOpen: make(chan struct{}), release: make(chan struct{})}
	r := labelRig(t, unsavedSource(), f)
	type out struct {
		rep []Reply
		err error
	}
	done := make(chan out, 1)
	go func() {
		rep, err := r.svc.Send(context.Background(), PtyTestConnection, json.RawMessage(
			`{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1",`+typedBody(typedUser, typedPass)+`}`))
		done <- out{rep, err}
	}()
	select {
	case <-f.release:
	case <-time.After(5 * time.Second):
		t.Fatal("the test never opened its tunnel")
	}
	// The terminate channel is registered by another group; here its handler
	// is called with the same manager.
	ts := tunnelSvc(t, WindowMain, f)
	if _, err := ts.Send(context.Background(), SSHTunnelTerminate, json.RawMessage(`"proc1"`)); err != nil {
		t.Fatal(err)
	}
	var o out
	select {
	case o = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the test did not end")
	}
	if o.err != nil || len(o.rep) != 1 {
		t.Fatalf("%v %v", o.rep, o.err)
	}
	got := asJSON(t, o.rep[0].Payload)
	if !strings.Contains(got, `"connected":false`) || !strings.Contains(got, "the SSH tunnel creation was terminated [terminated]") {
		t.Fatalf("answer %s", got)
	}
	for _, secret := range []string{typedPass, typedUser, "bastion"} {
		if strings.Contains(got, secret) {
			t.Fatalf("answer carries %q: %s", secret, got)
		}
	}
}

func TestSSHTunnel_TerminatedIsAFixedTextInAFailure(t *testing.T) {
	leaky := fmt.Errorf("%w: bastion.internal.example user root", sshtunnel.ErrTerminated)
	if got := failureText(leaky); got != "the SSH tunnel creation was terminated [terminated]" {
		t.Fatalf("%q", got)
	}
}
