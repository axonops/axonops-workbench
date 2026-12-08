package ipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/transform"
)

type recLauncher struct {
	mu   sync.Mutex
	got  []string
	fail error
}

func (r *recLauncher) Launch(_ context.Context, target string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, target)
	return r.fail
}

type tmpRoots struct{ dir string }

func (t tmpRoots) RootDir(name string) (string, bool) { return t.dir, name == files.RootTemp }
func (tmpRoots) RestoreRoot(string, string) error     { return nil }
func (tmpRoots) RemoveRoot(string) error              { return nil }

type fakePreviews struct {
	dir  string
	next string
	err  error
}

func (f *fakePreviews) WriteBlobPreview(_ context.Context, hexText, fileType string) (transform.TempFile, error) {
	if f.err != nil {
		return transform.TempFile{}, f.err
	}
	name := "preview_item_" + f.next + "." + fileType
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(hexText), 0o600); err != nil {
		return transform.TempFile{}, err
	}
	return transform.TempFile{Root: files.RootTemp, Name: name}, nil
}

type openRig struct {
	svc  *Service
	l    *recLauncher
	o    *opener
	dir  string
	prev *fakePreviews
	now  time.Time
}

func newOpenRig(t *testing.T, window string) *openRig {
	t.Helper()
	dir := t.TempDir()
	l := &recLauncher{}
	o := newOpener(l, tmpRoots{dir})
	r := &openRig{l: l, o: o, dir: dir, prev: &fakePreviews{dir: dir, next: "0123456789abcdef"}, now: time.Unix(1000, 0)}
	o.now = func() time.Time { return r.now }
	r.svc = serviceOf(t, window, openerEntries(o, r.prev))
	return r
}

func (r *openRig) tick() { r.now = r.now.Add(time.Second) }

func (r *openRig) open(t *testing.T, body string) error {
	t.Helper()
	r.tick()
	_, err := invoke(t, r.svc, ShellOpen, body)
	return err
}

