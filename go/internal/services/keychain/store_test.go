package keychain

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
)

// fakeBackend is an in-memory backend that can hold keytar-shaped raw values.
type fakeBackend struct {
	entries map[[2]string]string
	err     error
	limit   int // 0 = unlimited
}

func newFake() *fakeBackend { return &fakeBackend{entries: map[[2]string]string{}} }

func (f *fakeBackend) get(s, a string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	v, ok := f.entries[[2]string{s, a}]
	if !ok {
		return "", errAbsent
	}
	return v, nil
}

func (f *fakeBackend) set(s, a, v string) error {
	if f.err != nil {
		return f.err
	}
	if f.limit > 0 && len(v) > f.limit {
		return errTooBig
	}
	f.entries[[2]string{s, a}] = v
	return nil
}

func (f *fakeBackend) delete(s, a string) error {
	if f.err != nil {
		return f.err
	}
	delete(f.entries, [2]string{s, a})
	return nil
}

func TestStore_RoundTrip(t *testing.T) {
	ctx := context.Background()
	st := newStore(newFake())
	if _, err := st.Get(ctx, "svc", "acct"); !errors.Is(err, crypto.ErrKeyNotFound) {
		t.Fatalf("absent: %v", err)
	}
	if err := st.Set(ctx, "svc", "acct", "secret"); err != nil {
		t.Fatal(err)
	}
	if v, err := st.Get(ctx, "svc", "acct"); err != nil || v != "secret" {
		t.Fatalf("got %q, %v", v, err)
	}
	if err := st.Set(ctx, "svc", "acct", "other"); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.Get(ctx, "svc", "acct"); v != "other" {
		t.Fatalf("not replaced: %q", v)
	}
	if err := st.Delete(ctx, "svc", "acct"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "svc", "acct"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := st.Get(ctx, "svc", "acct"); !errors.Is(err, crypto.ErrKeyNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestStore_InvalidInput(t *testing.T) {
	ctx := context.Background()
	st := newStore(newFake())
	long := strings.Repeat("a", maxNameBytes+1)
	cases := []struct {
		name         string
		service, acc string
	}{
		{"empty service", "", "a"},
		{"empty account", "s", ""},
		{"NUL service", "s\x00", "a"},
		{"NUL account", "s", "a\x00"},
		{"long service", long, "a"},
		{"long account", "s", long},
		{"invalid utf8", "s\xff", "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := st.Get(ctx, c.service, c.acc); !errors.Is(err, ErrInvalidName) {
				t.Errorf("Get: %v", err)
			}
			if err := st.Set(ctx, c.service, c.acc, "v"); !errors.Is(err, ErrInvalidName) {
				t.Errorf("Set: %v", err)
			}
			if err := st.Delete(ctx, c.service, c.acc); !errors.Is(err, ErrInvalidName) {
				t.Errorf("Delete: %v", err)
			}
		})
	}
	if err := st.Set(ctx, "s", "a", "x\x00y"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("NUL value: %v", err)
	}
	if err := st.Set(ctx, "s", "a", ""); err != nil {
		t.Errorf("empty value: %v", err)
	}
}

func TestStore_CancelledContext_TouchesNothing(t *testing.T) {
	f := newFake()
	f.entries[[2]string{"s", "a"}] = "v"
	st := newStore(f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := st.Get(ctx, "s", "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("Get: %v", err)
	}
	if err := st.Set(ctx, "s", "a", "new"); !errors.Is(err, context.Canceled) {
		t.Errorf("Set: %v", err)
	}
	if err := st.Delete(ctx, "s", "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("Delete: %v", err)
	}
	if f.entries[[2]string{"s", "a"}] != "v" {
		t.Error("entry changed under a cancelled context")
	}
}

func TestStore_ErrorMapping(t *testing.T) {
	ctx := context.Background()
	leak := errors.New("dial unix /run/user/1000/bus: secret-token-123")
	cases := []struct {
		name string
		in   error
		want error
	}{
		{"absent", errAbsent, crypto.ErrKeyNotFound},
		{"too big", errTooBig, crypto.ErrValueTooLarge},
		{"other", leak, crypto.ErrKeyStore},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			f.err = c.in
			st := newStore(f)
			_, gerr := st.Get(ctx, "s", "a")
			serr := st.Set(ctx, "s", "a", "v")
			derr := st.Delete(ctx, "s", "a")
			for _, err := range []error{gerr, serr, derr} {
				if err != c.want {
					t.Errorf("got %v, want the bare sentinel %v", err, c.want)
				}
			}
		})
	}
}

func TestStore_ValueTooLarge_NothingStored(t *testing.T) {
	ctx := context.Background()
	f := newFake()
	f.limit = 10
	st := newStore(f)
	if err := st.Set(ctx, "s", "a", "0123456789"); err != nil {
		t.Fatal(err)
	}
	if err := st.Set(ctx, "s", "a", "0123456789X"); !errors.Is(err, crypto.ErrValueTooLarge) {
		t.Fatalf("got %v", err)
	}
	if v, _ := st.Get(ctx, "s", "a"); v != "0123456789" {
		t.Fatalf("previous value damaged: %q", v)
	}
}

