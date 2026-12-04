package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/logging"
)

func serviceOf(t *testing.T, window string, entries []Entry) *Service {
	t.Helper()
	reg, err := NewRegistryFrom(entries...)
	if err != nil {
		t.Fatal(err)
	}
	return NewService(reg, WithWindowResolver(func(context.Context) string { return window }))
}

// ---- logging ----

type fakeLogging struct {
	init  []logging.InitData
	added []logging.Entry
	info  logging.SessionInfo
	err   error
}

func (f *fakeLogging) Init(_ context.Context, d logging.InitData) error {
	f.init = append(f.init, d)
	return f.err
}
func (f *fakeLogging) Add(_ context.Context, e logging.Entry) error {
	f.added = append(f.added, e)
	return f.err
}
func (f *fakeLogging) Info(context.Context) (logging.SessionInfo, error) { return f.info, f.err }

func TestLogging_PayloadsOfTheRenderer(t *testing.T) {
	f := &fakeLogging{}
	svc := serviceOf(t, WindowMain, loggingEntries(f))
	ctx := context.Background()

	// The shapes init.js and utils/app.js send, with the time they measure.
	if _, err := svc.Send(ctx, "logging:init", json.RawMessage(`{"date":1700000000000,"id":"abc12"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, "logging:add", json.RawMessage(`{"date":1700000000001,"log":"hello","type":"info"}`)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.init, []logging.InitData{{ID: "abc12"}}) {
		t.Errorf("init = %v", f.init)
	}
	if !reflect.DeepEqual(f.added, []logging.Entry{{Type: "info", Log: "hello"}}) {
		t.Errorf("added = %v", f.added)
	}
	// The renderer cannot back-date: the date is dropped, not forwarded.
	if !f.added[0].Date.IsZero() {
		t.Errorf("date forwarded: %v", f.added[0].Date)
	}
	if _, err := svc.Send(ctx, "logging:add", json.RawMessage(`{"log":"x","type":"info","level":3}`)); !errors.Is(err, ErrBadPayload) {
		t.Errorf("unknown field: %v", err)
	}
}

func TestLogging_GetInfo(t *testing.T) {
	tests := []struct {
		name string
		info logging.SessionInfo
		want string
	}{
		{"session started", logging.SessionInfo{File: "s.log"}, `{"folder":null,"file":"s.log"}`},
		{"before init", logging.SessionInfo{}, `{"folder":null,"file":null}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceOf(t, WindowMain, loggingEntries(&fakeLogging{info: tt.info}))
			v, err := svc.Invoke(context.Background(), "logging:get:info", nil)
			b, _ := json.Marshal(v)
			if err != nil || string(b) != tt.want {
				t.Fatalf("info = %s, %v", b, err)
			}
		})
	}
}

func TestLogging_ServiceErrorsReachTheCaller(t *testing.T) {
	svc := serviceOf(t, WindowMain, loggingEntries(&fakeLogging{err: logging.ErrAlreadyStarted}))
	if _, err := svc.Send(context.Background(), "logging:init", json.RawMessage(`{"id":"a"}`)); !errors.Is(err, logging.ErrAlreadyStarted) {
		t.Fatalf("err = %v", err)
	}
}

// ---- config ----

type fakeConfig struct {
	values map[[2]string]string
	set    []config.Setting
	all    map[string]map[string]string
	err    error
}

func (f *fakeConfig) Get(_ context.Context, s, k string) (string, bool, error) {
	v, ok := f.values[[2]string{s, k}]
	return v, ok, f.err
}
func (f *fakeConfig) Set(_ context.Context, s, k, v string) error {
	f.set = append(f.set, config.Setting{Section: s, Key: k, Value: v})
	return f.err
}
func (f *fakeConfig) GetAll(context.Context) (map[string]map[string]string, error) {
	return f.all, f.err
}
func (f *fakeConfig) SetMany(_ context.Context, s []config.Setting) error {
	f.set = append(f.set, s...)
	return f.err
}

