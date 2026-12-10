//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/ipc"
	"github.com/axonops/axonops-workbench/internal/ipc/chanscan"
	"github.com/axonops/axonops-workbench/internal/services/aisettings"
	"github.com/axonops/axonops-workbench/internal/services/biometric"
	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/credits"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/crypto/cryptotest"
	"github.com/axonops/axonops-workbench/internal/services/docker"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
	"github.com/axonops/axonops-workbench/internal/services/logging"
	"github.com/axonops/axonops-workbench/internal/services/machineid"
	"github.com/axonops/axonops-workbench/internal/services/scripts"
	"github.com/axonops/axonops-workbench/internal/services/sshtunnel"
	"github.com/axonops/axonops-workbench/internal/services/toolpaths"
	"github.com/axonops/axonops-workbench/internal/services/transform"
	"github.com/axonops/axonops-workbench/internal/services/updater"
)

// ipcState is the IPC part of a scenario.
type ipcState struct {
	entries []ipc.Entry
	svc     *ipc.Service
	window  string // the window the next call comes from

	calls map[string]*atomic.Int32 // handler calls by channel

	value   any
	replies []ipc.Reply
	err     error
	called  bool

	specs []ipc.Spec // for the target checks
	probs []string

	fileMgr      *files.Manager // workspaces scenarios
	cqlOn        bool           // serve the cql channels over the scenario's fake cluster
	cqlTunnel    bool           // ... with a real tunnel manager behind them
	xferOn       bool           // ... with COPY and file runs, and a host that records the pushes
	pushes       recordingPushes
	conn         *connWorld // connections scenarios
	manifestSeed string

	menuHost    *menuHost // context menu scenarios
	noMachineID bool
	bio         *bddTouchID // biometric scenarios; created by the ipc layer when absent
	launch      recordingLauncher
	webviews    recordingWebWindows
	wvSources   fakeWebSources
	registry    *ipc.Registry
}

type ipcEcho struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

func (w *world) ipcEntry(spec ipc.Spec, fn func(ctx context.Context, p ipcEcho) (ipc.Result, error)) {
	s := &w.ip
	if s.calls == nil {
		s.calls = map[string]*atomic.Int32{}
	}
	ctr := &atomic.Int32{}
	s.calls[spec.Channel] = ctr
	spec.Targets = []string{ipc.HostTarget + "app"}
	if len(spec.Windows) == 0 {
		spec.Windows = []string{ipc.AnyWindow}
	}
	s.entries = append(s.entries, ipc.Handle(spec, func(ctx context.Context, _ ipc.Call, p ipcEcho) (ipc.Result, error) {
		ctr.Add(1)
		return fn(ctx, p)
	}))
}

// ipcRebuild builds the service from the entries so far. The calling window is
// whatever the scenario's current call says.
func (w *world) ipcRebuild() error {
	s := &w.ip
	reg, err := ipc.NewRegistryFrom(s.entries...)
	if err != nil {
		return err
	}
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) aRegistryWithEchoChannels(send, invoke string) error {
	echo := func(_ context.Context, p ipcEcho) (ipc.Result, error) {
		return ipc.Result{Value: p, Replies: []ipc.Reply{{Channel: send + ":reply", Payload: "main:" + p.Name}}}, nil
	}
	w.ipcEntry(ipc.Spec{Channel: send, Kind: ipc.KindSend}, echo)
	w.ipcEntry(ipc.Spec{Channel: invoke, Kind: ipc.KindInvoke}, echo)
	return w.ipcRebuild()
}

func (w *world) theChannelAcceptsAtMost(channel string, n int) error {
	w.ipcEntry(ipc.Spec{Channel: channel, Kind: ipc.KindSend, MaxPayload: n},
		func(context.Context, ipcEcho) (ipc.Result, error) { return ipc.Result{}, nil })
	return w.ipcRebuild()
}