func TestStore_Get_ReadsKeytarShapedValues(t *testing.T) {
	ctx := context.Background()
	utf16 := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			b.WriteRune(r)
			b.WriteByte(0)
		}
		return b.String()
	}
	pem := "-----BEGIN RSA PRIVATE KEY-----\nAAAA\n-----END RSA PRIVATE KEY-----\n"
	f := newFake()
	f.entries[[2]string{"s", "utf16"}] = utf16(pem)
	f.entries[[2]string{"s", "nul"}] = pem + "\x00"
	f.entries[[2]string{"s", "plain"}] = pem
	st := newStore(f)
	for _, acct := range []string{"utf16", "nul", "plain"} {
		if v, err := st.Get(ctx, "s", acct); err != nil || v != pem {
			t.Errorf("%s: got %q, %v", acct, v, err)
		}
	}
}

func TestCleanValue(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"plain", "abc", "abc"},
		{"utf16 ascii", "a\x00b\x00", "ab"},
		{"utf16 latin-1", "\xe9\x00", "é"},
		{"not utf16, NUL dropped", "\x00\xe9", "\xe9"},
		{"odd length with trailing NUL", "abc\x00", "abc"},
		{"only NULs", "\x00\x00", ""},
		{"json with utf8", `{"p":"é"}`, `{"p":"é"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cleanValue(c.in); got != c.want {
				t.Errorf("cleanValue(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestDecodeSecurityHex(t *testing.T) {
	hexOf := func(s string) string {
		const d = "0123456789abcdef"
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			b.WriteByte(d[s[i]>>4])
			b.WriteByte(d[s[i]&15])
		}
		return b.String()
	}
	cases := []struct{ name, in, want string }{
		{"multi-line", hexOf("line1\nline2\n"), "line1\nline2\n"},
		{"non-ascii", hexOf("café"), "café"},
		{"plain text", "true", "true"},
		{"json", `{"a":1}`, `{"a":1}`},
		{"looks like hex but printable", hexOf("AB"), hexOf("AB")},
		{"odd length", "abc", "abc"},
		{"invalid utf8", "ff", "ff"},
		{"empty", "", ""},
		{"upper-case hex", strings.ToUpper(hexOf("a\nb")), "a\nb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := decodeSecurityHex(c.in); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestEntryLayouts(t *testing.T) {
	for _, svc := range []string{crypto.PublicKeyService, crypto.PrivateKeyService} {
		if got := winTarget(svc, "key"); got != svc {
			t.Errorf("key pair target = %q", got)
		}
		if got := ssAttributes(svc, "key"); got["service"] != svc || got["username"] != "key" || len(got) != 2 {
			t.Errorf("key pair attributes = %v", got)
		}
		if got := ssLabel(svc, "key"); got != "Password for 'key' on '"+svc+"'" {
			t.Errorf("key pair label = %q", got)
		}
	}
	const svc = "AxonOpsWorkbenchClustersSecrets"
	if got := winTarget(svc, "id1"); got != svc+"/id1" {
		t.Errorf("keytar target = %q", got)
	}
	if got := ssAttributes(svc, "id1"); got["service"] != svc || got["account"] != "id1" || len(got) != 2 {
		t.Errorf("keytar attributes = %v", got)
	}
	if got := ssLabel(svc, "id1"); got != svc+"/id1" {
		t.Errorf("keytar label = %q", got)
	}
}

func TestExceedsWindowsBlob(t *testing.T) {
	if exceedsWindowsBlob(strings.Repeat("a", 2560)) {
		t.Error("2560 bytes must fit")
	}
	if !exceedsWindowsBlob(strings.Repeat("a", 2561)) {
		t.Error("2561 bytes must not fit")
	}
	// the limit counts UTF-8 bytes, not characters
	if !exceedsWindowsBlob(strings.Repeat("é", 1281)) {
		t.Error("1281 two-byte runes are 2562 bytes")
	}
}

// A 2048-bit key pair fits a Windows credential; the manager works over the
// store, and a store that cannot hold the private key fails closed.
func TestStore_WithCryptoManager(t *testing.T) {
	ctx := context.Background()
	f := newFake()
	m := crypto.NewManager(newStore(f), nil)
	ct, err := m.Encrypt(ctx, "cassandra")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.Decrypt(ctx, ct); err != nil || got != "cassandra" {
		t.Fatalf("got %q, %v", got, err)
	}
	if !slices.Contains(keysOf(f), crypto.PrivateKeyService) {
		t.Fatal("private key not stored under the keytar service name")
	}

	small := newFake()
	small.limit = 100
	_, err = crypto.NewManager(newStore(small), nil).PublicKey(ctx)
	if !errors.Is(err, crypto.ErrValueTooLarge) {
		t.Fatalf("got %v, want ErrValueTooLarge", err)
	}
	if len(small.entries) != 0 {
		t.Fatal("something was stored despite the size refusal")
	}
	_, err = crypto.NewService(crypto.NewManager(newStore(small), nil)).Encrypt(ctx, "x")
	if err != crypto.ErrValueTooLarge {
		t.Fatalf("facade error = %v", err)
	}
}

func keysOf(f *fakeBackend) []string {
	var out []string
	for k := range f.entries {
		out = append(out, k[0])
	}
	return out
}

// blockingBackend blocks every call until released.
type blockingBackend struct {
	*fakeBackend
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func newBlocking() *blockingBackend {
	return &blockingBackend{fakeBackend: newFake(), started: make(chan struct{}, 64), release: make(chan struct{})}
}

func (b *blockingBackend) wait() {
	b.calls.Add(1)
	b.started <- struct{}{}
	<-b.release
}

func (b *blockingBackend) get(s, a string) (string, error) { b.wait(); return b.fakeBackend.get(s, a) }
func (b *blockingBackend) set(s, a, v string) error        { b.wait(); return b.fakeBackend.set(s, a, v) }
func (b *blockingBackend) delete(s, a string) error        { b.wait(); return b.fakeBackend.delete(s, a) }

func shortStore(b backend) *Store {
	st := newStore(b)
	st.timeout = 50 * time.Millisecond
	return st
}

func TestStore_BlockedBackend_TimesOut(t *testing.T) {
	b := newBlocking()
	st := shortStore(b)
	defer close(b.release)
	start := time.Now()
	if err := st.Set(context.Background(), "svc", "acct", "v"); !errors.Is(err, crypto.ErrKeyStore) {
		t.Fatalf("got %v, want ErrKeyStore", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not time out")
	}
}

func TestStore_BlockedBackend_CtxCancel(t *testing.T) {
	b := newBlocking()
	st := newStore(b) // 60 s timeout: only ctx can end the call
	defer close(b.release)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := st.Get(ctx, "svc", "acct"); errc <- err }()
	<-b.started
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel not honoured")
	}
}

func TestStore_BlockedBackend_LaterCallsFailFast(t *testing.T) {
	b := newBlocking()
	st := shortStore(b)
	ctx := context.Background()
	if _, err := st.Get(ctx, "svc", "acct"); !errors.Is(err, crypto.ErrKeyStore) {
		t.Fatalf("first: %v", err)
	}
	base := runtime.NumGoroutine()
	for i := 0; i < 200; i++ {
		start := time.Now()
		var err error
		switch i % 3 {
		case 0:
			_, err = st.Get(ctx, "svc", "acct")
		case 1:
			err = st.Set(ctx, "svc", "acct", "v")
		default:
			err = st.Delete(ctx, "svc", "acct")
		}
		if !errors.Is(err, crypto.ErrKeyStore) {
			t.Fatalf("call %d: %v", i, err)
		}
		if time.Since(start) > 20*time.Millisecond {
			t.Fatalf("call %d not fast: %v", i, time.Since(start))
		}
	}
	if got := runtime.NumGoroutine(); got > base+2 {
		t.Fatalf("goroutines grew from %d to %d", base, got)
	}
	if n := b.calls.Load(); n != 1 {
		t.Fatalf("backend reached %d times, want 1", n)
	}
	// Once the stuck call returns the store works again.
	close(b.release)
	deadline := time.Now().Add(5 * time.Second)
	for st.abandoned.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("abandoned call never cleared")
		}
		time.Sleep(time.Millisecond)
	}
	if err := st.Set(ctx, "svc", "acct", "v"); err != nil {
		t.Fatalf("after release: %v", err)
	}
	if v, err := st.Get(ctx, "svc", "acct"); err != nil || v != "v" {
		t.Fatalf("after release: %q, %v", v, err)
	}
}

func TestStore_Concurrent_Serialised(t *testing.T) {
	var active, peak atomic.Int32
	f := &serialProbe{fakeBackend: newFake(), active: &active, peak: &peak}
	st := newStore(f)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.Set(context.Background(), "svc", "acct", "v"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak.Load() != 1 {
		t.Fatalf("peak concurrency %d, want 1", peak.Load())
	}
}

type serialProbe struct {
	*fakeBackend
	active, peak *atomic.Int32
}

func (p *serialProbe) set(s, a, v string) error {
	n := p.active.Add(1)
	defer p.active.Add(-1)
	for {
		old := p.peak.Load()
		if n <= old || p.peak.CompareAndSwap(old, n) {
			break
		}
	}
	time.Sleep(time.Millisecond)
	return p.fakeBackend.set(s, a, v)
}