func TestConfig_CopyrightAcknowledged(t *testing.T) {
	key := [2]string{"security", "cassandraCopyrightAcknowledged"}
	tests := []struct {
		name string
		f    *fakeConfig
		want bool
	}{
		{"acknowledged", &fakeConfig{values: map[[2]string]string{key: "true"}}, true},
		{"false", &fakeConfig{values: map[[2]string]string{key: "false"}}, false},
		{"missing", &fakeConfig{}, false},
		{"unreadable", &fakeConfig{err: config.ErrNotAllowed}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceOf(t, WindowIntro, configEntries(tt.f))
			replies, err := svc.Send(context.Background(), "cassandra-copyright-acknowledged", nil)
			want := []Reply{{Channel: "cassandra-copyright-acknowledged", Payload: tt.want}}
			if err != nil || !reflect.DeepEqual(replies, want) {
				t.Fatalf("replies = %v, %v", replies, err)
			}
		})
	}
}

func TestConfig_AcknowledgePersists(t *testing.T) {
	f := &fakeConfig{}
	svc := serviceOf(t, WindowIntro, configEntries(f))
	if _, err := svc.Send(context.Background(), "cassandra-copyright-acknowledged:true", nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.set, []config.Setting{{Section: "security", Key: "cassandraCopyrightAcknowledged", Value: "true"}}) {
		t.Fatalf("set = %v", f.set)
	}
}

func TestAppConfig_GetAllAndSetMany(t *testing.T) {
	f := &fakeConfig{all: map[string]map[string]string{"ui": {"language": "en"}}}
	svc := serviceOf(t, WindowMain, appConfigEntries(f))
	ctx := context.Background()
	v, err := svc.Invoke(ctx, ConfigGetAll, nil)
	if err != nil || !reflect.DeepEqual(v, f.all) {
		t.Fatalf("get-all = %v, %v", v, err)
	}
	if _, err := svc.Invoke(ctx, ConfigSetMany, json.RawMessage(`{"settings":[{"section":"ui","key":"language","value":"fr"}]}`)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.set, []config.Setting{{Section: "ui", Key: "language", Value: "fr"}}) {
		t.Fatalf("set = %v", f.set)
	}
	if _, err := svc.Invoke(ctx, ConfigSetMany, json.RawMessage(`{"settings":[{"section":"ui","key":"language","value":"fr","x":1}]}`)); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("unknown field: %v", err)
	}
}

// ---- metadata ----

type fakeMeta struct {
	blobs map[string]string
	err   error
}

func (f *fakeMeta) SaveMetadata(_ context.Context, name, text string) error {
	if f.err != nil {
		return f.err
	}
	f.blobs[name] = text
	return nil
}
func (f *fakeMeta) LoadMetadata(_ context.Context, name string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	t, ok := f.blobs[name]
	if !ok {
		return "", errors.New("not found")
	}
	return t, nil
}

func TestMetadata_RoundTripAndReplyName(t *testing.T) {
	f := &fakeMeta{blobs: map[string]string{}}
	svc := serviceOf(t, WindowMain, metadataEntries(f))
	ctx := context.Background()
	if _, err := svc.Send(ctx, "background:text:encrypt", json.RawMessage(`{"text":"secret","keychainOSName":"metadata_ab12"}`)); err != nil {
		t.Fatal(err)
	}
	replies, err := svc.Send(ctx, "background:text:decrypt", json.RawMessage(`{"requestID":"_9f","keychainOSName":"metadata_ab12"}`))
	want := []Reply{{Channel: "background:text:decrypt:result:_9f", Payload: "secret"}}
	if err != nil || !reflect.DeepEqual(replies, want) {
		t.Fatalf("replies = %v, %v", replies, err)
	}
}

func TestMetadata_FailureIsAnEmptyText(t *testing.T) {
	svc := serviceOf(t, WindowMain, metadataEntries(&fakeMeta{blobs: map[string]string{}}))
	replies, err := svc.Send(context.Background(), "background:text:decrypt", json.RawMessage(`{"requestID":"_1","keychainOSName":"metadata_missing"}`))
	want := []Reply{{Channel: "background:text:decrypt:result:_1", Payload: ""}}
	if err != nil || !reflect.DeepEqual(replies, want) {
		t.Fatalf("replies = %v, %v", replies, err)
	}
}

