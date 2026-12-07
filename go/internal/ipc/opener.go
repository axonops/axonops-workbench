package ipc

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/transform"
)

// The Electron app handed any string to the "open" package, which runs the
// system's handler for it: a link, a folder or a file. Here the page may ask
// for exactly two things, and each is re-checked in Go: an http or https link,
// and a preview file the transform service wrote in this run, named by its
// bare file name. Folders have their own channel, shell:open-folder. The
// handler is started with an argument list, never through a shell.
const (
	ShellOpen         = "shell:open"
	BlobConvertWrite  = "blob:convert-write"
	maxOpenURL        = 2048
	openMinInterval   = 250 * time.Millisecond
	openMaxRunning    = 8
	openTimeout       = 10 * time.Second
	maxSeenPreviews   = 1024
	maxPreviewPayload = 2*transformMaxBlob + 4<<10
	transformMaxBlob  = 16 << 20
)

// Errors of the opener. They carry neither the link nor a path.
var (
	// ErrOpenInvalid is returned when the link or the file name is not one the
	// opener opens.
	ErrOpenInvalid = errors.New("ipc: nothing to open")
	// ErrOpenBusy is returned when opens come faster than the rate limit.
	ErrOpenBusy = errors.New("ipc: too many opens")
	// ErrOpenFailed is returned when the system handler could not be started.
	ErrOpenFailed = errors.New("ipc: could not open")
)

// Launcher starts the system's handler for a link or a file.
type Launcher interface {
	// Launch starts the handler for target, an http(s) URL or an absolute file
	// or folder path, and does not wait for it.
	Launch(ctx context.Context, target string) error
}

type openPayload struct {
	URL     string `json:"url,omitempty"`
	Preview string `json:"preview,omitempty"`
}

type blobWritePayload struct {
	RequestID string `json:"requestID"`
	ItemType  string `json:"itemType"`
	Hex       string `json:"blobHEXString"`
	RandomID  string `json:"randomID,omitempty"`
}

type previewWriter interface {
	WriteBlobPreview(ctx context.Context, hexText, fileType string) (transform.TempFile, error)
}

// opener holds the previews written by this run, per window, and the pace of
// the launches.
type opener struct {
	launcher Launcher
	roots    RootRegistry
	now      func() time.Time

	mu      sync.Mutex
	seen    map[string]map[string]struct{}
	last    time.Time
	running int
}

func newOpener(l Launcher, roots RootRegistry) *opener {
	return &opener{launcher: l, roots: roots, now: time.Now, seen: map[string]map[string]struct{}{}}
}

func (o *opener) remember(window, name string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	m := o.seen[window]
	if m == nil {
		m = map[string]struct{}{}
		o.seen[window] = m
	}
	if len(m) >= maxSeenPreviews {
		for k := range m {
			delete(m, k)
			break
		}
	}
	m[name] = struct{}{}
}

func (o *opener) knows(window, name string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.seen[window][name]
	return ok
}

// pace takes a launch slot or says why there is none.
func (o *opener) pace() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.now()
	if o.running >= openMaxRunning || (!o.last.IsZero() && now.Sub(o.last) < openMinInterval) {
		return ErrOpenBusy
	}
	o.last = now
	return nil
}

func (o *opener) open(ctx context.Context, window string, p openPayload) error {
	if o.launcher == nil {
		return ErrOpenFailed
	}
	var target string
	switch {
	case p.URL != "" && p.Preview == "":
		u, ok := cleanLink(p.URL)
		if !ok {
			return ErrOpenInvalid
		}
		target = u
	case p.Preview != "" && p.URL == "":
		t, err := o.previewPath(window, p.Preview)
		if err != nil {
			return err
		}
		target = t
	default:
		return ErrOpenInvalid
	}
	if err := o.pace(); err != nil {
		return err
	}
	return o.start(ctx, target)
}

func (o *opener) start(ctx context.Context, target string) error {
	if err := o.launcher.Launch(ctx, target); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return ErrOpenFailed
	}
	return nil
}