func TestOpen_LinksOnlyHttpAndHttps(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	for in, want := range map[string]string{
		"https://axonops.com/docs?a=1#x": "https://axonops.com/docs?a=1#x",
		"http://localhost:3000/":         "http://localhost:3000/",
		"HTTPS://Example.com/a b":        "",
	} {
		err := r.open(t, `{"url":"`+in+`"}`)
		if want == "" {
			if !errors.Is(err, ErrOpenInvalid) {
				t.Errorf("%q: %v", in, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
	if len(r.l.got) != 2 || !slices.Contains(r.l.got, "https://axonops.com/docs?a=1#x") {
		t.Fatalf("launched %v", r.l.got)
	}
}

func TestOpen_RefusedTargets(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	for name, u := range map[string]string{
		"file":            "file:///etc/passwd",
		"javascript":      "javascript:alert(1)",
		"ftp":             "ftp://host/x",
		"custom handler":  "ms-msdt:/id",
		"path":            "/etc/passwd",
		"folder":          "/home/user",
		"relative":        "docs/readme.md",
		"userinfo":        "https://user:pw@host/",
		"user only":       "https://user@host/",
		"no host":         "https:///path",
		"opaque":          "https:example.com",
		"empty":           "",
		"leading space":   " https://a.com",
		"trailing space":  "https://a.com ",
		"newline":         "https://a.com/\\ncmd",
		"tab":             "https://a.com/\\tx",
		"backslash":       "https://a.com\\\\evil",
		"non ascii":       "https://exämple.com/",
		"option like":     "-https://a.com",
		"too long":        "https://a.com/" + strings.Repeat("a", maxOpenURL),
		"scheme only":     "https://",
		"unc":             "\\\\\\\\host\\\\share",
		"bad percent":     "https://a.com/%zz",
		"bad port":        "https://a.com:99999999999/",
		"control":         "https://a.com/\\u0001",
		"nul":             "https://a.com/\\u0000",
		"scheme variants": "hTTp+evil://a.com",
	} {
		if err := r.open(t, `{"url":"`+u+`"}`); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(r.l.got) != 0 {
		t.Fatalf("launched %v", r.l.got)
	}
}

func TestOpen_PayloadShapeIsStrict(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	for name, body := range map[string]string{
		"both":          `{"url":"https://a.com","preview":"preview_item_0123456789abcdef.png"}`,
		"neither":       `{}`,
		"extra field":   `{"url":"https://a.com","path":"/etc"}`,
		"path field":    `{"path":"/etc/passwd"}`,
		"not an object": `"https://a.com"`,
		"array":         `["https://a.com"]`,
	} {
		if err := r.open(t, body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(r.l.got) != 0 {
		t.Fatalf("launched %v", r.l.got)
	}
}

func TestOpen_OtherWindowsAreRefused(t *testing.T) {
	r := newOpenRig(t, WindowIntro)
	if err := r.open(t, `{"url":"https://a.com"}`); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("%v", err)
	}
	if len(r.l.got) != 0 {
		t.Fatal("launched")
	}
}

func (r *openRig) convert(t *testing.T, id, itemType string) map[string]any {
	t.Helper()
	reps, err := r.svc.Send(context.Background(), BlobConvertWrite, []byte(`{"requestID":"`+id+`","itemType":"`+itemType+`","blobHEXString":"0x00ff","randomID":"abc"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(reps) != 1 || reps[0].Channel != "blob:convert-write:result:"+id {
		t.Fatalf("%+v", reps)
	}
	return reps[0].Payload.(map[string]any)
}

func TestOpen_OnlyAPreviewThisRunWroteIsOpened(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	out := r.convert(t, "req1", "png")
	name, _ := out["itemTempFile"].(string)
	if name != "preview_item_0123456789abcdef.png" {
		t.Fatalf("%v", out)
	}
	if strings.Contains(name, "/") || strings.Contains(name, r.dir) {
		t.Fatalf("answer names a path: %q", name)
	}
	if err := r.open(t, `{"preview":"`+name+`"}`); err != nil {
		t.Fatal(err)
	}
	if len(r.l.got) != 1 || r.l.got[0] != filepath.Join(r.dir, name) {
		t.Fatalf("launched %v", r.l.got)
	}

	// A file of the right shape that nothing wrote through the channel.
	other := "preview_item_fedcba9876543210.png"
	if err := os.WriteFile(filepath.Join(r.dir, other), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"not written by the service": `{"preview":"` + other + `"}`,
		"path":                       `{"preview":"` + filepath.Join(r.dir, name) + `"}`,
		"relative":                   `{"preview":"./` + name + `"}`,
		"traversal":                  `{"preview":"../` + name + `"}`,
		"upper hex":                  `{"preview":"preview_item_0123456789ABCDEF.png"}`,
		"short id":                   `{"preview":"preview_item_0123.png"}`,
		"script type":                `{"preview":"preview_item_0123456789abcdef.sh"}`,
		"double type":                `{"preview":"preview_item_0123456789abcdef.png.sh"}`,
		"trailing dot":               `{"preview":"preview_item_0123456789abcdef.png."}`,
		"other name":                 `{"preview":"notes.txt"}`,
		"empty type":                 `{"preview":"preview_item_0123456789abcdef."}`,
	} {
		if err := r.open(t, body); !errors.Is(err, ErrOpenInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(r.l.got) != 1 {
		t.Fatalf("launched %v", r.l.got)
	}
}

func TestOpen_AnotherWindowsPreviewIsNotOpened(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	r.o.remember(WindowIntro, "preview_item_0123456789abcdef.png")
	if err := os.WriteFile(filepath.Join(r.dir, "preview_item_0123456789abcdef.png"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.open(t, `{"preview":"preview_item_0123456789abcdef.png"}`); !errors.Is(err, ErrOpenInvalid) {
		t.Fatalf("%v", err)
	}
}

func TestOpen_APreviewReplacedByALinkOrFolderIsNotOpened(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	name, _ := r.convert(t, "r1", "png")["itemTempFile"].(string)
	full := filepath.Join(r.dir, name)
	if err := os.Remove(full); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", full); err != nil {
		t.Skip("no symlinks")
	}
	if err := r.open(t, `{"preview":"`+name+`"}`); !errors.Is(err, ErrOpenInvalid) {
		t.Fatalf("link: %v", err)
	}
	_ = os.Remove(full)
	if err := os.Mkdir(full, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.open(t, `{"preview":"`+name+`"}`); !errors.Is(err, ErrOpenInvalid) {
		t.Fatalf("folder: %v", err)
	}
	_ = os.Remove(full)
	if err := r.open(t, `{"preview":"`+name+`"}`); !errors.Is(err, ErrOpenInvalid) {
		t.Fatalf("missing: %v", err)
	}
}

func TestOpen_ConvertWriteRefusesBadRequests(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	for name, body := range map[string]string{
		"bad id":      `{"requestID":"a b","itemType":"png","blobHEXString":"00"}`,
		"empty id":    `{"requestID":"","itemType":"png","blobHEXString":"00"}`,
		"long random": `{"requestID":"r","itemType":"png","blobHEXString":"00","randomID":"` + strings.Repeat("a", 65) + `"}`,
		"unknown":     `{"requestID":"r","itemType":"png","blobHEXString":"00","path":"/etc"}`,
	} {
		if _, err := r.svc.Send(context.Background(), BlobConvertWrite, []byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	r.prev.err = transform.ErrInvalidInput
	out := r.convert(t, "r2", "exe")
	if out["error"] != true || out["itemTempFile"] != nil {
		t.Fatalf("%v", out)
	}
}

func TestOpen_PacedAndBounded(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	if _, err := invoke(t, r.svc, ShellOpen, `{"url":"https://a.com"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, r.svc, ShellOpen, `{"url":"https://a.com"}`); !errors.Is(err, ErrOpenBusy) {
		t.Fatalf("second at once: %v", err)
	}
	r.now = r.now.Add(openMinInterval)
	if _, err := invoke(t, r.svc, ShellOpen, `{"url":"https://a.com"}`); err != nil {
		t.Fatalf("after the interval: %v", err)
	}
}

func TestOpen_LauncherFailureCarriesNothing(t *testing.T) {
	r := newOpenRig(t, WindowMain)
	r.l.fail = errors.New("exec: /usr/bin/xdg-open: boom secret-detail")
	err := r.open(t, `{"url":"https://a.com/x"}`)
	if !errors.Is(err, ErrOpenFailed) || strings.Contains(err.Error(), "secret-detail") || strings.Contains(err.Error(), "a.com") {
		t.Fatalf("%v", err)
	}
}

func TestOpenCommand_IsAnArgumentListPerPlatform(t *testing.T) {
	for goos, want := range map[string]string{
		"linux":   "xdg-open|https://a.com/",
		"darwin":  "open|https://a.com/",
		"windows": "rundll32|url.dll,FileProtocolHandler|https://a.com/",
		"freebsd": "xdg-open|https://a.com/",
	} {
		name, args := openCommand(goos, "https://a.com/")
		if got := strings.Join(append([]string{name}, args...), "|"); got != want {
			t.Errorf("%s: %s", goos, got)
		}
	}
}

func TestOpen_RememberedPreviewsAreBounded(t *testing.T) {
	o := newOpener(&recLauncher{}, nil)
	for i := 0; i < maxSeenPreviews+50; i++ {
		o.remember(WindowMain, "n"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+string(rune(i)))
	}
	if n := len(o.seen[WindowMain]); n > maxSeenPreviews {
		t.Fatalf("%d", n)
	}
}
