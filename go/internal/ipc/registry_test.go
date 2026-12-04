package ipc_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

type echoPayload struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

func echoEntry(channel string, kind ipc.Kind) ipc.Entry {
	return ipc.Handle(ipc.Spec{Channel: channel, Kind: kind, Targets: []string{ipc.HostTarget + "test"}, Windows: []string{ipc.AnyWindow}},
		func(_ context.Context, c ipc.Call, p echoPayload) (ipc.Result, error) {
			return ipc.Result{
				Value:   p,
				Replies: []ipc.Reply{{Channel: channel + ":reply", Payload: c.Window + ":" + p.Name}},
			}, nil
		})
}

func newService(t *testing.T, window string, entries ...ipc.Entry) *ipc.Service {
	t.Helper()
	reg, err := ipc.NewRegistryFrom(entries...)
	if err != nil {
		t.Fatal(err)
	}
	return ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return window }))
}

func TestNewRegistryFrom_RejectsBadEntries(t *testing.T) {
	ok := func(c string) ipc.Entry { return echoEntry(c, ipc.KindSend) }
	noTarget := ipc.Handle(ipc.Spec{Channel: "x", Kind: ipc.KindSend, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	noKind := ipc.Handle(ipc.Spec{Channel: "x", Targets: []string{"host:a"}, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	withWindows := func(w ...string) ipc.Entry {
		return ipc.Handle(ipc.Spec{Channel: "x", Kind: ipc.KindSend, Targets: []string{"host:a"}, Windows: w},
			func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	}
	noWindow, emptyWindow, mixedWindow := withWindows(), withWindows(""), withWindows(ipc.AnyWindow, "main")
	tests := []struct {
		name    string
		entries []ipc.Entry
	}{
		{"empty channel", []ipc.Entry{ok("")}},
		{"wildcard in a request channel", []ipc.Entry{ok("a:*")}},
		{"no target", []ipc.Entry{noTarget}},
		{"no kind", []ipc.Entry{noKind}},
		{"duplicate", []ipc.Entry{ok("a"), ok("a")}},
		{"no window marker", []ipc.Entry{noWindow}},
		{"empty window name", []ipc.Entry{emptyWindow}},
		{"any window mixed with a name", []ipc.Entry{mixedWindow}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ipc.NewRegistryFrom(tt.entries...); err == nil {
				t.Fatal("registry accepted the entry")
			}
		})
	}
}

func TestService_Invoke_Send(t *testing.T) {
	svc := newService(t, "main", echoEntry("echo:invoke", ipc.KindInvoke), echoEntry("echo:send", ipc.KindSend))
	ctx := context.Background()

	v, err := svc.Invoke(ctx, "echo:invoke", json.RawMessage(`{"name":"a","n":2}`))
	if err != nil || !reflect.DeepEqual(v, echoPayload{Name: "a", N: 2}) {
		t.Fatalf("Invoke = %v, %v", v, err)
	}
	replies, err := svc.Send(ctx, "echo:send", json.RawMessage(`{"name":"b"}`))
	want := []ipc.Reply{{Channel: "echo:send:reply", Payload: "main:b"}}
	if err != nil || !reflect.DeepEqual(replies, want) {
		t.Fatalf("Send = %v, %v", replies, err)
	}
}

func TestService_UnknownOrMisusedChannel(t *testing.T) {
	svc := newService(t, "main", echoEntry("echo:invoke", ipc.KindInvoke), echoEntry("echo:send", ipc.KindSend))
	ctx := context.Background()
	if _, err := svc.Invoke(ctx, "nope", nil); !errors.Is(err, ipc.ErrUnknownChannel) {
		t.Errorf("unknown channel: %v", err)
	}
	if _, err := svc.Send(ctx, "nope", nil); !errors.Is(err, ipc.ErrUnknownChannel) {
		t.Errorf("unknown channel (send): %v", err)
	}
	// ipcRenderer.invoke on a channel that is only a listener fails in Electron too.
	if _, err := svc.Invoke(ctx, "echo:send", nil); !errors.Is(err, ipc.ErrUnknownChannel) {
		t.Errorf("invoke of a send channel: %v", err)
	}
	if _, err := svc.Send(ctx, "echo:invoke", nil); !errors.Is(err, ipc.ErrUnknownChannel) {
		t.Errorf("send to an invoke channel: %v", err)
	}
}

func TestService_StrictDecode(t *testing.T) {
	svc := newService(t, "main", echoEntry("echo:send", ipc.KindSend))
	tests := []struct {
		name, payload string
		ok            bool
	}{
		{"all fields", `{"name":"a","n":1}`, true},
		{"absent payload", ``, true},
		{"null", `null`, true},
		{"unknown field", `{"name":"a","extra":1}`, false},
		{"wrong type", `{"name":1}`, false},
		{"not an object", `[1]`, false},
		{"trailing data", `{"name":"a"} {"name":"b"}`, false},
		{"malformed", `{"name":`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.Send(context.Background(), "echo:send", json.RawMessage(tt.payload))
			if tt.ok && err != nil {
				t.Fatalf("rejected: %v", err)
			}
			if !tt.ok && !errors.Is(err, ipc.ErrBadPayload) {
				t.Fatalf("err = %v, want ErrBadPayload", err)
			}
		})
	}
}

func TestService_DecodeErrorsDoNotEchoInput(t *testing.T) {
	svc := newService(t, "main", echoEntry("echo:send", ipc.KindSend))
	_, err := svc.Send(context.Background(), "echo:send", json.RawMessage(`{"name": "s3cr3t-value" `))
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("err = %v", err)
	}
}

func TestService_NonePayload(t *testing.T) {
	none := ipc.Handle(ipc.Spec{Channel: "n", Kind: ipc.KindSend, Targets: []string{"host:t"}, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	svc := newService(t, "main", none)
	for _, ok := range []string{``, `null`} {
		if _, err := svc.Send(context.Background(), "n", json.RawMessage(ok)); err != nil {
			t.Errorf("payload %q: %v", ok, err)
		}
	}
	if _, err := svc.Send(context.Background(), "n", json.RawMessage(`{}`)); !errors.Is(err, ipc.ErrBadPayload) {
		t.Errorf("payload {}: %v", err)
	}
}

func TestService_PayloadCap(t *testing.T) {
	small := ipc.Handle(ipc.Spec{Channel: "s", Kind: ipc.KindSend, Targets: []string{"host:t"}, MaxPayload: 16, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, echoPayload) (ipc.Result, error) { return ipc.Result{}, nil })
	def := echoEntry("d", ipc.KindSend)
	svc := newService(t, "main", small, def)
	ctx := context.Background()

	if _, err := svc.Send(ctx, "s", json.RawMessage(`{"name":"abc"}`)); err != nil {
		t.Errorf("under the cap: %v", err)
	}
	if _, err := svc.Send(ctx, "s", json.RawMessage(`{"name":"abcdefghijkl"}`)); !errors.Is(err, ipc.ErrPayloadTooLarge) {
		t.Errorf("over the entry cap: %v", err)
	}
	big := `{"name":"` + strings.Repeat("x", ipc.DefaultMaxPayload) + `"}`
	if _, err := svc.Send(ctx, "d", json.RawMessage(big)); !errors.Is(err, ipc.ErrPayloadTooLarge) {
		t.Errorf("over the default cap: %v", err)
	}
}

func TestService_Timeout(t *testing.T) {
	wait := ipc.Handle(ipc.Spec{Channel: "w", Kind: ipc.KindInvoke, Targets: []string{"host:t"}, Timeout: time.Millisecond, Windows: []string{ipc.AnyWindow}},
		func(ctx context.Context, _ ipc.Call, _ ipc.None) (ipc.Result, error) {
			<-ctx.Done() // returns when the deadline passes; no sleeping in the test
			return ipc.Result{}, ctx.Err()
		})
	// A handler that ignores the context and returns late is still a timeout.
	late := ipc.Handle(ipc.Spec{Channel: "l", Kind: ipc.KindInvoke, Targets: []string{"host:t"}, Timeout: time.Millisecond, Windows: []string{ipc.AnyWindow}},
		func(ctx context.Context, _ ipc.Call, _ ipc.None) (ipc.Result, error) {
			<-ctx.Done()
			return ipc.Result{Value: "too late"}, nil
		})
	svc := newService(t, "main", wait, late)
	for _, ch := range []string{"w", "l"} {
		if _, err := svc.Invoke(context.Background(), ch, nil); !errors.Is(err, ipc.ErrTimeout) {
			t.Errorf("%s: err = %v, want ErrTimeout", ch, err)
		}
	}
}

func TestService_CallerCancellationIsNotATimeout(t *testing.T) {
	wait := ipc.Handle(ipc.Spec{Channel: "w", Kind: ipc.KindInvoke, Targets: []string{"host:t"}, Windows: []string{ipc.AnyWindow}},
		func(ctx context.Context, _ ipc.Call, _ ipc.None) (ipc.Result, error) {
			<-ctx.Done()
			return ipc.Result{}, ctx.Err()
		})
	svc := newService(t, "main", wait)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Invoke(ctx, "w", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestService_WindowRestriction(t *testing.T) {
	only := ipc.Handle(ipc.Spec{Channel: "o", Kind: ipc.KindSend, Targets: []string{"host:t"}, Windows: []string{"intro"}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	for window, ok := range map[string]bool{"intro": true, "main": false, "": false} {
		svc := newService(t, window, only)
		_, err := svc.Send(context.Background(), "o", nil)
		if ok && err != nil || !ok && !errors.Is(err, ipc.ErrForbiddenWindow) {
			t.Errorf("window %q: err = %v", window, err)
		}
	}
}

func TestService_InvokeOfNilIsJSONNull(t *testing.T) {
	nothing := ipc.Handle(ipc.Spec{Channel: "n", Kind: ipc.KindInvoke, Targets: []string{"host:t"}, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	v, err := newService(t, "main", nothing).Invoke(context.Background(), "n", nil)
	b, _ := json.Marshal(v)
	if err != nil || string(b) != "null" {
		t.Fatalf("Invoke = %s, %v; a bound call turns a nil interface into {}, so null must be explicit", b, err)
	}
}

func TestService_SendReturnsAnEmptyListNotNil(t *testing.T) {
	none := ipc.Handle(ipc.Spec{Channel: "n", Kind: ipc.KindSend, Targets: []string{"host:t"}, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	replies, err := newService(t, "main", none).Send(context.Background(), "n", nil)
	if err != nil || replies == nil || len(replies) != 0 {
		t.Fatalf("Send = %#v, %v", replies, err)
	}
}

// What the webview can call is the security boundary: exactly two methods.
func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeFor[*ipc.Service]()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !reflect.DeepEqual(got, []string{"Invoke", "Send"}) {
		t.Fatalf("bound methods = %v", got)
	}
	st := typ.Elem()
	for i := 0; i < st.NumField(); i++ {
		if st.Field(i).Anonymous {
			t.Fatalf("Service embeds %s, which would expose its methods", st.Field(i).Type)
		}
	}
}

func TestRegisterGroup_DuplicatePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("registering the lifecycle group twice did not panic")
		}
	}()
	ipc.RegisterGroup("lifecycle", func(*ipc.Deps) []ipc.Entry { return nil })
}

// Every channel the packaged groups register is in the status table and has a
// target of a known shape.
func TestRegistry_RealGroups(t *testing.T) {
	reg := newRegistry(t)
	specs := reg.Specs()
	if len(specs) == 0 {
		t.Fatal("no channels registered")
	}
	for _, s := range specs {
		for _, tg := range s.Targets {
			if !strings.HasPrefix(tg, ipc.HostTarget) && strings.Count(tg, ".") != 2 {
				t.Errorf("%s: target %q is neither host:<what> nor <package>.Service.<Method>", s.Channel, tg)
			}
		}
	}
}

func TestService_AnyWindowAcceptsEveryWindowIncludingUnknown(t *testing.T) {
	any := echoEntry("any", ipc.KindSend)
	for _, window := range []string{"main", "intro", ""} {
		if _, err := newService(t, window, any).Send(context.Background(), "any", json.RawMessage(`{}`)); err != nil {
			t.Errorf("window %q: %v", window, err)
		}
	}
}

func TestService_NamedWindowRefusesAnUnknownCaller(t *testing.T) {
	only := ipc.Handle(ipc.Spec{Channel: "o", Kind: ipc.KindSend, Targets: []string{"host:t"}, Windows: []string{"main"}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	if _, err := newService(t, "", only).Send(context.Background(), "o", nil); !errors.Is(err, ipc.ErrForbiddenWindow) {
		t.Fatalf("err = %v", err)
	}
}

func TestService_HandlerPanicIsAnErrorWithoutTheValue(t *testing.T) {
	boom := ipc.Handle(ipc.Spec{Channel: "p", Kind: ipc.KindInvoke, Targets: []string{"host:t"}, Windows: []string{ipc.AnyWindow}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { panic("secret-panic-value") })
	_, err := newService(t, "main", boom).Invoke(context.Background(), "p", nil)
	if !errors.Is(err, ipc.ErrHandlerPanic) {
		t.Fatalf("err = %v, want ErrHandlerPanic", err)
	}
	if strings.Contains(err.Error(), "secret-panic-value") {
		t.Fatalf("error carries the panic value: %v", err)
	}
	// The service is still usable.
	ok := echoEntry("e", ipc.KindInvoke)
	if _, err := newService(t, "main", boom, ok).Invoke(context.Background(), "e", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
}

func TestRegistry_EveryRealChannelNamesItsWindows(t *testing.T) {
	for _, s := range newRegistry(t).Specs() {
		if len(s.Windows) == 0 {
			t.Errorf("%s: no window marker", s.Channel)
		}
	}
}
