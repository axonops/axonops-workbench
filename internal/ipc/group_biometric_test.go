package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/biometric"
)

// ---- the gate before saved credentials ----

type fakeGate struct {
	err   error
	calls atomic.Int32
	node  atomic.Value
}

func (g *fakeGate) Unlock(_ context.Context, node string) error {
	g.calls.Add(1)
	g.node.Store(node)
	return g.err
}

// countingOpener counts the saved secrets that were decrypted.
type countingOpener struct{ n *atomic.Int32 }

func (o countingOpener) Decrypt(ctx context.Context, c string) (string, error) {
	o.n.Add(1)
	return fakeOpener{}.Decrypt(ctx, c)
}

func gatedRig(t *testing.T, src connectionSource, g *fakeGate) (*cqlRig, *atomic.Int32) {
	t.Helper()
	r := newCQLRig(t, src)
	n := &atomic.Int32{}
	r.h.gate = g
	r.h.crypto = countingOpener{n: n}
	r.svc = serviceOf(t, WindowMain, r.h.entries())
	return r, n
}

const storedTestBody = `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1"}`

func TestGate_PassedCheckConnectsWithOnePrompt(t *testing.T) {
	g := &fakeGate{}
	r, _ := gatedRig(t, storedSource(), g)
	got := asJSON(t, r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)[0].Payload)
	if !strings.Contains(got, `"connected":true`) || len(r.cql.connects) != 1 {
		t.Fatalf("create: %s", got)
	}
	if c := r.cql.connects[0]; c.Username != "saved-user" || c.Password != "saved-pass" {
		t.Fatalf("credentials %+v", c)
	}
	// Several secrets are decrypted; the person is asked once.
	if n := g.calls.Load(); n != 1 {
		t.Fatalf("%d prompts, want 1", n)
	}
	if node := g.node.Load(); node != cqlHost {
		t.Fatalf("prompt names %v, want %s", node, cqlHost)
	}
}

func TestGate_RefusedCheckNeitherConnectsNorDecrypts(t *testing.T) {
	for _, err := range []error{biometric.ErrCanceled, biometric.ErrFailed, biometric.ErrUnavailable, biometric.ErrSetting} {
		t.Run(err.Error(), func(t *testing.T) {
			g := &fakeGate{err: err}
			r, opened := gatedRig(t, storedSource(), g)

			create := asJSON(t, r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)[0].Payload)
			if !strings.Contains(create, "[locked]") || len(r.cql.connects) != 0 {
				t.Fatalf("create: %s, %d connects", create, len(r.cql.connects))
			}
			test := asJSON(t, r.send(t, PtyTestConnection, storedTestBody)[0].Payload)
			if !strings.Contains(test, "[locked]") || len(r.cql.tests) != 0 {
				t.Fatalf("test: %s, %d tests", test, len(r.cql.tests))
			}
			if n := opened.Load(); n != 0 {
				t.Fatalf("%d saved secrets decrypted", n)
			}
			for _, s := range []string{create, test} {
				if strings.Contains(s, "saved-user") || strings.Contains(s, "saved-pass") {
					t.Fatalf("the answer carries a saved secret: %s", s)
				}
			}
		})
	}
}

// A test from the edit dialog with typed credentials looks the saved
// connection up for its TLS files; a refused check must stop it there and not
// go on without them as if the connection had none.
func TestGate_RefusedCheckStopsAnEditedTestWithTypedCredentials(t *testing.T) {
	g := &fakeGate{err: biometric.ErrCanceled}
	r, opened := gatedRig(t, storedSource(), g)
	body := `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"tls":true,"workspaceID":"ws1","connectionID":"conn1",` + typedBody(typedUser, typedPass) + `}`
	got := asJSON(t, r.send(t, PtyTestConnection, body)[0].Payload)
	if !strings.Contains(got, "[locked]") || len(r.cql.tests) != 0 || opened.Load() != 0 {
		t.Fatalf("test: %s, %d tests, %d decrypted", got, len(r.cql.tests), opened.Load())
	}
	// The saved secrets would go to the host typed in the dialog: the prompt
	// names that one, not the saved host.
	if node := g.node.Load(); node != "h" {
		t.Fatalf("prompt names %v, want the typed host", node)
	}
}

func TestGate_ConnectionWithoutSavedSecretsIsNotAsked(t *testing.T) {
	g := &fakeGate{err: biometric.ErrFailed}
	r, _ := gatedRig(t, unsavedSource(), g)
	body := `{"id":"conn1","workspaceID":"ws1","credentials":{"username":"` + typedUser + `","password":"` + typedPass + `","sshPassword":"` + typedSSHP + `"}}`
	got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload)
	if !strings.Contains(got, `"connected":true`) || g.calls.Load() != 0 {
		t.Fatalf("create: %s, %d prompts", got, g.calls.Load())
	}
}