// previewPath resolves a preview file name: it has the shape the transform
// service gives, this window had it written in this run, and it is still a
// plain file (not a link) in the temp folder.
func (o *opener) previewPath(window, name string) (string, error) {
	if !transform.IsPreviewName(name) || !o.knows(window, name) || o.roots == nil {
		return "", ErrOpenInvalid
	}
	dir, ok := o.roots.RootDir(files.RootTemp)
	if !ok || !filepath.IsAbs(dir) {
		return "", ErrOpenInvalid
	}
	full := filepath.Join(dir, name)
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return "", ErrOpenInvalid
	}
	return full, nil
}

// cleanLink accepts an absolute http or https URL with a host, no user info
// and no characters a handler could take for something else. It returns the
// URL as Go writes it back, so the handler gets what was checked.
func cleanLink(raw string) (string, bool) {
	if raw == "" || len(raw) > maxOpenURL || !utf8.ValidString(raw) || strings.TrimSpace(raw) != raw {
		return "", false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '\\' || r > unicode.MaxASCII {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Host == "" || u.Hostname() == "" {
		return "", false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", false
		}
	}
	out := u.String()
	if len(out) > maxOpenURL {
		return "", false
	}
	if back, err := url.Parse(out); err != nil || back.Host != u.Host || back.User != nil {
		return "", false
	}
	return out, true
}

// openCommand is the handler's argument list for a platform. The target is
// always a URL that starts with http or an absolute path, so it cannot be read
// as an option.
func openCommand(goos, target string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{target}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", target}
	default:
		return "xdg-open", []string{target}
	}
}

// osLauncher starts the platform's handler without a shell and without
// waiting for it. The handler runs with no input and its output dropped.
type osLauncher struct{}

func (osLauncher) Launch(_ context.Context, target string) error {
	name, args := openCommand(runtime.GOOS, target)
	path, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (d *Deps) opener() *opener {
	d.openMu.Lock()
	defer d.openMu.Unlock()
	if d.openState == nil {
		l := d.Launcher
		if l == nil {
			l = osLauncher{}
		}
		d.openState = newOpener(l, d.Roots)
	}
	return d.openState
}

func init() { RegisterGroup("opener", openerGroup) }

func openerGroup(d *Deps) []Entry {
	var pw previewWriter
	if d.Transform != nil {
		pw = d.Transform
	}
	return openerEntries(d.opener(), pw)
}

func openerEntries(o *opener, pw previewWriter) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: ShellOpen, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: 4 << 10,
			Timeout: openTimeout, Targets: []string{"host:opener"},
			Note: "only an http or https link, or a preview file this run wrote; folders and other files are refused",
		}, func(ctx context.Context, c Call, p openPayload) (Result, error) {
			return Result{Value: true}, o.open(ctx, c.Window, p)
		}),
		Handle(Spec{
			Channel: BlobConvertWrite, Kind: KindSend, Windows: []string{WindowMain}, MaxPayload: maxPreviewPayload,
			Timeout: time.Minute, Targets: []string{"transform.Service.WriteBlobPreview"},
			Replies: []string{"blob:convert-write:result:*"},
			Note:    "the answer carries the preview's bare file name; shell:open takes that name",
		}, func(ctx context.Context, c Call, p blobWritePayload) (Result, error) {
			if !requestIDRe.MatchString(p.RequestID) || len(p.RandomID) > 64 {
				return Result{}, ErrBadPayload
			}
			reply := func(v any) Result {
				return Result{Replies: []Reply{{Channel: "blob:convert-write:result:" + p.RequestID, Payload: v}}}
			}
			if pw == nil {
				return reply(map[string]any{"error": true}), nil
			}
			f, err := pw.WriteBlobPreview(ctx, p.Hex, p.ItemType)
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return Result{}, cerr
				}
				return reply(map[string]any{"error": true}), nil
			}
			o.remember(c.Window, f.Name)
			return reply(map[string]any{"itemTempFile": f.Name}), nil
		}),
	}
}
