package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/internal/services/docker"
	"github.com/axonops/axonops-workbench/internal/services/files"
)

type fakeSources struct {
	urls  []string
	ports []int
}

func (f fakeSources) AxonOpsURLs(context.Context) []string { return f.urls }
func (f fakeSources) LoopbackPorts(context.Context) []int  { return f.ports }

type recWindows struct {
	mu       sync.Mutex
	opened   []string
	closers  []func()
	failWith error
}

func (r *recWindows) OpenWebview(_ context.Context, address string, onClosed func()) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	r.opened = append(r.opened, address)
	r.closers = append(r.closers, onClosed)
	return nil
}

type webviewRig struct {
	svc *Service
	win *recWindows
	d   *Deps
	now time.Time
}

func newWebviewRig(t *testing.T, window string, src fakeSources) *webviewRig {
	t.Helper()
	r := &webviewRig{win: &recWindows{}, now: time.Unix(5000, 0)}
	r.d = &Deps{Webviews: r.win, WebviewSources: src}
	r.d.webview().now = func() time.Time { return r.now }
	r.svc = serviceOf(t, window, webviewGroup(r.d))
	return r
}

func (r *webviewRig) open(t *testing.T, url string) error {
	t.Helper()
	r.now = r.now.Add(time.Second)
	body, _ := json.Marshal(webviewPayload{URL: url})
	_, err := invoke(t, r.svc, WebviewOpen, string(body))
	return err
}

func TestWebviewOpen_AllowedAddresses(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{
		urls:  []string{"https://axonops.example.org:8443", "axonops-saas", "http://lab.example.org:9000"},
		ports: []int{3000},
	})
	for _, in := range []string{
		"http://LAB.example.org:9000/x?a=1",
		"https://dash.axonops.cloud/org/cassandra/c1/deeplink/dashboard/cluster",
		"https://AXONOPS.example.org:8443/x?a=1",
		"http://localhost:3000",
		"http://127.0.0.1:3000/",
	} {
		r.win.opened = nil
		if err := r.open(t, in); err != nil {
			t.Errorf("%s refused: %v", in, err)
			continue
		}
		if len(r.win.opened) != 1 {
			t.Errorf("%s: opened %v", in, r.win.opened)
		}
		for _, c := range r.win.closers {
			c()
		}
		r.win.closers = nil
	}
}

func TestWebviewOpen_RefusedAddresses(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{urls: []string{"https://axonops.example.org"}, ports: []int{3000}})
	for _, in := range []string{
		"",
		"https://ai.axonops.cloud/chat", // the assistant that was shut down
		"http://dash.axonops.cloud/chat",
		"https://dash.axonops.cloud.evil.test/",
		"https://evil.test/https://dash.axonops.cloud/",
		"https://dash.axonops.cloud@evil.test/",
		"https://user:pw@dash.axonops.cloud/",
		"https://dash.axonops.cloud:8443/",
		"https://dash.axonops.cloud:/",
		"https://dash.axonops.cloud./",
		"https://dash.axonops.cloud\\@evil.test/",
		"https://dash.axonops.cloud/ with space",
		"https://dash.axonops.cloud/\nx",
		"https://dash.axonops.cloud\t/",
		"https://[::1]/",
		"https://xn--ai-axonops.cloud/",
		"https://dash.axonops.clouḋ/",
		"https://example.com/",
		"https://axonops.example.org:444/",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/html,<script>1</script>",
		"ftp://dash.axonops.cloud/",
		"wails://localhost/renderer/views/index.html",
		"//dash.axonops.cloud/",
		"dash.axonops.cloud",
		"http://localhost:3001/",
		"http://localhost/",
		"http://localhost:0/",
		"http://localhost:03000/",
		"http://localhost:99999/",
		"http://127.0.0.2:3000/",
		"http://[::1]:3000/",
		"http://localhost.evil.test:3000/",
		"http://localhost@evil.test:3000/",
		"http://evil.test:3000/",
		"https://localhost:3000/",
		"http://0.0.0.0:3000/",
		"http://2130706433:3000/",
	} {
		if err := r.open(t, in); !errors.Is(err, ErrWebviewURL) {
			t.Errorf("%q: got %v, want ErrWebviewURL", in, err)
		}
	}
	if len(r.win.opened) != 0 {
		t.Fatalf("a refused address opened %v", r.win.opened)
	}
}

func TestWebviewOpen_RefusalDoesNotEchoTheAddress(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{})
	err := r.open(t, "https://secret-host.evil.test/token=abc")
	if err == nil || strings.Contains(err.Error(), "secret-host") || strings.Contains(err.Error(), "token") {
		t.Fatalf("error %v", err)
	}
}