func TestMetadata_RejectsWhatTheRendererMustNotSend(t *testing.T) {
	svc := serviceOf(t, WindowMain, metadataEntries(&fakeMeta{blobs: map[string]string{}}))
	ctx := context.Background()
	tests := []struct{ name, channel, payload string }{
		{"RSA key in the payload", "background:text:encrypt", `{"key":"-----BEGIN","text":"x","keychainOSName":"n"}`},
		{"encrypt without a name", "background:text:encrypt", `{"text":"x","keychainOSName":null}`},
		{"decrypt without a name", "background:text:decrypt", `{"requestID":"_1","keychainOSName":null}`},
		{"request ID that is not an ID", "background:text:decrypt", `{"requestID":"a:b","keychainOSName":"n"}`},
		{"empty request ID", "background:text:decrypt", `{"requestID":"","keychainOSName":"n"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Send(ctx, tt.channel, json.RawMessage(tt.payload)); !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err = %v, want ErrBadPayload", err)
			}
		})
	}
}

// ---- keychain ----

type fakeKeychain struct {
	data map[[2]string]string
}

func (f *fakeKeychain) Get(_ context.Context, slot, id string) (string, error) {
	v, ok := f.data[[2]string{slot, id}]
	if !ok {
		return "", keychain.ErrNotFound
	}
	return v, nil
}
func (f *fakeKeychain) Set(_ context.Context, slot, id, v string) error {
	f.data[[2]string{slot, id}] = v
	return nil
}
func (f *fakeKeychain) Delete(_ context.Context, slot, id string) error {
	if _, ok := f.data[[2]string{slot, id}]; !ok {
		return keychain.ErrNotFound
	}
	delete(f.data, [2]string{slot, id})
	return nil
}

func TestKeychain_KeytarCalls(t *testing.T) {
	f := &fakeKeychain{data: map[[2]string]string{}}
	svc := serviceOf(t, WindowMain, keychainEntries(f))
	ctx := context.Background()
	call := func(ch, payload string) (any, error) { return svc.Invoke(ctx, ch, json.RawMessage(payload)) }

	// A slot with a fixed account: findPassword names no account.
	if _, err := call(KeytarSet, `{"service":"AxonOpsWorkbenchVarsManifest","account":"content","password":"[]"}`); err != nil {
		t.Fatal(err)
	}
	if v, err := call(KeytarFind, `{"service":"AxonOpsWorkbenchVarsManifest","account":""}`); err != nil || v != "[]" {
		t.Fatalf("find = %v, %v", v, err)
	}
	// Missing is null, as keytar answers.
	if v, err := call(KeytarFind, `{"service":"AxonOpsWorkbenchAIAssistant","account":""}`); err != nil || string(v.(json.RawMessage)) != "null" {
		t.Fatalf("find missing = %v, %v", v, err)
	}
	// One entry per connection in the secrets slot; the account is the ID.
	if _, err := call(KeytarSet, `{"service":"AxonOpsWorkbenchClustersSecrets","account":"c1","password":"{}"}`); err != nil {
		t.Fatal(err)
	}
	if v, err := call(KeytarDelete, `{"service":"AxonOpsWorkbenchClustersSecrets","account":"c1"}`); err != nil || v != true {
		t.Fatalf("delete = %v, %v", v, err)
	}
	if v, err := call(KeytarDelete, `{"service":"AxonOpsWorkbenchClustersSecrets","account":"c1"}`); err != nil || v != false {
		t.Fatalf("delete again = %v, %v", v, err)
	}
}

func TestKeychain_RefusesWhatTheServiceDoesNotKnow(t *testing.T) {
	svc := serviceOf(t, WindowMain, keychainEntries(&fakeKeychain{data: map[[2]string]string{}}))
	ctx := context.Background()
	tests := []struct{ name, channel, payload string }{
		{"the RSA key service", KeytarFind, `{"service":"AxonOpsWorkbench","account":""}`},
		{"any other service", KeytarFind, `{"service":"login","account":""}`},
		{"a fixed slot with another account", KeytarSet, `{"service":"AxonOpsWorkbenchVarsValues","account":"other","password":"x"}`},
		{"a fixed slot with no account on set", KeytarSet, `{"service":"AxonOpsWorkbenchVarsValues","account":"","password":"x"}`},
		{"the secrets slot with no account", KeytarFind, `{"service":"AxonOpsWorkbenchClustersSecrets","account":""}`},
		{"delete with no account", KeytarDelete, `{"service":"AxonOpsWorkbenchClustersSecrets","account":""}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Invoke(ctx, tt.channel, json.RawMessage(tt.payload)); !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err = %v, want ErrBadPayload", err)
			}
		})
	}
}

