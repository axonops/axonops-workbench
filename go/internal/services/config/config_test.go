package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const sample = "[security]\nloggingEnabled=false\n\n[ui]\ntheme=light\nlanguage=en\n\n"

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app-config.cfg")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

type recLogger struct {
	mu   sync.Mutex
	logs []string
}

func (r *recLogger) AddLog(_ context.Context, typ, msg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, typ+": "+msg)
	return nil
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    map[string]map[string]string
		wantErr error
	}{
		{"basic", "[a]\nk=v\n", map[string]map[string]string{"a": {"k": "v"}}, nil},
		{"empty input", "", map[string]map[string]string{}, nil},
		{"empty value", "[a]\nk=\n", map[string]map[string]string{"a": {"k": ""}}, nil},
		{"colon separator", "[a]\nk: v\n", map[string]map[string]string{"a": {"k": "v"}}, nil},
		{"first separator wins", "[a]\nurl=http://x:80/a=b\n", map[string]map[string]string{"a": {"url": "http://x:80/a=b"}}, nil},
		{"spaces around separator", "[a]\n  k  =   v  \n", map[string]map[string]string{"a": {"k": "v  "}}, nil},
		{"quotes kept", "[a]\nk=\"v\"\n", map[string]map[string]string{"a": {"k": `"v"`}}, nil},
		{"inline comment kept", "[a]\nk=v # not a comment\n", map[string]map[string]string{"a": {"k": "v # not a comment"}}, nil},
		{"comments skipped", "# c\n[a]\n; c\n  # c\nk=v\n", map[string]map[string]string{"a": {"k": "v"}}, nil},
		{"crlf", "[a]\r\nk=v\r\n", map[string]map[string]string{"a": {"k": "v"}}, nil},
		{"lone cr", "[a]\rk=v\r", map[string]map[string]string{"a": {"k": "v"}}, nil},
		{"bom before header", "\xef\xbb\xbf[a]\nk=v\n", map[string]map[string]string{"a": {"k": "v"}}, nil},
		{"duplicate key last wins", "[a]\nk=1\nk=2\n", map[string]map[string]string{"a": {"k": "2"}}, nil},
		{"duplicate section replaces", "[a]\nk=1\n[a]\nj=2\n", map[string]map[string]string{"a": {"j": "2"}}, nil},
		{"empty key", "[a]\n=v\n", map[string]map[string]string{"a": {"": "v"}}, nil},
		{"key before header", "k=v\n", nil, ErrParse},
		{"line without separator", "[a]\njunk\n", nil, ErrParse},
		{"whitespace-only line", "[a]\n  \nk=v\n", nil, ErrParse},
		{"trailing space after header", "[a] \nk=v\n", nil, ErrParse},
		{"unterminated header", "[a\nk=v\n", nil, ErrParse},
		{"empty header", "[]\nk=v\n", nil, ErrParse},
		{"binary garbage", "\x00\x01\xff", nil, ErrParse},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse(tc.in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Sections()) != len(tc.want) {
				t.Fatalf("sections = %v, want %d", f.Sections(), len(tc.want))
			}
			for sec, kv := range tc.want {
				items, err := f.Items(sec)
				if err != nil || len(items) != len(kv) {
					t.Fatalf("items(%s) = %v, %v", sec, items, err)
				}
				for _, it := range items {
					if kv[it.Key] != it.Value {
						t.Errorf("[%s] %q = %q, want %q", sec, it.Key, it.Value, kv[it.Key])
					}
				}
			}
		})
	}
}

func TestParse_PreservesOrder(t *testing.T) {
	f, err := Parse("[b]\nz=1\na=2\n[a]\nx=3\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.Sections(), ","); got != "b,a" {
		t.Errorf("sections = %s", got)
	}
	if got := f.String(); got != "[b]\nz=1\na=2\n\n[a]\nx=3\n\n" {
		t.Errorf("render = %q", got)
	}
}

