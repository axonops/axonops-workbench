package logging

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"Add", "Info", "Init"}; !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
}

func newManager(t *testing.T, opts ...Option) *Manager {
	t.Helper()
	opts = append([]Option{WithLocation(utc), WithClock(func() time.Time { return fixed })}, opts...)
	return New(filepath.Join(t.TempDir(), "logs"), opts...)
}

func TestManager_Add_EscapesControlCharacters(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"line feed", "a\nb", `a\nb`},
		{"carriage return", "a\rb", `a\rb`},
		{"forged entry", "ok\n[02-01-2024 03:04:05.7 ERROR] forged", `ok\n[02-01-2024 03:04:05.7 ERROR] forged`},
		{"tab", "a\tb", `a\tb`},
		{"escape sequence", "a\x1b[2Jb", `a\x1b[2Jb`},
		{"nul", "a\x00b", `a\x00b`},
		{"next line", "a\u0085b", "a\\u0085b"},
		{"line separator", "a\u2028b", `a\u2028b`},
		{"paragraph separator", "a\u2029b", `a\u2029b`},
		{"invalid utf-8", "a\xffb", `a\ufffdb`},
		{"plain unicode is kept", "café", "café"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newManager(t)
			ctx := context.Background()
			_ = m.Init(ctx, InitData{ID: "s"})
			if err := m.Add(ctx, Entry{Type: "info", Log: tc.in}); err != nil {
				t.Fatal(err)
			}
			want := "[02-01-2024 03:04:05.7 INFO] " + tc.want + "\n"
			if got := readLog(t, m); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestManager_Add_TruncatesLongMessages(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	_ = m.Init(ctx, InitData{ID: "s"})
	_ = m.Add(ctx, Entry{Type: "info", Log: strings.Repeat("é", 20000)})
	got := strings.TrimSuffix(readLog(t, m), "\n")
	prefix := "[02-01-2024 03:04:05.7 INFO] "
	if body := got[len(prefix):]; len(body) > maxLogBytes || !strings.HasSuffix(body, "[truncated]") {
		t.Errorf("body is %d bytes, ends %q", len(body), body[max(0, len(body)-20):])
	}
}

func TestManager_Add_QueuedEntriesAreSanitisedAndBounded(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	_ = m.Add(ctx, Entry{Type: "info", Log: "a\nb"})
	big := strings.Repeat("x", maxLogBytes)
	for i := 0; i < 2*maxPendingBytes/maxLogBytes; i++ {
		_ = m.Add(ctx, Entry{Type: "info", Log: big})
	}
	if m.pendingBytes > maxPendingBytes {
		t.Errorf("queue holds %d bytes, cap %d", m.pendingBytes, maxPendingBytes)
	}
	_ = m.Init(ctx, InitData{ID: "s"})
	if strings.Contains(readLog(t, m), "a\nb") {
		t.Error("queued entry was written unescaped")
	}
}

func TestManager_Add_RejectsBadTypes(t *testing.T) {
	for _, typ := range []string{"in fo", "info\n[x ERROR]", "a:b", "../x", strings.Repeat("a", 33), "é"} {
		t.Run(typ, func(t *testing.T) {
			m := newManager(t)
			ctx := context.Background()
			_ = m.Init(ctx, InitData{ID: "s"})
			if err := m.Add(ctx, Entry{Type: typ, Log: "x"}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if got := readLog(t, m); got != "" {
				t.Errorf("rejected entry was written: %q", got)
			}
		})
	}
	m := newManager(t)
	_ = m.Init(context.Background(), InitData{ID: "s"})
	if err := m.Add(context.Background(), Entry{Type: strings.Repeat("a", 32), Log: "x"}); err != nil {
		t.Errorf("32-byte type refused: %v", err)
	}
}

func TestManager_SessionByteCap(t *testing.T) {
	m := newManager(t, WithMaxSessionBytes(200))
	ctx := context.Background()
	_ = m.Init(ctx, InitData{ID: "s"})
	for i := 0; i < 50; i++ {
		if err := m.Add(ctx, Entry{Type: "info", Log: strings.Repeat("x", 20)}); err != nil {
			t.Fatal(err)
		}
	}
	got := readLog(t, m)
	if n := strings.Count(got, "size limit reached"); n != 1 {
		t.Errorf("marker written %d times, want 1:\n%s", n, got)
	}
	if len(got) > 200+200 {
		t.Errorf("file grew to %d bytes", len(got))
	}
	_ = m.Init(ctx, InitData{ID: "next"})
	_ = m.Add(ctx, Entry{Type: "info", Log: "fresh"})
	if !strings.Contains(readLog(t, m), "fresh") {
		t.Error("a new session must start with an empty budget")
	}
}

func TestManager_Init_IDValidation(t *testing.T) {
	tests := []struct {
		id string
		ok bool
	}{
		{"abc-123_X", true},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("a", 65), false},
		{"", false},
		{"../escape", false},
		{"a b", false},
		{"a.b", false},
		{"a\nb", false},
		{"é", false},
	}
	for _, tc := range tests {
		t.Run(tc.id, func(t *testing.T) {
			m := newManager(t)
			err := m.Init(context.Background(), InitData{ID: tc.id})
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if !tc.ok && !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestManager_Init_NeverTruncatesAnExistingFile(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	_ = m.Init(ctx, InitData{ID: "same"})
	_ = m.AddLog(ctx, "info", "precious")
	first, _ := m.Info(ctx)
	if err := m.Init(ctx, InitData{ID: "same"}); err != nil {
		t.Fatal(err)
	}
	second, _ := m.Info(ctx)
	if first.File == second.File || !strings.HasSuffix(second.File, "-same-1.log") {
		t.Fatalf("files %q and %q, want a suffixed second name", first.File, second.File)
	}
	b, _ := os.ReadFile(filepath.Join(first.Folder, first.File))
	if !strings.Contains(string(b), "precious") {
		t.Error("first session file was truncated")
	}
}

func TestManager_Init_DoesNotFollowSymlinks(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(m.dir, sessionFileName(fixed, utc, "s", 0))); err != nil {
		t.Skip(err)
	}
	if err := m.Init(ctx, InitData{ID: "s"}); err != nil {
		t.Fatal(err)
	}
	_ = m.AddLog(ctx, "info", "hello")
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Errorf("symlink target was modified: %q", b)
	}
}

func TestManager_WriteDoesNotFollowSymlinkAfterInit(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	_ = m.Init(ctx, InitData{ID: "s"})
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := m.Info(ctx)
	path := filepath.Join(info.Folder, info.File)
	_ = os.Remove(path)
	if err := os.Symlink(victim, path); err != nil {
		t.Skip(err)
	}
	if err := m.AddLog(ctx, "info", "x"); err == nil {
		t.Error("write through a symlink must fail")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Errorf("symlink target was modified: %q", b)
	}
}

func TestManager_Permissions(t *testing.T) {
	m := newManager(t)
	ctx := context.Background()
	_ = m.Init(ctx, InitData{ID: "s"})
	_ = m.AddLog(ctx, "info", "x")
	info, _ := m.Info(ctx)
	if st, _ := os.Stat(info.Folder); st.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v, want 0700", st.Mode().Perm())
	}
	if st, _ := os.Stat(filepath.Join(info.Folder, info.File)); st.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", st.Mode().Perm())
	}
}

func TestService_IgnoresClientDateAndHidesFolder(t *testing.T) {
	m := newManager(t)
	svc := NewService(m)
	ctx := context.Background()
	if err := svc.Init(ctx, InitData{ID: "s"}); err != nil {
		t.Fatal(err)
	}
	forged := time.Date(1999, 12, 31, 23, 59, 59, 0, time.UTC)
	if err := svc.Add(ctx, Entry{Date: forged, Type: "info", Log: "x"}); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, m); got != "[02-01-2024 03:04:05.7 INFO] x\n" {
		t.Errorf("got %q, want the service clock's time", got)
	}
	info, err := svc.Info(ctx)
	if err != nil || info.File == "" || reflect.TypeOf(info).NumField() != 1 {
		t.Errorf("info = %+v, %v", info, err)
	}
}

