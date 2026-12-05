package transform

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/crypto/cryptotest"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

type goldenCase struct {
	Old  string       `json:"old"`
	New  string       `json:"new"`
	Want []Difference `json:"want"`
}

// The golden file is produced by testdata/diff_gen.js: the Electron handler
// run with the real npm diff 5.2.x.
func TestDetectDifferences_MatchesElectronGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/diff_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []goldenCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 30 {
		t.Fatalf("only %d golden cases", len(cases))
	}
	m := NewManager()
	for _, c := range cases {
		got, err := m.DetectDifferences(context.Background(), c.Old, c.New)
		if err != nil {
			t.Fatalf("%q -> %q: %v", c.Old, c.New, err)
		}
		if got == nil {
			t.Fatalf("%q -> %q: nil result", c.Old, c.New)
		}
		if len(c.Want) == 0 && len(got) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.Want) {
			t.Errorf("%q -> %q:\n got  %+v\n want %+v", c.Old, c.New, got, c.Want)
		}
	}
}

func TestDetectDifferences_JSONShapeIsAnEmptyArray(t *testing.T) {
	got, err := NewService(NewManager()).DetectDifferences(context.Background(), "a", "a")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if string(b) != "[]" {
		t.Fatalf("json = %s", b)
	}
}

func TestDetectDifferences_Limits(t *testing.T) {
	m := NewManager(WithLimits(Limits{MaxTextBytes: 10, MaxLines: 3}))
	ctx := context.Background()
	for name, c := range map[string][2]string{
		"old bytes": {strings.Repeat("a", 11), ""},
		"new bytes": {"", strings.Repeat("a", 11)},
		"old lines": {"a\nb\nc\nd", ""},
		"new lines": {"", "a\nb\nc\nd"},
	} {
		if _, err := m.DetectDifferences(ctx, c[0], c[1]); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := m.DetectDifferences(ctx, "a\nb\nc", "a\nb\nc"); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
}

// gate is a GrantReader whose calls wait for release, ignoring ctx unless
// honour is set.
type gate struct {
	started chan struct{}
	release chan struct{}
	honour  bool
	calls   atomic.Int32
	limit   atomic.Int64
	data    []byte
	err     error
}

func newGate(honour bool) *gate {
	return &gate{started: make(chan struct{}, 16), release: make(chan struct{}), honour: honour}
}

func (g *gate) ReadGrantLimit(ctx context.Context, token string, limit int64) ([]byte, error) {
	g.limit.Store(limit)
	g.calls.Add(1)
	g.started <- struct{}{}
	if g.honour {
		select {
		case <-g.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		<-g.release
	}
	if int64(len(g.data)) > limit {
		return nil, files.ErrTooLarge
	}
	return g.data, g.err
}

func TestRun_SlotsAreBoundedAndWaitingHonoursContext(t *testing.T) {
	g := newGate(true)
	m := NewManager(WithGrants(g), WithLimits(Limits{MaxConcurrent: 1}))
	t.Cleanup(m.Shutdown)

	first := make(chan error, 1)
	go func() { _, err := m.ReadBlobHex(context.Background(), "t1", 0); first <- err }()
	<-g.started

	ctx, cancel := context.WithCancel(context.Background())
	second := make(chan error, 1)
	go func() { _, err := m.ReadBlobHex(ctx, "t2", 0); second <- err }()
	cancel()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting call: %v", err)
	}
	if n := g.calls.Load(); n != 1 {
		t.Fatalf("worker calls = %d, want 1", n)
	}
	close(g.release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestRun_AbandonedWorkerKeepsItsSlot(t *testing.T) {
	g := newGate(false) // ignores ctx, like a stuck dependency
	m := NewManager(WithGrants(g), WithLimits(Limits{MaxConcurrent: 1}))

	ctx1, cancel1 := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := m.ReadBlobHex(ctx1, "t1", 0); first <- err }()
	<-g.started
	cancel1()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("abandoned call: %v", err)
	}

	// The worker still runs, so no slot is free: a second call cannot start.
	ctx2, cancel2 := context.WithCancel(context.Background())
	second := make(chan error, 1)
	go func() { _, err := m.ReadBlobHex(ctx2, "t2", 0); second <- err }()
	cancel2()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Fatalf("second call: %v", err)
	}
	if n := g.calls.Load(); n != 1 {
		t.Fatalf("worker calls = %d, want 1", n)
	}

	close(g.release)
	m.Shutdown() // waits for the abandoned worker to end
	if _, err := m.ReadBlobHex(context.Background(), "t3", 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("after shutdown: %v", err)
	}
}