func TestFile_RoundTripRepoConfig(t *testing.T) {
	data, err := os.ReadFile("../../../../config/app-config.cfg")
	if err != nil {
		t.Skipf("repo config not available: %v", err)
	}
	f, err := Parse(string(data))
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(f.String())
	if err != nil {
		t.Fatal(err)
	}
	if f.String() != again.String() {
		t.Error("render is not stable across a parse/render cycle")
	}
	if v, ok, _ := f.Get("ui", "theme"); !ok || v == "" {
		t.Errorf("ui.theme = %q, %v", v, ok)
	}
}

func TestFile_Interpolation(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr error
	}{
		{"none", "[a]\nk=v\n", "v", nil},
		{"simple", "[a]\nbase=/opt\nk=%(base)s/bin\n", "/opt/bin", nil},
		{"nested", "[a]\na=1\nb=%(a)s2\nk=%(b)s3\n", "123", nil},
		{"missing reference", "[a]\nk=%(nope)s\n", "", ErrInterpolation},
		{"cycle", "[a]\nk=%(k)s\n", "", ErrInterpolation},
		{"other section is not visible", "[a]\nx=1\n[b]\nk=%(x)s\n", "", ErrInterpolation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			sec := "a"
			if strings.Contains(tc.name, "other section") {
				sec = "b"
			}
			got, found, err := f.Get(sec, "k")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && (!found || got != tc.want) {
				t.Errorf("got %q (found=%v), want %q", got, found, tc.want)
			}
		})
	}
}

func TestFile_Mutation(t *testing.T) {
	tests := []struct {
		name    string
		op      func(*File) error
		wantErr error
	}{
		{"set existing", func(f *File) error { return f.Set("ui", "theme", "dark") }, nil},
		{"set new key", func(f *File) error { return f.Set("ui", "fresh", "1") }, nil},
		{"set missing section", func(f *File) error { return f.Set("nope", "k", "v") }, ErrNoSection},
		{"set value with newline", func(f *File) error { return f.Set("ui", "k", "a\nb") }, ErrInvalid},
		{"set value with line separator", func(f *File) error { return f.Set("ui", "k", "a\xe2\x80\xa8b") }, ErrInvalid},
		{"set key with equals", func(f *File) error { return f.Set("ui", "a=b", "v") }, ErrInvalid},
		{"set key with colon", func(f *File) error { return f.Set("ui", "a:b", "v") }, ErrInvalid},
		{"set empty key", func(f *File) error { return f.Set("ui", "", "v") }, ErrInvalid},
		{"set comment-like key", func(f *File) error { return f.Set("ui", "#k", "v") }, ErrInvalid},
		{"set padded key", func(f *File) error { return f.Set("ui", " k", "v") }, ErrInvalid},
		{"add section", func(f *File) error { return f.AddSection("new") }, nil},
		{"add duplicate section", func(f *File) error { return f.AddSection("ui") }, ErrDuplicateSection},
		{"add bad section", func(f *File) error { return f.AddSection("a]b") }, ErrInvalid},
		{"add empty section", func(f *File) error { return f.AddSection("") }, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := Parse(sample)
			before := f.String()
			err := tc.op(f)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if err != nil && f.String() != before {
				t.Error("failed mutation changed the file")
			}
			if err == nil {
				if _, perr := Parse(f.String()); perr != nil {
					t.Errorf("rendered output does not parse back: %v", perr)
				}
			}
		})
	}
}

func TestFile_Remove(t *testing.T) {
	f, _ := Parse(sample)
	if !f.RemoveKey("ui", "theme") || f.RemoveKey("ui", "theme") || f.RemoveKey("nope", "x") {
		t.Error("RemoveKey results wrong")
	}
	if !f.RemoveSection("ui") || f.RemoveSection("ui") {
		t.Error("RemoveSection results wrong")
	}
	if f.String() != "[security]\nloggingEnabled=false\n\n" {
		t.Errorf("render = %q", f.String())
	}
}