func (w *world) theChannelWaitsForItsDeadline(channel string, amount int, unit string) error {
	d := time.Duration(amount) * time.Millisecond
	if unit == "minute" {
		d = time.Duration(amount) * time.Minute
	}
	w.ipcEntry(ipc.Spec{Channel: channel, Kind: ipc.KindInvoke, Timeout: d},
		func(ctx context.Context, _ ipcEcho) (ipc.Result, error) {
			<-ctx.Done()
			return ipc.Result{}, ctx.Err()
		})
	return w.ipcRebuild()
}

func (w *world) theChannelReturnsAfterItsDeadline(channel string) error {
	w.ipcEntry(ipc.Spec{Channel: channel, Kind: ipc.KindInvoke, Timeout: time.Millisecond},
		func(ctx context.Context, _ ipcEcho) (ipc.Result, error) {
			<-ctx.Done()
			return ipc.Result{Value: "too late"}, nil
		})
	return w.ipcRebuild()
}

func (w *world) theChannelIsLimitedToWindow(channel, window string) error {
	s := &w.ip
	s.entries = append(s.entries, ipc.Handle(ipc.Spec{Channel: channel, Kind: ipc.KindSend, Windows: []string{window}, Targets: []string{ipc.HostTarget + "window"}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil }))
	return w.ipcRebuild()
}

func (w *world) theChannelIsOpenToAnyWindow(channel string) error {
	s := &w.ip
	s.entries = append(s.entries, ipc.Handle(ipc.Spec{Channel: channel, Kind: ipc.KindSend, Windows: []string{ipc.AnyWindow}, Targets: []string{ipc.HostTarget + "window"}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil }))
	return w.ipcRebuild()
}

func (w *world) theChannelPanics(channel, text string) error {
	s := &w.ip
	s.entries = append(s.entries, ipc.Handle(ipc.Spec{Channel: channel, Kind: ipc.KindInvoke, Windows: []string{ipc.AnyWindow}, Targets: []string{ipc.HostTarget + "app"}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { panic(text) }))
	return w.ipcRebuild()
}

func (w *world) theRefusalDoesNotContain(text string) error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if w.ip.err != nil && strings.Contains(w.ip.err.Error(), text) {
		return fmt.Errorf("the error repeats %q: %v", text, w.ip.err)
	}
	return nil
}

func (w *world) registeringAChannelWithWindows(what string) error {
	var windows []string
	switch what {
	case "no window":
	case "an empty window name":
		windows = []string{""}
	default:
		windows = []string{ipc.AnyWindow, ipc.WindowMain}
	}
	e := ipc.Handle(ipc.Spec{Channel: "x", Kind: ipc.KindSend, Windows: windows, Targets: []string{ipc.HostTarget + "app"}},
		func(context.Context, ipc.Call, ipc.None) (ipc.Result, error) { return ipc.Result{}, nil })
	_, w.ip.err = ipc.NewRegistryFrom(e)
	w.ip.called = true
	return nil
}

func (w *world) theRegistryRefusesTheChannel() error {
	if w.ip.err == nil {
		return errors.New("the registry accepted the channel")
	}
	return nil
}

// ipcCall makes one call as the named window. A payload of "nothing" is an
// absent payload; "null" is JSON null.
func (w *world) ipcCall(window, verb, channel, payload string, cancelled bool) error {
	s := &w.ip
	if s.svc == nil {
		return errors.New("no ipc service in this scenario")
	}
	s.window = map[string]string{"unknown": ""}[window]
	if window != "unknown" {
		s.window = window
	}
	var raw json.RawMessage
	if payload != "nothing" {
		raw = json.RawMessage(w.expandTokens(payload, true))
	}
	ctx := context.Background()
	if cancelled {
		c, cancel := context.WithCancel(ctx)
		cancel()
		ctx = c
	}
	s.called = true
	s.value, s.replies, s.err = nil, nil, nil
	if verb == "invokes" {
		s.value, s.err = s.svc.Invoke(ctx, channel, raw)
	} else {
		s.replies, s.err = s.svc.Send(ctx, channel, raw)
	}
	return nil
}

func (w *world) windowCalls(window, verb, channel, payload string) error {
	if payload == "" {
		payload = "nothing"
	}
	return w.ipcCall(window, verb, channel, payload, false)
}