func TestWebviewOpen_SavedAddressesThatAreNotWebAddressesAreIgnored(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{urls: []string{
		"http://plain.example.org", "https://user:pw@userinfo.example.org", "https://ok.example.org", "javascript:1", "", "https://bad host.example.org",
		"ftp://ftp.example.org", "http://user@userinfo.example.org", "http://[::1]:9000",
	}})
	for _, in := range []string{"https://ok.example.org/", "http://plain.example.org/"} {
		if err := r.open(t, in); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
	}
	for _, in := range []string{
		"https://plain.example.org/", "http://ok.example.org/", "http://plain.example.org:8080/", "https://userinfo.example.org/",
		"http://userinfo.example.org/", "ftp://ftp.example.org/", "http://[::1]:9000/",
	} {
		if err := r.open(t, in); !errors.Is(err, ErrWebviewURL) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestWebviewOpen_HTTPOriginsNeverReachTheBuiltInOnes(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{urls: []string{"http://dash.axonops.cloud"}})
	for _, in := range []string{"http://dash.axonops.cloud/chat", "http://dash.axonops.cloud/"} {
		if err := r.open(t, in); err != nil {
			continue
		}
		t.Errorf("%s was opened", in)
	}
}

func TestWebviewOpen_OnlyTheMainWindowMayAsk(t *testing.T) {
	for _, w := range []string{WindowIntro, "", WebviewWindowPrefix + "1", "other"} {
		r := newWebviewRig(t, w, fakeSources{})
		if err := r.open(t, "https://dash.axonops.cloud/chat"); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("window %q: %v", w, err)
		}
		if len(r.win.opened) != 0 {
			t.Errorf("window %q opened %v", w, r.win.opened)
		}
	}
}

func TestWebviewOpen_StrictPayload(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{})
	for _, body := range []string{`{"url":"https://dash.axonops.cloud/","title":"x"}`, `{"url":5}`, `"https://dash.axonops.cloud/"`, `{}`} {
		r.now = r.now.Add(time.Second)
		if _, err := invoke(t, r.svc, WebviewOpen, body); err == nil {
			t.Errorf("%s accepted", body)
		}
	}
	r.now = r.now.Add(time.Second)
	big := `{"url":"https://dash.axonops.cloud/` + strings.Repeat("a", webviewMaxPayload) + `"}`
	if _, err := invoke(t, r.svc, WebviewOpen, big); !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("large payload: %v", err)
	}
}

func TestWebviewOpen_RateLimitAndWindowCap(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{})
	// Too fast: no time passes between the two.
	if _, err := invoke(t, r.svc, WebviewOpen, `{"url":"https://dash.axonops.cloud/"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, r.svc, WebviewOpen, `{"url":"https://dash.axonops.cloud/"}`); !errors.Is(err, ErrWebviewBusy) {
		t.Fatalf("fast second open: %v", err)
	}
	for i := 1; i < webviewMaxWindows; i++ {
		if err := r.open(t, "https://dash.axonops.cloud/"); err != nil {
			t.Fatalf("window %d: %v", i+1, err)
		}
	}
	if err := r.open(t, "https://dash.axonops.cloud/"); !errors.Is(err, ErrWebviewBusy) {
		t.Fatalf("fifth window: %v", err)
	}
	r.win.closers[0]()
	if err := r.open(t, "https://dash.axonops.cloud/"); err != nil {
		t.Fatalf("after a window closed: %v", err)
	}
}

func TestWebviewOpen_FailureFreesTheSlotAndHidesTheCause(t *testing.T) {
	r := newWebviewRig(t, WindowMain, fakeSources{})
	r.win.failWith = errors.New("gtk: /home/me/.config/secret")
	for i := 0; i < webviewMaxWindows+1; i++ {
		err := r.open(t, "https://dash.axonops.cloud/")
		if !errors.Is(err, ErrWebviewFailed) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	r.win.failWith = nil
	if err := r.open(t, "https://dash.axonops.cloud/"); err != nil {
		t.Fatal(err)
	}
}

func TestWebviewOpen_WithoutAWindowMaker(t *testing.T) {
	d := &Deps{WebviewSources: fakeSources{}}
	svc := serviceOf(t, WindowMain, webviewGroup(d))
	if _, err := invoke(t, svc, WebviewOpen, `{"url":"https://dash.axonops.cloud/"}`); !errors.Is(err, ErrWebviewFailed) {
		t.Fatal(err)
	}
}

func TestWebviewWindows_NoChannelIsOpenToThem(t *testing.T) {
	entries := []Entry{}
	for _, name := range groupNames() {
		groupsMu.Lock()
		g := groups[name]
		groupsMu.Unlock()
		entries = append(entries, g(&Deps{})...)
	}
	reg, err := NewRegistryFrom(entries...)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(reg, WithWindowResolver(func(context.Context) string { return WebviewWindowPrefix + "7" }))
	for _, s := range reg.Specs() {
		var err error
		if s.Kind == KindInvoke {
			_, err = svc.Invoke(context.Background(), s.Channel, []byte("null"))
		} else {
			_, err = svc.Send(context.Background(), s.Channel, []byte("null"))
		}
		if !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s from a web window: %v", s.Channel, err)
		}
	}
}

func TestFrameOrigins_AreExact(t *testing.T) {
	a := allowedFrom(context.Background(), fakeSources{
		urls:  []string{"https://axonops.example.org:8443", "https://axonops.example.org:8443", "http://plain.test", "http://localhost:3000", "axonops-saas"},
		ports: []int{3000, 3000, 0, 70000, 3001},
	})
	got := a.FrameOrigins()
	want := []string{
		"http://127.0.0.1:3000", "http://127.0.0.1:3001", "http://localhost:3000", "http://localhost:3001", "http://plain.test",
		"https://axonops.example.org:8443", DashOrigin,
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	for _, o := range got {
		if strings.Contains(o, "*") || strings.ContainsAny(o, " ;,'\"") {
			t.Errorf("origin %q is not a plain origin", o)
		}
	}
}

func TestFrameOrigins_NothingSavedLeavesTheSaaSOrigin(t *testing.T) {
	got := allowedFrom(context.Background(), nil).FrameOrigins()
	if !slices.Equal(got, []string{DashOrigin}) {
		t.Fatalf("got %v", got)
	}
}

// The built-in origin is the one the renderer's constants name.
func TestWebviewOrigin_MatchesTheConstsFile(t *testing.T) {
	b, err := os.ReadFile("../../custom_modules/main/consts.js")
	if err != nil {
		t.Skip("renderer sources not present")
	}
	text := string(b)
	for name, want := range map[string]string{"DefaultURL": DashOrigin} {
		m := regexp.MustCompile(name + "\\s*:\\s*[`'\"](https://[^/`'\"]+)").FindStringSubmatch(text)
		if m == nil || m[1] != want {
			t.Errorf("%s: consts.js has %v, Go has %s", name, m, want)
		}
	}
}