func TestGate_LegacyFilePathsAreGuarded(t *testing.T) {
	rc := "[connection]\nhostname = h\nport = 9042\nssl = true\n\n[ssl]\nuserkey = /keys/client.key\n"
	g := &fakeGate{err: biometric.ErrCanceled}
	r, _ := gatedRig(t, fakeSource{conn: storedConnection{CQLSHRC: rc, Secrets: map[string]string{}}}, g)
	got := asJSON(t, r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)[0].Payload)
	if !strings.Contains(got, "[locked]") || g.calls.Load() != 1 {
		t.Fatalf("create: %s, %d prompts", got, g.calls.Load())
	}
}

func TestGate_NoGateKeepsTheOldBehaviour(t *testing.T) {
	r := newCQLRig(t, storedSource())
	got := asJSON(t, r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)[0].Payload)
	if !strings.Contains(got, `"connected":true`) {
		t.Fatalf("create: %s", got)
	}
}

// ---- settings:biometric ----

type fakeBiometric struct {
	status biometric.Status
	err    error
	sets   []bool
}

func (f *fakeBiometric) Status(context.Context) (biometric.Status, error) { return f.status, f.err }

func (f *fakeBiometric) SetEnabled(_ context.Context, on bool) (biometric.Status, error) {
	f.sets = append(f.sets, on)
	if f.err != nil {
		return f.status, f.err
	}
	f.status.Enabled = on
	return f.status, nil
}

func invokeJSON(t *testing.T, svc *Service, channel string, payload any) string {
	t.Helper()
	var raw json.RawMessage
	if payload != nil {
		b, _ := json.Marshal(payload)
		raw = b
	}
	v, err := svc.Invoke(context.Background(), channel, raw)
	if err != nil {
		t.Fatalf("%s: %v", channel, err)
	}
	return asJSON(t, v)
}

func TestBiometricSettings_GetAnswersTheStatus(t *testing.T) {
	f := &fakeBiometric{status: biometric.Status{Available: true, Enabled: true}}
	svc := serviceOf(t, WindowMain, biometricEntries(f))
	if got := invokeJSON(t, svc, BiometricGet, nil); got != `{"available":true,"enabled":true}` {
		t.Fatalf("get = %s", got)
	}
}

func TestBiometricSettings_GetWithoutServiceOrOnErrorIsUnavailable(t *testing.T) {
	for name, entries := range map[string][]Entry{
		"no service": biometricGroup(&Deps{}),
		"error":      biometricEntries(&fakeBiometric{err: biometric.ErrSetting}),
	} {
		svc := serviceOf(t, WindowMain, entries)
		if got := invokeJSON(t, svc, BiometricGet, nil); got != `{"available":false,"enabled":false}` {
			t.Errorf("%s: get = %s", name, got)
		}
	}
}

func TestBiometricSettings_SetAnswersTheOutcome(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"passed", nil, `{"available":true,"enabled":true,"ok":true}`},
		{"canceled", biometric.ErrCanceled, `{"available":true,"enabled":false,"ok":false,"reason":"canceled"}`},
		{"failed", biometric.ErrFailed, `{"available":true,"enabled":false,"ok":false,"reason":"failed"}`},
		{"unavailable", biometric.ErrUnavailable, `{"available":true,"enabled":false,"ok":false,"reason":"unavailable"}`},
		{"setting", biometric.ErrSetting, `{"available":true,"enabled":false,"ok":false,"reason":"setting"}`},
		{"timed out", context.DeadlineExceeded, `{"available":true,"enabled":false,"ok":false,"reason":"canceled"}`},
	} {
		f := &fakeBiometric{status: biometric.Status{Available: true}, err: c.err}
		svc := serviceOf(t, WindowMain, biometricEntries(f))
		if got := invokeJSON(t, svc, BiometricSet, map[string]any{"enabled": true}); got != c.want {
			t.Errorf("%s: set = %s, want %s", c.name, got, c.want)
		}
		if len(f.sets) != 1 || !f.sets[0] {
			t.Errorf("%s: sets = %v", c.name, f.sets)
		}
	}
}

func TestBiometricSettings_SetRefusesABadPayloadAndNoService(t *testing.T) {
	svc := serviceOf(t, WindowMain, biometricEntries(&fakeBiometric{}))
	if _, err := svc.Invoke(context.Background(), BiometricSet, json.RawMessage(`{"enabled":"yes"}`)); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("bad payload: %v", err)
	}
	svc = serviceOf(t, WindowMain, biometricGroup(&Deps{}))
	if _, err := svc.Invoke(context.Background(), BiometricSet, json.RawMessage(`{"enabled":true}`)); err == nil {
		t.Fatal("set without a service succeeded")
	}
}

func TestBiometricSettings_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range biometricEntries(nil) {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"biometric": reflect.TypeFor[*biometric.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
}