// ---- lifecycle ----

type fakeHost struct {
	mu      sync.Mutex
	events  []string
	dark    bool
	focus   bool
	pushed  []Reply
	pushTo  []string
	menus   []shownMenu
	menuErr error

	badge       []int
	protection  []bool
	boxes       []MessageBox
	boxWindows  []string
	boxErr      error
	boxClose    func(button int)
	relaunches  int
	relaunchErr error
}

type shownMenu struct {
	window   string
	items    []MenuItem
	x, y     int
	onSelect func(MenuItem)
}

func (h *fakeHost) rec(s string) { h.mu.Lock(); h.events = append(h.events, s); h.mu.Unlock() }
func (h *fakeHost) Push(w, ch string, p any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, "push:"+w+":"+ch)
	h.pushed = append(h.pushed, Reply{Channel: ch, Payload: p})
	h.pushTo = append(h.pushTo, w)
	return nil
}
func (h *fakeHost) Show(w string)             { h.rec("show:" + w) }
func (h *fakeHost) Maximise(w string)         { h.rec("maximise:" + w) }
func (h *fakeHost) Close(w string)            { h.rec("close:" + w) }
func (h *fakeHost) ToggleFullscreen(w string) { h.rec("fullscreen:" + w) }
func (h *fakeHost) IsFocused(string) bool     { return h.focus }
func (h *fakeHost) Quit()                     { h.rec("quit") }
func (h *fakeHost) Minimise(w string)         { h.rec("minimise:" + w) }
func (h *fakeHost) Hide(w string)             { h.rec("hide:" + w) }
func (h *fakeHost) Relaunch() error {
	h.mu.Lock()
	h.relaunches++
	h.events = append(h.events, "relaunch")
	h.mu.Unlock()
	return h.relaunchErr
}
func (h *fakeHost) SetBadge(n int) { h.mu.Lock(); h.badge = append(h.badge, n); h.mu.Unlock() }
func (h *fakeHost) SetContentProtection(w string, on bool) {
	h.mu.Lock()
	h.protection = append(h.protection, on)
	h.events = append(h.events, "protect:"+w)
	h.mu.Unlock()
}
func (h *fakeHost) ShowMessageBox(w string, b MessageBox, onClose func(int)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, "box:"+w)
	h.boxes = append(h.boxes, b)
	h.boxWindows = append(h.boxWindows, w)
	h.boxClose = onClose
	return h.boxErr
}
func (h *fakeHost) IsDarkMode() bool { return h.dark }
func (h *fakeHost) ShowContextMenu(w string, items []MenuItem, x, y int, onSelect func(MenuItem)) error {
	h.rec("menu:" + w)
	h.menus = append(h.menus, shownMenu{window: w, items: items, x: x, y: y, onSelect: onSelect})
	return h.menuErr
}

func TestLifecycle_ShowsTheMainWindowOnceBothReported(t *testing.T) {
	want := []string{"close:intro", "show:main", "maximise:main", "push:main:windows-shown"}
	for name, order := range map[string][2]string{
		"intro first": {"loaded", "initialized"},
		"main first":  {"initialized", "loaded"},
	} {
		t.Run(name, func(t *testing.T) {
			h := &fakeHost{}
			l := NewLifecycle(h)
			step := map[string]func(){"loaded": l.Loaded, "initialized": l.Initialized}
			step[order[0]]()
			if len(h.events) != 0 || l.Shown() {
				t.Fatalf("acted after one report: %v", h.events)
			}
			step[order[1]]()
			step[order[1]]() // a repeat must not show the window again
			step[order[0]]()
			if !reflect.DeepEqual(h.events, want) || !l.Shown() {
				t.Fatalf("events = %v", h.events)
			}
		})
	}
}

func lifecycleService(t *testing.T, h *fakeHost, window, extra string) *Service {
	t.Helper()
	return serviceOf(t, window, lifecycleGroup(&Deps{Host: h, ExtraResourcesPath: extra}))
}