func TestParseWebURL_ReturnsTheCheckedForm(t *testing.T) {
	a := WebviewAllowed{Origins: []string{DashOrigin}}
	got, err := a.Check("HTTPS://DASH.Axonops.Cloud:443/chat?a=b#c")
	if err != nil || got != "https://dash.axonops.cloud:443/chat?a=b#c" {
		t.Fatalf("%q %v", got, err)
	}
}

// clusterDeps is a Deps over real local cluster files: the saved list and, by
// folder, the compose files.
func clusterDeps(t *testing.T, list string, compose map[string]string) *Deps {
	t.Helper()
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("localclusters.json", list)
	for folder, text := range compose {
		write(folder+"/docker-compose.yml", text)
	}
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootLocalClusters, Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	return &Deps{Webviews: &recWindows{}, Docker: docker.NewService(docker.NewManager(mgr))}
}

func TestWebviewAllowed_ClusterPortsComeFromTheComposeFile(t *testing.T) {
	const dash = "services:\n  axon-dash:\n    ports:\n      - '33787:3000'\n"
	tests := []struct {
		name    string
		list    string
		compose map[string]string
		want    []int
	}{
		{
			name:    "the saved port is stale",
			list:    `[{"folder":"07a18","axonops":true,"nodes":1,"ports":{"axonops":53971,"cassandra":53972}}]`,
			compose: map[string]string{"07a18": dash},
			want:    []int{33787},
		},
		{
			name: "a cluster without a compose file does not hide the others",
			list: `[{"folder":"b22b1","ports":{"axonops":41000,"cassandra":41001}},` +
				`{"folder":"07a18","ports":{"axonops":53971,"cassandra":53972}}]`,
			compose: map[string]string{"07a18": dash},
			want:    []int{33787},
		},
		{
			name:    "the port is published on one address",
			list:    `[{"folder":"07a18","ports":{"axonops":53971,"cassandra":53972}}]`,
			compose: map[string]string{"07a18": strings.Replace(dash, "33787:", "127.0.0.1:33787:", 1)},
			want:    []int{33787},
		},
		{
			name:    "a compose file without the dashboard",
			list:    `[{"folder":"07a18","ports":{"axonops":53971,"cassandra":53972}}]`,
			compose: map[string]string{"07a18": "services:\n  cassandra-0:\n    ports:\n      - '53972:53972'\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := clusterDeps(t, tt.list, tt.compose)
			if got := d.WebviewAllowed(context.Background()).Ports; !slices.Equal(got, tt.want) {
				t.Errorf("ports = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWebviewFrameSources_UnreadableComposeFile(t *testing.T) {
	// A folder in the place of the first cluster's compose file.
	d := clusterDeps(t,
		`[{"folder":"b22b1","ports":{"axonops":41000}},{"folder":"07a18","ports":{"axonops":53971}}]`,
		map[string]string{
			"b22b1/docker-compose.yml": "",
			"07a18":                    "services:\n  axon-dash:\n    ports:\n      - '33787:3000'\n",
		})
	want := []string{"http://127.0.0.1:33787", "http://localhost:33787", DashOrigin}
	if got := d.WebviewFrameSources(context.Background()); !slices.Equal(got, want) {
		t.Errorf("frame sources = %v, want %v", got, want)
	}
}
