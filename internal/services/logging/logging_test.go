package logging

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	utc   = time.UTC
	fixed = time.Date(2024, time.January, 2, 3, 4, 5, 7*int(time.Millisecond), time.UTC)
)

func readLog(t *testing.T, s *Manager) string {
	t.Helper()
	info, err := s.Info(context.Background())
	if err != nil || info.File == "" {
		t.Fatalf("info = %+v, %v", info, err)
	}
	b, err := os.ReadFile(filepath.Join(info.Folder, info.File))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFormatTimestamp(t *testing.T) {
	est := time.FixedZone("x", -5*3600)
	tests := []struct {
		name     string
		t        time.Time
		loc      *time.Location
		dayFirst bool
		want     string
	}{
		{"file format", fixed, utc, false, "2024-01-02 03:04:05.7"},
		{"line format", fixed, utc, true, "02-01-2024 03:04:05.7"},
		{"december", time.Date(2024, 12, 31, 23, 59, 59, 999*int(time.Millisecond), utc), utc, true, "31-12-2024 23:59:59.999"},
		{"ms not padded", time.Date(2024, 5, 6, 0, 0, 0, 0, utc), utc, false, "2024-05-06 00:00:00.0"},
		{"date UTC, time local", time.Date(2024, 1, 2, 3, 4, 5, 0, utc), est, false, "2024-01-02 22:04:05.0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatTimestamp(tc.t, tc.loc, tc.dayFirst); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSanitizeFilename(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "a.log", "a.log"},
		{"colons and slashes", `a:b/c\d?e*f|g"h<i>.log`, "abcdefghi.log"},
		{"control chars", "a\x00\x1f\u0085b", "ab"},
		{"only dots", "..", ""},
		{"windows reserved", "CON", ""},
		{"windows reserved with ext", "nul.txt", ""},
		{"not reserved", "console", "console"},
		{"trailing dots and spaces", "a. .", "a"},
		{"truncated", strings.Repeat("a", 300), strings.Repeat("a", 255)},
		{"truncated on rune boundary", strings.Repeat("a", 254) + "é", strings.Repeat("a", 254)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeFilename(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSessionFileName(t *testing.T) {
	tests := []struct{ name, id, want string }{
		{"typical", "abc-123", "2024-01-02_030405.7-abc-123.log"},
		{"hostile id", "../../etc/passwd", "2024-01-02_030405.7-....etcpasswd.log"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionFileName(fixed, utc, tc.id, 0); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveDir(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		packaged bool
		want     string
	}{
		{"dev", "linux", false, filepath.Join("/src", "data", "logging")},
		{"linux", "linux", true, filepath.Join("/cfg", "AxonOps Workbench", "logs")},
		{"windows", "windows", true, filepath.Join("/cfg", "AxonOps Workbench", "logs")},
		{"darwin", "darwin", true, filepath.Join("/home", "Library", "Logs", "AxonOps Workbench")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveDir(tc.goos, tc.packaged, "/src", "/home", "/cfg"); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestManager_InitAndAdd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "logs") // does not exist yet
	s := New(dir, WithLocation(utc), WithClock(func() time.Time { return fixed }))
	ctx := context.Background()

	if err := s.Init(ctx, InitData{ID: "sess"}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entry{
		{Date: fixed, Type: "process", Log: "first"},
		{Date: fixed, Type: "", Log: "default type"},
		{Type: "Error", Log: "zero date uses clock"},
		{Date: fixed, Type: "info", Log: "multi\nline"},
	} {
		if err := s.Add(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	want := "[02-01-2024 03:04:05.7 PROCESS] first\n" +
		"[02-01-2024 03:04:05.7 INFO] default type\n" +
		"[02-01-2024 03:04:05.7 ERROR] zero date uses clock\n" +
		`[02-01-2024 03:04:05.7 INFO] multi\nline` + "\n"
	if got := readLog(t, s); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	info, _ := s.Info(ctx)
	if info.Folder != dir || info.File != "2024-01-02_030405.7-sess.log" {
		t.Errorf("info = %+v", info)
	}
}

func TestManager_QueueBeforeInit(t *testing.T) {
	s := New(t.TempDir(), WithLocation(utc))
	ctx := context.Background()
	early := fixed.Add(-time.Hour)
	_ = s.Add(ctx, Entry{Date: early, Type: "info", Log: "early"})
	if info, _ := s.Info(ctx); info.File != "" {
		t.Errorf("file before init = %q", info.File)
	}
	if err := s.Init(ctx, InitData{ID: "s"}); err != nil {
		t.Fatal(err)
	}
	_ = s.AddLog(ctx, "info", "late")
	got := readLog(t, s)
	if !strings.HasPrefix(got, "[02-01-2024 02:04:05.7 INFO] early\n") || !strings.Contains(got, "INFO] late\n") {
		t.Errorf("got %q", got)
	}
}

func TestManager_QueueIsBounded(t *testing.T) {
	s := New(t.TempDir(), WithLocation(utc))
	ctx := context.Background()
	for i := 0; i < maxPending+5; i++ {
		_ = s.Add(ctx, Entry{Date: fixed, Type: "info", Log: fmt.Sprint(i)})
	}
	if err := s.Init(ctx, InitData{ID: "s"}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(readLog(t, s)), "\n")
	if len(lines) != maxPending || !strings.HasSuffix(lines[0], "] 5") {
		t.Errorf("%d lines, first %q", len(lines), lines[0])
	}
}

func TestManager_ReinitStartsNewFile(t *testing.T) {
	s := New(t.TempDir(), WithLocation(utc))
	ctx := context.Background()
	_ = s.Init(ctx, InitData{ID: "one"})
	_ = s.AddLog(ctx, "info", "a")
	first, _ := s.Info(ctx)
	_ = s.Init(ctx, InitData{ID: "two"})
	_ = s.AddLog(ctx, "info", "b")
	second, _ := s.Info(ctx)
	if first.File == second.File {
		t.Fatal("same file")
	}
	if strings.Contains(readLog(t, s), "] a") {
		t.Error("new session contains old entries")
	}
}

func TestManager_InitErrors(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blocker, nil, 0o644)

	tests := []struct {
		name    string
		dir     string
		data    InitData
		wantErr error
	}{
		{"empty id", t.TempDir(), InitData{}, ErrInvalid},
		{"folder path is a file", filepath.Join(blocker, "sub"), InitData{ID: "a"}, errAny},
		{"folder is a file", blocker, InitData{ID: "a"}, errAny},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := New(tc.dir, WithLocation(utc))
			err := s.Init(context.Background(), tc.data)
			switch {
			case tc.wantErr == nil:
				if err != nil {
					t.Fatal(err)
				}
			case tc.wantErr == errAny:
				if err == nil {
					t.Fatal("expected error")
				}
				if info, _ := s.Info(context.Background()); info.File != "" {
					t.Error("failed init must not activate a session")
				}
			case !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v", err)
			}
		})
	}
}

var errAny = errors.New("any")

func TestManager_UnwritableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	s := New(dir, WithLocation(utc))
	if err := s.Init(context.Background(), InitData{ID: "a"}); !errors.Is(err, os.ErrPermission) {
		t.Errorf("err = %v", err)
	}
}

func TestManager_AddWhenFileRemoved(t *testing.T) {
	s := New(t.TempDir(), WithLocation(utc))
	ctx := context.Background()
	_ = s.Init(ctx, InitData{ID: "a"})
	info, _ := s.Info(ctx)
	_ = os.Remove(filepath.Join(info.Folder, info.File))
	if err := s.AddLog(ctx, "info", "still works"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readLog(t, s), "still works") {
		t.Error("entry lost")
	}
}

func TestManager_AddWhenFolderRemoved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	s := New(dir, WithLocation(utc))
	ctx := context.Background()
	_ = s.Init(ctx, InitData{ID: "a"})
	_ = os.RemoveAll(dir)
	if err := s.AddLog(ctx, "info", "x"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v", err)
	}
}

func TestManager_CancelledContext(t *testing.T) {
	s := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Init(ctx, InitData{ID: "a"}); !errors.Is(err, context.Canceled) {
		t.Errorf("Init err = %v", err)
	}
	if err := s.Add(ctx, Entry{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Add err = %v", err)
	}
	if _, err := s.Info(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Info err = %v", err)
	}
}

func TestManager_ConcurrentAdd(t *testing.T) {
	s := New(t.TempDir(), WithLocation(utc))
	ctx := context.Background()
	_ = s.Init(ctx, InitData{ID: "a"})
	const n = 100
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.AddLog(ctx, "info", fmt.Sprintf("line-%03d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSpace(readLog(t, s)), "\n")
	if len(lines) != n {
		t.Fatalf("%d lines, want %d", len(lines), n)
	}
	seen := map[string]bool{}
	for _, l := range lines {
		seen[l[strings.Index(l, "] ")+2:]] = true
	}
	if len(seen) != n {
		t.Errorf("%d distinct lines, want %d (interleaved writes?)", len(seen), n)
	}
}