func TestLifecycle_WindowLoadedPushesExtraResourcesPathToMainOnly(t *testing.T) {
	h := &fakeHost{}
	if _, err := lifecycleService(t, h, WindowMain, "").Send(context.Background(), WindowLoaded, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.pushed, []Reply{{Channel: ExtraResourcesPath, Payload: nil}}) || h.pushTo[0] != WindowMain {
		t.Fatalf("pushed = %v to %v (a development run sends null)", h.pushed, h.pushTo)
	}

	h = &fakeHost{}
	if _, err := lifecycleService(t, h, WindowMain, "/res").Send(context.Background(), WindowLoaded, nil); err != nil || h.pushed[0].Payload != "/res" {
		t.Fatalf("pushed = %v, %v", h.pushed, err)
	}

	h = &fakeHost{}
	if _, err := lifecycleService(t, h, WindowIntro, "").Send(context.Background(), WindowLoaded, nil); err != nil || len(h.pushed) != 0 {
		t.Fatalf("intro window got a push: %v, %v", h.pushed, err)
	}
}

func TestLifecycle_WindowChannels(t *testing.T) {
	h := &fakeHost{dark: true, focus: true}
	ctx := context.Background()

	if _, err := lifecycleService(t, h, WindowIntro, "").Send(ctx, "options:actions:quit:init", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := lifecycleService(t, h, WindowMain, "").Send(ctx, "options:view:toggle-fullscreen", nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.events, []string{"quit", "fullscreen:main"}) {
		t.Fatalf("events = %v", h.events)
	}
	// The intro window cannot toggle the main window's full screen.
	if _, err := lifecycleService(t, h, WindowIntro, "").Send(ctx, "options:view:toggle-fullscreen", nil); !errors.Is(err, ErrForbiddenWindow) {
		t.Errorf("intro toggling full screen: %v", err)
	}
	// And the main window cannot quit through the intro's hard-quit channel.
	if _, err := lifecycleService(t, h, WindowMain, "").Send(ctx, "options:actions:quit:init", nil); !errors.Is(err, ErrForbiddenWindow) {
		t.Errorf("main window hard quit: %v", err)
	}

	main := lifecycleService(t, h, WindowMain, "")
	if v, err := main.Invoke(ctx, "window:focused", nil); err != nil || v != true {
		t.Errorf("focused = %v, %v", v, err)
	}
	replies, err := main.Send(ctx, "theme:is-dark", nil)
	if err != nil || !reflect.DeepEqual(replies, []Reply{{Channel: "theme:is-dark", Payload: true}}) {
		t.Errorf("theme = %v, %v", replies, err)
	}
	if v, err := main.Invoke(ctx, "app-path:get", nil); err != nil || v != "" {
		t.Errorf("app-path = %v, %v", v, err)
	}
	if replies, err := main.Send(ctx, "cli:ready", nil); err != nil || len(replies) != 0 {
		t.Errorf("cli:ready = %v, %v", replies, err)
	}
}

func TestLifecycle_CheckAppFormat(t *testing.T) {
	svc := serviceOf(t, WindowMain, lifecycleGroup(&Deps{Host: &fakeHost{}, AppFormat: AppFormat{DevMode: true, LinuxSnap: "rev1"}}))
	v, err := svc.Invoke(context.Background(), "check-app-format", nil)
	want := map[string]any{"devMode": true, "macOSAppStore": false, "windowsStore": false, "linuxSnap": "rev1", "linuxFlatpak": false}
	if err != nil || !reflect.DeepEqual(v, want) {
		t.Fatalf("format = %v, %v", v, err)
	}
}

func TestCheckTargets(t *testing.T) {
	services := map[string]reflect.Type{"logging": reflect.TypeFor[*logging.Service]()}
	specs := []Spec{
		{Channel: "ok", Targets: []string{"logging.Service.Add", "host:window"}},
		{Channel: "typo", Targets: []string{"logging.Service.Ad"}},
		{Channel: "nopkg", Targets: []string{"nothing.Service.Add"}},
		{Channel: "shape", Targets: []string{"logging.Add"}},
		{Channel: "host", Targets: []string{"host:everything"}},
	}
	got := CheckTargets(specs, services)
	if len(got) != 4 {
		t.Fatalf("problems = %v", got)
	}
}