func (w *world) windowCallsWithSize(window, verb, channel string, n int) error {
	const overhead = len(`{"name":""}`)
	if n < overhead {
		return fmt.Errorf("a payload of %d bytes cannot be a valid echo payload", n)
	}
	body := `{"name":"` + strings.Repeat("x", n-overhead) + `"}`
	return w.ipcCall(window, verb, channel, body, false)
}

func (w *world) windowCallsCancelled(window, verb, channel, payload string) error {
	return w.ipcCall(window, verb, channel, payload, true)
}

func (w *world) ipcRan() error {
	if !w.ip.called {
		return errors.New("no ipc call has been made in this scenario")
	}
	return nil
}

func (w *world) theCallSucceeds() error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if w.ip.err != nil {
		return fmt.Errorf("expected success, got %w", w.ip.err)
	}
	return nil
}

func (w *world) theCallIsRefused() error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if w.ip.err == nil {
		return errors.New("expected the call to be refused, it succeeded")
	}
	return nil
}

func (w *world) theCallIsRefusedAs(kind string) error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	want := map[string]error{
		"an unknown channel": ipc.ErrUnknownChannel,
		"too large":          ipc.ErrPayloadTooLarge,
		"an invalid payload": ipc.ErrBadPayload,
		"timed out":          ipc.ErrTimeout,
		"failed":             ipc.ErrHandlerPanic,
	}[kind]
	if want == nil {
		return fmt.Errorf("unknown refusal %q", kind)
	}
	if !errors.Is(w.ip.err, want) {
		return fmt.Errorf("expected %v, got %v", want, w.ip.err)
	}
	return nil
}

func (w *world) theCallIsRefusedForThisWindow() error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if !errors.Is(w.ip.err, ipc.ErrForbiddenWindow) {
		return fmt.Errorf("expected %v, got %v", ipc.ErrForbiddenWindow, w.ip.err)
	}
	return nil
}

func (w *world) theCallOutcome(outcome string) error {
	if outcome == "allowed" {
		return w.theCallSucceeds()
	}
	return w.theCallIsRefusedForThisWindow()
}

func (w *world) theCallFailsBecauseCancelled() error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if !errors.Is(w.ip.err, context.Canceled) || errors.Is(w.ip.err, ipc.ErrTimeout) {
		return fmt.Errorf("expected a cancellation, got %v", w.ip.err)
	}
	return nil
}

func (w *world) theRefusalDoesNotRepeatThePayload() error {
	if w.ip.err != nil && strings.Contains(w.ip.err.Error(), "s3cr3t") {
		return fmt.Errorf("the error repeats the payload: %v", w.ip.err)
	}
	return nil
}

func (w *world) theCallerReceivesReply(channel string, kind string, want string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	var wantValue any = want
	if kind == "value" {
		wantValue = want == "true"
	}
	for _, r := range w.ip.replies {
		if r.Channel == channel {
			if !reflect.DeepEqual(r.Payload, wantValue) {
				return fmt.Errorf("reply %q carries %#v, want %#v", channel, r.Payload, wantValue)
			}
			return nil
		}
	}
	return fmt.Errorf("no reply on %q; replies are %v", channel, w.ip.replies)
}

func (w *world) theReturnedValueIs(want string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	got, _ := json.Marshal(w.ip.value)
	var a, b any
	_ = json.Unmarshal(got, &a)
	_ = json.Unmarshal([]byte(want), &b)
	if !reflect.DeepEqual(a, b) {
		return fmt.Errorf("returned %s, want %s", got, want)
	}
	return nil
}

func (w *world) theHandlerWasCalled(channel, how string) error {
	ctr := w.ip.calls[channel]
	if ctr == nil {
		return fmt.Errorf("no handler for %q", channel)
	}
	want := map[string]int32{"not called": 0, "called once": 1}[how]
	if got := ctr.Load(); got != want {
		return fmt.Errorf("handler of %q ran %d time(s), want %d", channel, got, want)
	}
	return nil
}

// ---- bound surface ----

