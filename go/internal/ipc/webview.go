package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/docker"
)

// Electron showed the AxonOps pages in <webview> tags: the AI assistant, the
// AxonOps dashboard tab of a connection, and the AxonOps UI of a local
// cluster. A Wails window has no such tag, so the page gets two things
// instead: sandboxed iframes for the dashboard and the local cluster, and this
// channel, which opens one of those pages in a window of its own. The window
// has no bound service and no IPC shim, and every channel refuses it (see
// WebviewWindowPrefix), so the remote page can call nothing in Go.
//
// The page sends an address; Go decides whether it may be shown. Only these
// are:
//
//   - https on the AI assistant's origin (AIOrigin);
//   - https on the AxonOps SaaS origin (DashOrigin) or on the origin of an
//     AxonOps server saved in a connection's AxonOps integration;
//   - http on the origin of an AxonOps server saved as http (a self-hosted
//     server may be plain http), and on that origin only: a server saved as
//     https is not shown over http, and the reverse;
//   - http on localhost or 127.0.0.1 at the AxonOps port of a saved local
//     cluster.
//
// An address with user information, another scheme, another port, control
// characters or a host that only looks like an allowed one is refused with ErrWebviewURL, which says nothing about the address.
const (
	WebviewOpen = "webview:open"

	// AIOrigin and DashOrigin are the origins custom_modules/main/consts.js
	// names (URLS.AIAssistantServer and AxonOpsIntegration.DefaultURL); a test
	// keeps the two lists equal.
	AIOrigin   = "https://ai.axonops.cloud"
	DashOrigin = "https://dash.axonops.cloud"

	// WebviewWindowPrefix starts the name of every window this channel opens.
	// The registry refuses every channel to such a window, including those
	// open to AnyWindow.
	WebviewWindowPrefix = "webview-"

	maxWebviewURL        = 2048
	webviewMaxPayload    = 4 << 10
	webviewMinInterval   = 500 * time.Millisecond
	webviewMaxWindows    = 4
	maxStoredAxonOpsURLs = 500
)

// Errors of the web window channel. None carries the address.
var (
	// ErrWebviewURL is returned for an address that may not be shown.
	ErrWebviewURL = errors.New("ipc: address not allowed in a web window")
	// ErrWebviewBusy is returned when windows are opened too fast or too many
	// are open.
	ErrWebviewBusy = errors.New("ipc: too many web windows")
	// ErrWebviewFailed is returned when the window could not be made.
	ErrWebviewFailed = errors.New("ipc: could not open the web window")
)

// WebviewWindows makes the windows. The address is already checked; the
// implementation shows it in a window that has no bound service, names the
// window with WebviewWindowPrefix and calls onClosed once when it is gone.
type WebviewWindows interface {
	OpenWebview(ctx context.Context, address string, onClosed func()) error
}

// WebviewSources are the places the allowed addresses come from besides the
// two built-in origins. Both read Go's own stores: the page cannot add to them
// in the same call.
type WebviewSources interface {
	// AxonOpsURLs are the server addresses saved in connections' AxonOps
	// integration (the value "axonops-saas" stands for DashOrigin).
	AxonOpsURLs(ctx context.Context) []string
	// LoopbackPorts are the AxonOps ports of the saved local clusters.
	LoopbackPorts(ctx context.Context) []int
}

// WebviewAllowed is what the page may show at one moment.
type WebviewAllowed struct {
	// Origins are "https://host[:port]", and "http://host[:port]" for a
	// server saved as http. The scheme is part of the origin.
	Origins []string
	// Ports are the loopback ports of local clusters.
	Ports []int
}

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// builtinOverHTTP reports whether o is the http form of a built-in origin.
func builtinOverHTTP(o string) bool {
	host := strings.TrimPrefix(o, "http://")
	return host != o && (AIOrigin == "https://"+host || DashOrigin == "https://"+host)
}

// webOrigin returns the origin of a stored server address, or false when it
// is not a plain http or https address with a DNS name or an IPv4 address.
func webOrigin(raw string) (string, bool) {
	u, ok := parseWebURL(raw)
	if !ok {
		return "", false
	}
	return originOf(u), true
}