func TestResolvePath(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		packaged bool
		want     string
	}{
		{"dev", "linux", false, filepath.Join("/src", "config", "app-config.cfg")},
		{"packaged linux", "linux", true, filepath.Join("/home/testuser", ".axonops-workbench", "config", "app-config.cfg")},
		{"packaged darwin", "darwin", true, filepath.Join("/home/testuser", ".axonops-workbench", "config", "app-config.cfg")},
		{"packaged windows", "windows", true, filepath.Join("/home/testuser", "axonops-workbench", "config", "app-config.cfg")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolvePath(tc.goos, tc.packaged, "/home/testuser", "/src"); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStore_Load(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T) string
		wantErr error
	}{
		{"ok", func(t *testing.T) string { return writeTemp(t, sample) }, nil},
		{"missing file", func(t *testing.T) string { return filepath.Join(t.TempDir(), "none.cfg") }, os.ErrNotExist},
		{"malformed", func(t *testing.T) string { return writeTemp(t, "[a]\nnot a pair\n") }, ErrParse},
		{"no header", func(t *testing.T) string { return writeTemp(t, "k=v\n") }, ErrParse},
		{"path is a directory", func(t *testing.T) string { return t.TempDir() }, errAny},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rl := &recLogger{}
			s := NewStore(tc.setup(t), rl)
			f, err := s.Load(context.Background())
			switch {
			case tc.wantErr == nil:
				if err != nil || f == nil {
					t.Fatalf("unexpected: %v", err)
				}
			case tc.wantErr == errAny:
				if err == nil {
					t.Fatal("expected error")
				}
			case !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if err != nil && (len(rl.logs) < 2 || !strings.HasPrefix(rl.logs[len(rl.logs)-1], "error: ")) {
				t.Errorf("error not logged: %v", rl.logs)
			}
		})
	}
}

var errAny = errors.New("any")