func (w *world) theWebViewCanCallExactlyIPCMethods(tbl *godog.Table) error {
	var want []string
	for _, row := range tbl.Rows {
		want = append(want, row.Cells[0].Value)
	}
	typ := reflect.TypeFor[*ipc.Service]()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	return nil
}

func (w *world) theBoundIPCServiceEmbedsNothing() error {
	st := reflect.TypeFor[ipc.Service]()
	for i := 0; i < st.NumField(); i++ {
		if st.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", st.Field(i).Type)
		}
	}
	return nil
}

// ---- the application's registry ----

func boundServiceTypes() map[string]reflect.Type {
	return map[string]reflect.Type{
		"config":     reflect.TypeFor[*config.Service](),
		"logging":    reflect.TypeFor[*logging.Service](),
		"crypto":     reflect.TypeFor[*crypto.Service](),
		"keychain":   reflect.TypeFor[*keychain.Service](),
		"files":      reflect.TypeFor[*files.Service](),
		"sshtunnel":  reflect.TypeFor[*sshtunnel.Service](),
		"credits":    reflect.TypeFor[*credits.Service](),
		"cqlai":      reflect.TypeFor[*cqlai.Service](),
		"docker":     reflect.TypeFor[*docker.Service](),
		"transform":  reflect.TypeFor[*transform.Service](),
		"toolpaths":  reflect.TypeFor[*toolpaths.Service](),
		"scripts":    reflect.TypeFor[*scripts.Service](),
		"machineid":  reflect.TypeFor[*machineid.Service](),
		"updater":    reflect.TypeFor[*updater.Service](),
		"aisettings": reflect.TypeFor[*aisettings.Service](),
		"biometric":  reflect.TypeFor[*biometric.Service](),
	}
}

func (w *world) theApplicationsRegisteredChannels() error {
	reg, err := ipc.NewRegistry(&ipc.Deps{})
	if err != nil {
		return err
	}
	w.ip.specs = reg.Specs()
	return nil
}

func (w *world) everyChannelNamesARealTarget() error {
	if probs := ipc.CheckTargets(w.ip.specs, boundServiceTypes()); len(probs) > 0 {
		return fmt.Errorf("%s", strings.Join(probs, "; "))
	}
	return nil
}

func (w *world) thereIsAtLeastOneChannel() error {
	if len(w.ip.specs) == 0 {
		return errors.New("no channel is registered")
	}
	return nil
}

func (w *world) aChannelWhoseTargetIs(target string) error {
	w.ip.specs = []ipc.Spec{{Channel: "typo:channel", Targets: []string{target}}}
	return nil
}

func (w *world) theTargetCheckReportsTheChannel() error {
	probs := ipc.CheckTargets(w.ip.specs, boundServiceTypes())
	if len(probs) != 1 || !strings.HasPrefix(probs[0], "typo:channel:") {
		return fmt.Errorf("problems = %v", probs)
	}
	return nil
}

func (w *world) everySourceChannelIsAccountedFor() error {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "ipc", "testdata", "channels.json"))
	if err != nil {
		return err
	}
	var inv chanscan.Inventory
	if err := json.Unmarshal(b, &inv); err != nil {
		return err
	}
	reg, err := ipc.NewRegistry(&ipc.Deps{})
	if err != nil {
		return err
	}
	var missing []string
	for _, row := range ipc.StatusRows(reg, inv) {
		switch row.State {
		case ipc.Implemented, ipc.Answer, ipc.Internal:
		case ipc.Deferred, ipc.Orphan:
			if strings.TrimSpace(row.Reason) == "" {
				missing = append(missing, row.Channel+" (no reason)")
			}
		default:
			missing = append(missing, row.Channel)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("channels not accounted for: %v", missing)
	}
	if len(inv.Channels) == 0 {
		return errors.New("the inventory is empty")
	}
	return nil
}

// ---- the real services ----

type quietHost struct{}