func TestService_Init_IsOneShot(t *testing.T) {
	m := newManager(t)
	svc := NewService(m)
	ctx := context.Background()
	if err := svc.Init(ctx, InitData{ID: "one"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadDir(m.dir)
	err := svc.Init(ctx, InitData{ID: "two"})
	if !errors.Is(err, ErrAlreadyStarted) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrAlreadyStarted", err)
	}
	after, _ := os.ReadDir(m.dir)
	if len(before) != 1 || len(after) != 1 {
		t.Errorf("files before %d, after %d, want 1 and 1", len(before), len(after))
	}
	// Go code keeps the ability to start a new session.
	if err := m.Init(ctx, InitData{ID: "three"}); err != nil {
		t.Fatal(err)
	}
}

func TestService_Init_InvalidIDDoesNotUseUpTheShot(t *testing.T) {
	m := newManager(t)
	svc := NewService(m)
	ctx := context.Background()
	if err := svc.Init(ctx, InitData{ID: "../x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if err := svc.Init(ctx, InitData{ID: "ok"}); err != nil {
		t.Fatal(err)
	}
}

func TestService_ErrorsHidePaths(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blocker, nil, 0o600)
	svc := NewService(New(filepath.Join(blocker, "logs"), WithLocation(utc)))
	err := svc.Init(context.Background(), InitData{ID: "s"})
	if err != ErrIO {
		t.Fatalf("err = %v, want ErrIO", err)
	}
	if strings.Contains(err.Error(), blocker) {
		t.Errorf("error %q leaks the path", err)
	}
	if err := svc.Init(context.Background(), InitData{ID: "../x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v", err)
	}
}

func TestSessionFileName_KeepsExtensionWhenTruncated(t *testing.T) {
	name := sessionFileName(fixed, utc, strings.Repeat("a", 300), 12)
	if len(name) > 255 || !strings.HasSuffix(name, "-12.log") {
		t.Errorf("name = %q (%d bytes)", name, len(name))
	}
}