// originOf is scheme://host[:port], lower case, with the default port left out.
func originOf(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

// parseWebURL accepts an absolute http or https address with a DNS or IPv4
// host and a valid port, no user information, and no character that a URL
// parser, a header or a policy could read as something else.
func parseWebURL(raw string) (*url.URL, bool) {
	if raw == "" || len(raw) > maxWebviewURL || !utf8.ValidString(raw) || strings.TrimSpace(raw) != raw {
		return nil, false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '\\' || r > unicode.MaxASCII {
			return nil, false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" || u.Hostname() == "" {
		return nil, false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, false
	}
	// Brackets mean an IPv6 literal; a host with a dot at either end or an
	// empty label is not a name.
	if strings.ContainsAny(u.Host, "[]@") || !hostRe.MatchString(strings.ToLower(u.Hostname())) {
		return nil, false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return nil, false
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	return u, true
}

func isLoopbackHost(h string) bool {
	h = strings.ToLower(h)
	return h == "localhost" || h == "127.0.0.1"
}

// Check says whether the page may show the address and returns it as Go
// writes it back, so the window gets what was checked.
func (a WebviewAllowed) Check(raw string) (string, error) {
	u, ok := parseWebURL(raw)
	if !ok {
		return "", ErrWebviewURL
	}
	u.Host = strings.ToLower(u.Host)
	o := originOf(u)
	for _, allowed := range a.Origins {
		if o == allowed {
			return u.String(), nil
		}
	}
	if u.Scheme == "http" {
		if !isLoopbackHost(u.Hostname()) {
			return "", ErrWebviewURL
		}
		port := 80
		if p := u.Port(); p != "" {
			port, _ = strconv.Atoi(p)
		}
		for _, allowed := range a.Ports {
			if port == allowed {
				return u.String(), nil
			}
		}
	}
	return "", ErrWebviewURL
}

// FrameOrigins are the origins a page of the app may frame: the origins that
// are not the AI assistant's (it is shown in a window only), http ones only
// for servers saved as http, and the exact loopback ports. They are what the
// Content-Security-Policy's frame-src lists, so each is one origin with no
// wildcard.
func (a WebviewAllowed) FrameOrigins() []string {
	seen := map[string]bool{}
	var out []string
	add := func(o string) {
		if !seen[o] {
			seen[o] = true
			out = append(out, o)
		}
	}
	for _, o := range a.Origins {
		if o != AIOrigin {
			add(o)
		}
	}
	for _, p := range a.Ports {
		add("http://localhost:" + strconv.Itoa(p))
		add("http://127.0.0.1:" + strconv.Itoa(p))
	}
	sort.Strings(out)
	return out
}

// allowedFrom builds the allowed set from the sources.
func allowedFrom(ctx context.Context, src WebviewSources) WebviewAllowed {
	seen := map[string]bool{AIOrigin: true, DashOrigin: true}
	a := WebviewAllowed{Origins: []string{AIOrigin, DashOrigin}}
	if src != nil {
		for _, raw := range src.AxonOpsURLs(ctx) {
			o := DashOrigin
			if raw != "axonops-saas" {
				var ok bool
				if o, ok = webOrigin(raw); !ok {
					continue
				}
				// The built-in hosts are only ever shown over https.
				if builtinOverHTTP(o) {
					continue
				}
			}
			if !seen[o] {
				seen[o] = true
				a.Origins = append(a.Origins, o)
			}
		}
		ports := map[int]bool{}
		for _, p := range src.LoopbackPorts(ctx) {
			if p >= 1 && p <= 65535 && !ports[p] {
				ports[p] = true
				a.Ports = append(a.Ports, p)
			}
		}
		sort.Ints(a.Ports)
	}
	return a
}

type webviewPayload struct {
	URL string `json:"url"`
}

// webviewState paces the opens and counts the windows that are open.
type webviewState struct {
	mu   sync.Mutex
	open int
	last time.Time
	now  func() time.Time
}

func (s *webviewState) take() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.open >= webviewMaxWindows || (!s.last.IsZero() && now.Sub(s.last) < webviewMinInterval) {
		return ErrWebviewBusy
	}
	s.last = now
	s.open++
	return nil
}

func (s *webviewState) release() {
	s.mu.Lock()
	if s.open > 0 {
		s.open--
	}
	s.mu.Unlock()
}

func (d *Deps) webview() *webviewState {
	d.webviewMu.Lock()
	defer d.webviewMu.Unlock()
	if d.webviewState == nil {
		d.webviewState = &webviewState{now: time.Now}
	}
	return d.webviewState
}

// WebviewAllowed is what a page may show now, read from the stores. It is
// what the Content-Security-Policy of the main page is made from.
func (d *Deps) WebviewAllowed(ctx context.Context) WebviewAllowed {
	return allowedFrom(ctx, d.webviewSources())
}

// WebviewFrameSources are the origins for frame-src.
func (d *Deps) WebviewFrameSources(ctx context.Context) []string {
	return d.WebviewAllowed(ctx).FrameOrigins()
}

func (d *Deps) webviewSources() WebviewSources {
	if d.WebviewSources != nil {
		return d.WebviewSources
	}
	return storeSources{d: d}
}

// storeSources reads the saved connections and local clusters.
type storeSources struct{ d *Deps }

func (s storeSources) LoopbackPorts(ctx context.Context) []int {
	if s.d.Docker == nil {
		return nil
	}
	projects, err := s.d.Docker.Projects(ctx)
	if err != nil {
		return nil
	}
	return axonOpsPorts(projects)
}

func axonOpsPorts(projects []docker.Project) []int {
	var ports []int
	for _, p := range projects {
		if p.Ports.AxonOps > 0 {
			ports = append(ports, p.Ports.AxonOps)
		}
	}
	return ports
}

func (s storeSources) AxonOpsURLs(ctx context.Context) []string {
	if s.d.Files == nil {
		return nil
	}
	cs := &connectionStore{fs: s.d.Files, ws: newWorkspaceStore(s.d.Files, s.d.Roots)}
	return cs.axonOpsURLs(ctx)
}

// axonOpsURLs lists the AxonOps server addresses saved in connections. It
// only reads: nothing is reconciled or rewritten.
func (s *connectionStore) axonOpsURLs(ctx context.Context) []string {
	dataMu.Lock()
	defer dataMu.Unlock()
	spaces, err := s.ws.load(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, w := range spaces {
		loc, err := w.locate()
		if err != nil {
			continue
		}
		list, err := s.loadEntries(ctx, loc)
		if err != nil {
			continue
		}
		for _, e := range list {
			if len(out) >= maxStoredAxonOpsURLs {
				return out
			}
			folder := e.str("folder")
			if checkConnFolder(folder) != nil {
				continue
			}
			info, err := s.readObject(ctx, loc.sub(folder), connInfoFile)
			if err != nil {
				continue
			}
			var ax axonOpsInfo
			if raw, ok := info["axonOpsIntegration"]; ok && json.Unmarshal(raw, &ax) == nil && ax.URL != "" {
				out = append(out, ax.URL)
			}
		}
	}
	return out
}

func init() { RegisterGroup("webview", webviewGroup) }

func webviewGroup(d *Deps) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: WebviewOpen, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: webviewMaxPayload,
			Targets: []string{HostTarget + "webview"},
			Note: "opens an address in a window of its own that has no IPC; allowed: the AI assistant's origin, the AxonOps SaaS " +
				"origin, servers saved in a connection's AxonOps integration (http only on the origin saved as http), and the AxonOps port of a saved local cluster on " +
				"localhost; at most 4 windows, one per 500 ms",
		}, func(ctx context.Context, _ Call, p webviewPayload) (Result, error) {
			if d.Webviews == nil {
				return Result{}, ErrWebviewFailed
			}
			address, err := d.WebviewAllowed(ctx).Check(p.URL)
			if err != nil {
				return Result{}, err
			}
			st := d.webview()
			if err := st.take(); err != nil {
				return Result{}, err
			}
			if err := d.Webviews.OpenWebview(ctx, address, st.release); err != nil {
				st.release()
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return Result{}, err
				}
				return Result{}, ErrWebviewFailed
			}
			return Result{Value: true}, nil
		}),
	}
}