func (quietHost) Push(string, string, any) error    { return nil }
func (quietHost) Show(string)                       {}
func (quietHost) Maximise(string)                   {}
func (quietHost) Close(string)                      {}
func (quietHost) ToggleFullscreen(string)           {}
func (quietHost) IsFocused(string) bool             { return false }
func (quietHost) Quit()                             {}
func (quietHost) Minimise(string)                   {}
func (quietHost) Hide(string)                       {}
func (quietHost) Relaunch() error                   { return nil }
func (quietHost) SetBadge(int)                      {}
func (quietHost) SetContentProtection(string, bool) {}
func (quietHost) ShowMessageBox(string, ipc.MessageBox, func(int)) error {
	return nil
}
func (quietHost) IsDarkMode() bool { return false }
func (quietHost) ShowContextMenu(string, []ipc.MenuItem, int, int, func(ipc.MenuItem)) error {
	return nil
}

func (w *world) configWithNotice(state string) error {
	value := map[string]string{"acknowledged": "true", "not acknowledged": "false"}[state]
	return w.writeConfig("[security]\nloggingEnabled=false\ncassandraCopyrightAcknowledged=" + value + "\n")
}

func (w *world) theIPCLayerOverTheRealServices() error {
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	cfgSvc := config.NewService(w.store())

	logMgr := logging.New(w.logDir)
	logSvc := logging.NewService(logMgr)

	specs := files.DefaultRoots("linux", true, "", w.dir, w.logDir, filepath.Join(w.dir, "temp"))
	fileMgr, err := files.NewManager(specs)
	if err != nil {
		return err
	}
	sealer := crypto.NewManager(cryptotest.NewMemoryKeyStore(), nil, crypto.WithKeyBits(1024))
	tfMgr := transform.NewManager(transform.WithSealer(sealer), transform.WithFiles(fileMgr), transform.WithGrants(fileMgr))
	w.onCleanup(tfMgr.Shutdown)

	reg, err := ipc.NewRegistry(&ipc.Deps{
		Host:      quietHost{},
		Config:    cfgSvc,
		Logging:   logSvc,
		Transform: transform.NewService(tfMgr),
	})
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theReturnedValueHasNullFolderAndFile(suffix string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	b, _ := json.Marshal(w.ip.value)
	var info struct {
		Folder *string `json:"folder"`
		File   *string `json:"file"`
	}
	if err := json.Unmarshal(b, &info); err != nil {
		return err
	}
	if info.Folder != nil {
		return fmt.Errorf("the log folder was disclosed: %q", *info.Folder)
	}
	if info.File == nil || !strings.HasSuffix(*info.File, suffix) {
		return fmt.Errorf("file = %v, want a name ending in %q", info.File, suffix)
	}
	return nil
}

func (w *world) theSessionLogContains(text string) error {
	files, _ := filepath.Glob(filepath.Join(w.logDir, "*.log"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), text) {
			return nil
		}
	}
	return fmt.Errorf("no session log in %s contains %q", w.logDir, text)
}

func (w *world) theMetadataBlobDoesNotContain(name, text string) error {
	var path string
	_ = filepath.WalkDir(w.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Base(p) == name+".blob" {
			path = p
		}
		return nil
	})
	if path == "" {
		return fmt.Errorf("no blob %s under %s", name, w.dir)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) == 0 || strings.Contains(string(b), text) {
		return fmt.Errorf("blob %s is empty or holds the plain text", name)
	}
	return nil
}

func (w *world) noMetadataBlobOutsideInternalData() error {
	var found []string
	_ = filepath.WalkDir(w.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Base(p) == "escape.blob" {
			found = append(found, p)
		}
		return nil
	})
	if len(found) > 0 {
		return fmt.Errorf("found %v", found)
	}
	return nil
}