func TestRun_TimeoutIsASentinel(t *testing.T) {
	g := newGate(true)
	m := NewManager(WithGrants(g), WithLimits(Limits{Timeout: time.Millisecond}))
	t.Cleanup(m.Shutdown)
	if _, err := m.ReadBlobHex(context.Background(), "t", 0); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestRun_ShutdownCancelsRunningWork(t *testing.T) {
	g := newGate(true)
	m := NewManager(WithGrants(g))
	done := make(chan error, 1)
	go func() { _, err := m.ReadBlobHex(context.Background(), "t", 0); done <- err }()
	<-g.started
	m.Shutdown()
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	m.Shutdown() // idempotent
}

func TestRun_CancelledContextNeverStartsWork(t *testing.T) {
	g := newGate(true)
	m := NewManager(WithGrants(g))
	t.Cleanup(m.Shutdown)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.ReadBlobHex(ctx, "t", 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if g.calls.Load() != 0 {
		t.Fatal("worker started")
	}
}

func TestRun_ManyConcurrentCalls(t *testing.T) {
	m := NewManager(WithLimits(Limits{MaxConcurrent: 2}))
	t.Cleanup(m.Shutdown)
	errs := make(chan error, 50)
	for i := 0; i < 50; i++ {
		go func() {
			_, err := m.DetectDifferences(context.Background(), "a\nb", "a\nc\nd")
			errs <- err
		}()
	}
	for i := 0; i < 50; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadBlobHex(t *testing.T) {
	ctx := context.Background()
	g := newGate(true)
	close(g.release)
	m := NewManager(WithGrants(g), WithLimits(Limits{MaxBlobBytes: 4}))
	t.Cleanup(m.Shutdown)

	g.data = []byte{0x00, 0xAB, 0xff}
	if got, err := m.ReadBlobHex(ctx, "t", 0); err != nil || got != "0x00abff" {
		t.Fatalf("got %q, %v", got, err)
	}
	g.data = nil
	if got, err := m.ReadBlobHex(ctx, "t", 0); err != nil || got != "0x" {
		t.Fatalf("empty file: %q, %v", got, err)
	}
	g.data = []byte{1, 2, 3, 4, 5}
	if _, err := m.ReadBlobHex(ctx, "t", 0); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over cap: %v", err)
	}
	if got := g.limit.Load(); got != 4 {
		t.Fatalf("limit asked of the reader = %d, want the manager's 4", got)
	}
	g.data = []byte{1, 2, 3}
	if _, err := m.ReadBlobHex(ctx, "t", 2); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the caller's limit: %v", err)
	}
	if got := g.limit.Load(); got != 2 {
		t.Fatalf("limit asked of the reader = %d, want the caller's 2", got)
	}
	if _, err := m.ReadBlobHex(ctx, "t", 9); err != nil || g.limit.Load() != 4 {
		t.Fatalf("a caller limit above the cap raised it: %d, %v", g.limit.Load(), err)
	}
	if _, err := m.ReadBlobHex(ctx, "", 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty grant: %v", err)
	}
	if _, err := NewManager().ReadBlobHex(ctx, "t", 0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no reader: %v", err)
	}
}

func newFiles(t *testing.T) (*files.Manager, string, string) {
	t.Helper()
	tmp, data := t.TempDir(), filepath.Join(t.TempDir(), "internal_data")
	fm, err := files.NewManager([]files.RootSpec{
		{Name: files.RootTemp, Dir: tmp},
		{Name: files.RootInternalData, Dir: data, Suffixes: []string{".blob"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return fm, tmp, data
}

var previewName = regexp.MustCompile(`^preview_item_[0-9a-f]{16}\.png$`)

func TestWriteBlobPreview(t *testing.T) {
	fm, tmp, _ := newFiles(t)
	m := NewManager(WithFiles(fm), WithLimits(Limits{MaxBlobBytes: 8}))
	t.Cleanup(m.Shutdown)
	ctx := context.Background()

	for _, in := range []string{"89504e47", "0x89504E47", "0X89504e47"} {
		f, err := m.WriteBlobPreview(ctx, in, "PNG")
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if f.Root != files.RootTemp || !previewName.MatchString(f.Name) {
			t.Fatalf("file = %+v", f)
		}
		b, err := os.ReadFile(filepath.Join(tmp, f.Name))
		if err != nil || string(b) != "\x89PNG" {
			t.Fatalf("content %q, %v", b, err)
		}
	}
	f1, _ := m.WriteBlobPreview(ctx, "00", "png")
	f2, _ := m.WriteBlobPreview(ctx, "00", "png")
	if f1.Name == f2.Name {
		t.Fatal("two previews share a name")
	}

	bad := map[string]struct {
		hex, typ string
		want     error
	}{
		"empty":         {"", "png", ErrInvalidInput},
		"prefix only":   {"0x", "png", ErrInvalidInput},
		"double prefix": {"0x0Xab", "png", ErrInvalidInput},
		"repeat prefix": {"0x0xab", "png", ErrInvalidInput},
		"odd":           {"abc", "png", ErrInvalidInput},
		"not hex":       {"zz", "png", ErrInvalidInput},
		"half bad pair": {"1g", "png", ErrInvalidInput},
		"space":         {"ab cd", "png", ErrInvalidInput},
		"too long":      {strings.Repeat("ab", 9), "png", ErrTooLarge},
		"empty type":    {"ab", "", ErrInvalidInput},
		"path type":     {"ab", "../../x", ErrInvalidInput},
		"dotted type":   {"ab", "png.exe", ErrInvalidInput},
		"script type":   {"ab", "sh", ErrInvalidInput},
		"exe type":      {"ab", "exe", ErrInvalidInput},
	}
	names := make([]string, 0, len(bad))
	for n := range bad {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := bad[n]
		if _, err := m.WriteBlobPreview(ctx, c.hex, c.typ); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", n, err, c.want)
		}
	}
	if _, err := NewManager().WriteBlobPreview(ctx, "ab", "png"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no files: %v", err)
	}
	if _, err := NewManager(WithFiles(fm), WithRandom(func([]byte) error { return errors.New("x") })).WriteBlobPreview(ctx, "ab", "png"); !errors.Is(err, ErrIO) {
		t.Fatalf("random failure: %v", err)
	}
}

func newSealer(t *testing.T) *crypto.Manager {
	t.Helper()
	return crypto.NewManager(cryptotest.NewMemoryKeyStore(), nil, crypto.WithKeyBits(1024))
}

func TestMetadata_RoundTripThroughTheSandboxedFile(t *testing.T) {
	fm, _, data := newFiles(t)
	m := NewManager(WithFiles(fm), WithSealer(newSealer(t)))
	t.Cleanup(m.Shutdown)
	ctx := context.Background()

	const text = `{"snippets":[{"name":"secret-token-123"}]}`
	if err := m.SaveMetadata(ctx, "metadata_abc-1", text); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(data, "metadata_abc-1.blob"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-token") || len(raw) == 0 {
		t.Fatalf("blob file is not encrypted: %q", raw)
	}
	got, err := m.LoadMetadata(ctx, "metadata_abc-1")
	if err != nil || got != text {
		t.Fatalf("got %q, %v", got, err)
	}
	if err := m.SaveMetadata(ctx, "metadata_abc-1", "second"); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.LoadMetadata(ctx, "metadata_abc-1"); got != "second" {
		t.Fatalf("replaced: %q", got)
	}
}

func TestMetadata_BadNamesAndBadBlobs(t *testing.T) {
	fm, _, data := newFiles(t)
	m := NewManager(WithFiles(fm), WithSealer(newSealer(t)))
	t.Cleanup(m.Shutdown)
	ctx := context.Background()
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, n := range []string{"", "../x", "a/b", `a\b`, "a.b", "a b", "x.blob", strings.Repeat("a", 129),
		"CON", "con", "Prn", "AUX", "nul", "COM1", "com9", "LPT1", "lpt9"} {
		if err := m.SaveMetadata(ctx, n, "t"); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("save %q: %v", n, err)
		}
		if _, err := m.LoadMetadata(ctx, n); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("load %q: %v", n, err)
		}
	}
	if _, err := m.LoadMetadata(ctx, "missing"); !errors.Is(public(err), ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	for name, content := range map[string]string{
		"notbase64": "***not base64***",
		"notgzip":   "aGVsbG8=",
		"empty":     "",
	} {
		if err := os.WriteFile(filepath.Join(data, name+".blob"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.LoadMetadata(ctx, name); !errors.Is(public(err), ErrCrypto) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	big := strings.Repeat("A", 3<<20)
	if err := os.WriteFile(filepath.Join(data, "big.blob"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadMetadata(ctx, "big"); !errors.Is(public(err), ErrTooLarge) {
		t.Errorf("oversized blob: %v", err)
	}
	if err := NewManager().SaveMetadata(ctx, "n", "t"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no deps: %v", err)
	}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	ctxT := reflect.TypeOf((*context.Context)(nil)).Elem()
	errT := reflect.TypeOf((*error)(nil)).Elem()
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		got = append(got, m.Name)
		if m.Type.NumIn() < 2 || m.Type.In(1) != ctxT {
			t.Errorf("%s: context is not the first parameter", m.Name)
		}
		if m.Type.Out(m.Type.NumOut()-1) != errT {
			t.Errorf("%s: error is not the last result", m.Name)
		}
	}
	sort.Strings(got)
	want := []string{"DetectDifferences", "LoadMetadata", "ReadBlobHex", "SaveMetadata", "WriteBlobPreview"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bound methods = %v, want %v", got, want)
	}
	for i := 0; i < reflect.TypeOf(Service{}).NumField(); i++ {
		if reflect.TypeOf(Service{}).Field(i).Anonymous {
			t.Fatal("Service embeds a type")
		}
	}
}

func TestService_ErrorsAreBareSentinels(t *testing.T) {
	g := newGate(true)
	close(g.release)
	g.err = errors.New("open /home/testuser/private/key.pem: token=sekrit")
	s := NewService(NewManager(WithGrants(g)))
	_, err := s.ReadBlobHex(context.Background(), "t", 0)
	if err != ErrIO {
		t.Fatalf("err = %v", err)
	}
	g.err = files.ErrGrant
	if _, err := s.ReadBlobHex(context.Background(), "t", 0); err != ErrGrant {
		t.Fatalf("err = %v", err)
	}
	g.err = files.ErrNotFound
	if _, err := s.ReadBlobHex(context.Background(), "t", 0); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	for _, e := range sentinels {
		if strings.Contains(e.Error(), "sekrit") || strings.Contains(e.Error(), "private") {
			t.Errorf("%v carries content", e)
		}
	}

}

func TestWriteBlobPreview_PerRunCaps(t *testing.T) {
	ctx := context.Background()
	t.Run("file count", func(t *testing.T) {
		fm, tmp, _ := newFiles(t)
		m := NewManager(WithFiles(fm), WithLimits(Limits{MaxPreviewFiles: 2}))
		t.Cleanup(m.Shutdown)
		for i := 0; i < 2; i++ {
			if _, err := m.WriteBlobPreview(ctx, "00", "png"); err != nil {
				t.Fatalf("preview %d: %v", i, err)
			}
		}
		if _, err := m.WriteBlobPreview(ctx, "00", "png"); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("third: %v", err)
		}
		if e, _ := os.ReadDir(tmp); len(e) != 2 {
			t.Fatalf("%d files written", len(e))
		}
	})
	t.Run("total bytes", func(t *testing.T) {
		fm, _, _ := newFiles(t)
		m := NewManager(WithFiles(fm), WithLimits(Limits{MaxPreviewBytes: 4}))
		t.Cleanup(m.Shutdown)
		if _, err := m.WriteBlobPreview(ctx, "00000000", "png"); err != nil {
			t.Fatal(err)
		}
		if _, err := m.WriteBlobPreview(ctx, "00", "png"); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("over bytes: %v", err)
		}
	})
	t.Run("refused preview is not counted", func(t *testing.T) {
		fm, _, _ := newFiles(t)
		m := NewManager(WithFiles(fm), WithLimits(Limits{MaxPreviewFiles: 1, MaxPreviewBytes: 2}))
		t.Cleanup(m.Shutdown)
		if _, err := m.WriteBlobPreview(ctx, "000000", "png"); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("big: %v", err)
		}
		if _, err := m.WriteBlobPreview(ctx, "0000", "png"); err != nil {
			t.Fatalf("after refusal: %v", err)
		}
	})
	t.Run("concurrent", func(t *testing.T) {
		fm, tmp, _ := newFiles(t)
		m := NewManager(WithFiles(fm), WithLimits(Limits{MaxPreviewFiles: 5, MaxConcurrent: 8}))
		t.Cleanup(m.Shutdown)
		var wg sync.WaitGroup
		var ok atomic.Int32
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := m.WriteBlobPreview(ctx, "00", "png"); err == nil {
					ok.Add(1)
				}
			}()
		}
		wg.Wait()
		if e, _ := os.ReadDir(tmp); ok.Load() != 5 || len(e) != 5 {
			t.Fatalf("ok=%d files=%d", ok.Load(), len(e))
		}
	})
}