func TestStore_NilLoggerAndCancelledContext(t *testing.T) {
	s := NewStore(writeTemp(t, sample), nil)
	if _, err := s.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Load(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Load err = %v", err)
	}
	if err := s.Set(ctx, "ui", "theme", "dark"); !errors.Is(err, context.Canceled) {
		t.Errorf("Set err = %v", err)
	}
	if err := s.Merge(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("Merge err = %v", err)
	}
	if err := s.Save(ctx, &File{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Save err = %v", err)
	}
}

func TestStore_Save(t *testing.T) {
	t.Run("writes file", func(t *testing.T) {
		p := writeTemp(t, "")
		s := NewStore(p, nil)
		f, _ := Parse(sample)
		if err := s.Save(context.Background(), f); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(p)
		if string(got) != sample {
			t.Errorf("got %q", got)
		}
		entries, _ := os.ReadDir(filepath.Dir(p))
		if len(entries) != 1 {
			t.Errorf("temp files left behind: %v", entries)
		}
	})
	t.Run("nil file", func(t *testing.T) {
		if err := NewStore(writeTemp(t, ""), nil).Save(context.Background(), nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		s := NewStore(filepath.Join(t.TempDir(), "absent", "app-config.cfg"), nil)
		f, _ := Parse(sample)
		if err := s.Save(context.Background(), f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("unwritable directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Skip(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		rl := &recLogger{}
		s := NewStore(filepath.Join(dir, "app-config.cfg"), rl)
		f, _ := Parse(sample)
		if err := s.Save(context.Background(), f); !errors.Is(err, os.ErrPermission) {
			t.Errorf("err = %v", err)
		}
		if len(rl.logs) != 2 {
			t.Errorf("logs = %v", rl.logs)
		}
	})
}

func TestStore_GetSetGetAll(t *testing.T) {
	p := writeTemp(t, "# keep?\n[ui]\ntheme=light\nbase=/x\npath=%(base)s/y\n")
	s := NewStore(p, nil)
	ctx := context.Background()

	got, found, err := s.Get(ctx, "ui", "path")
	if err != nil || !found || got != "/x/y" {
		t.Fatalf("Get = %q %v %v", got, found, err)
	}
	if _, found, err := s.Get(ctx, "ui", "absent"); err != nil || found {
		t.Errorf("absent key: found=%v err=%v", found, err)
	}
	if _, found, err := s.Get(ctx, "absent", "k"); err != nil || found {
		t.Errorf("absent section: found=%v err=%v", found, err)
	}

	if err := s.Set(ctx, "ui", "theme", "dark"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, "nope", "k", "v"); !errors.Is(err, ErrNoSection) {
		t.Errorf("Set missing section err = %v", err)
	}
	all, err := s.GetAll(ctx)
	if err != nil || all["ui"]["theme"] != "dark" || all["ui"]["path"] != "%(base)s/y" {
		t.Fatalf("GetAll = %v, %v", all, err)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "keep?") {
		t.Error("comments are expected to be dropped on write")
	}
}

func TestStore_SetOnMissingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "none.cfg")
	if err := NewStore(p, nil).Set(context.Background(), "a", "k", "v"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("Set must not create the file")
	}
}

func TestStore_ConcurrentSet(t *testing.T) {
	p := writeTemp(t, "[ui]\nseed=1\n")
	s := NewStore(p, nil)
	const n = 40
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.Set(context.Background(), "ui", fmt.Sprintf("k%d", i), "v")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.GetAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(all["ui"]) != n+1 {
		t.Errorf("lost writes: got %d keys, want %d", len(all["ui"]), n+1)
	}
}

func TestStore_Merge(t *testing.T) {
	tests := []struct {
		name    string
		oldText *string
		newText *string
		want    string
		wantErr error
	}{
		{
			name:    "old values win, new keys default, old-only dropped",
			oldText: ptr("[ui]\ntheme=dark\nobsolete=1\n"),
			newText: ptr("[ui]\ntheme=light\nlanguage=en\n[updates]\ncheck=true\n"),
			want:    "[ui]\ntheme=dark\nlanguage=en\n\n[updates]\ncheck=true\n\n",
		},
		{
			name:    "old placeholder is expanded",
			oldText: ptr("[ui]\nbase=/x\ntheme=%(base)s\n"),
			newText: ptr("[ui]\ntheme=light\n"),
			want:    "[ui]\ntheme=/x\n\n",
		},
		{
			name:    "empty old value overrides default",
			oldText: ptr("[ui]\ntheme=\n"),
			newText: ptr("[ui]\ntheme=light\n"),
			want:    "[ui]\ntheme=\n\n",
		},
		{name: "old missing", oldText: nil, newText: ptr(sample), wantErr: os.ErrNotExist},
		{name: "new missing", oldText: ptr(sample), newText: nil, wantErr: os.ErrNotExist},
		{name: "old malformed", oldText: ptr("junk"), newText: ptr(sample), wantErr: ErrParse},
		{name: "new malformed", oldText: ptr(sample), newText: ptr("[a]\njunk"), wantErr: ErrParse},
		{name: "bad old placeholder", oldText: ptr("[ui]\ntheme=%(x)s\n"), newText: ptr("[ui]\ntheme=light\n"), wantErr: ErrInterpolation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			oldP, newP := filepath.Join(dir, "old.cfg"), filepath.Join(dir, "new.cfg")
			var oldBefore []byte
			if tc.oldText != nil {
				_ = os.WriteFile(oldP, []byte(*tc.oldText), 0o644)
				oldBefore = []byte(*tc.oldText)
			}
			if tc.newText != nil {
				_ = os.WriteFile(newP, []byte(*tc.newText), 0o644)
			}
			rl := &recLogger{}
			err := NewStore(oldP, rl).Merge(context.Background(), newP)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			got, _ := os.ReadFile(oldP)
			if tc.wantErr != nil {
				if string(got) != string(oldBefore) {
					t.Error("failed merge modified the old file")
				}
				if len(rl.logs) != 1 {
					t.Errorf("logs = %v", rl.logs)
				}
				return
			}
			if string(got) != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func ptr(s string) *string { return &s }