func registerIPC(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a registry with an "([^"]*)" send channel and an "([^"]*)" invoke channel$`, w.aRegistryWithEchoChannels)
	sc.Step(`^the "([^"]*)" channel accepts at most (\d+) bytes$`, w.theChannelAcceptsAtMost)
	sc.Step(`^the "([^"]*)" channel allows (\d+) (millisecond|minute)s? and waits for its deadline$`, w.theChannelWaitsForItsDeadline)
	sc.Step(`^the "([^"]*)" channel allows 1 millisecond and returns a value after its deadline$`, w.theChannelReturnsAfterItsDeadline)
	sc.Step(`^the "([^"]*)" channel may only be used by the "([^"]*)" window$`, w.theChannelIsLimitedToWindow)

	sc.Step(`^the "([^"]*)" channel may be used by any window$`, w.theChannelIsOpenToAnyWindow)
	sc.Step(`^the "([^"]*)" channel panics with "([^"]*)"$`, w.theChannelPanics)
	sc.Step(`^the refusal does not contain "([^"]*)"$`, w.theRefusalDoesNotContain)
	sc.Step(`^a channel is registered with (no window|an empty window name|any window mixed with a named one)$`, w.registeringAChannelWithWindows)
	sc.Step(`^the registry refuses the channel$`, w.theRegistryRefusesTheChannel)
	sc.Step(`^the (main|intro|unknown|webview-1) window (sends|invokes) "([^"]*)"(?: with the payload (.*))?$`, w.windowCalls)
	sc.Step(`^the (main|intro|unknown|webview-1) window (sends|invokes) "([^"]*)" with a payload of (\d+) bytes$`, w.windowCallsWithSize)
	sc.Step(`^the (main|intro|unknown|webview-1) window (sends|invokes) "([^"]*)" after cancelling the call with the payload (.*)$`, w.windowCallsCancelled)

	sc.Step(`^the call succeeds$`, w.theCallSucceeds)
	sc.Step(`^the call is refused$`, w.theCallIsRefused)
	sc.Step(`^the call is refused as (an unknown channel|too large|an invalid payload|timed out|failed)$`, w.theCallIsRefusedAs)
	sc.Step(`^the call is refused for this window$`, w.theCallIsRefusedForThisWindow)
	sc.Step(`^the outcome for that window is (allowed|refused)$`, w.theCallOutcome)
	sc.Step(`^the call fails because it was cancelled$`, w.theCallFailsBecauseCancelled)
	sc.Step(`^the refusal does not repeat the payload$`, w.theRefusalDoesNotRepeatThePayload)
	sc.Step(`^the caller receives the reply "([^"]*)" with the (text|value) "?([^"]*?)"?$`, w.theCallerReceivesReply)
	sc.Step(`^the returned value is (.*)$`, w.theReturnedValueIs)
	sc.Step(`^the handler of "([^"]*)" (?:was )?(not called|called once)$`, w.theHandlerWasCalled)

	sc.Step(`^the web view can call exactly these ipc methods:$`, w.theWebViewCanCallExactlyIPCMethods)
	sc.Step(`^the bound ipc service embeds nothing$`, w.theBoundIPCServiceEmbedsNothing)

	sc.Step(`^the application's registered channels$`, w.theApplicationsRegisteredChannels)
	sc.Step(`^every channel names a bound service method or host facility that exists$`, w.everyChannelNamesARealTarget)
	sc.Step(`^there is at least one channel$`, w.thereIsAtLeastOneChannel)
	sc.Step(`^a channel whose target is "([^"]*)"$`, w.aChannelWhoseTargetIs)
	sc.Step(`^the target check reports the channel$`, w.theTargetCheckReportsTheChannel)
	sc.Step(`^every channel the sources use is implemented, answered, deferred or orphaned with a reason$`, w.everySourceChannelIsAccountedFor)

	sc.Step(`^a config file with the licence notice (acknowledged|not acknowledged)$`, w.configWithNotice)
	sc.Step(`^the ipc layer over the real services$`, w.theIPCLayerOverTheRealServices)
	sc.Step(`^the returned value has a null folder and a file name ending in "([^"]*)"$`, w.theReturnedValueHasNullFolderAndFile)
	sc.Step(`^the session log contains "([^"]*)"$`, w.theSessionLogContains)
	sc.Step(`^the metadata blob "([^"]*)" on disk does not contain "([^"]*)"$`, w.theMetadataBlobDoesNotContain)
	sc.Step(`^no metadata blob exists outside the internal data folder$`, w.noMetadataBlobOutsideInternalData)
}
