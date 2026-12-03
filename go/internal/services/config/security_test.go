package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const settingsFile = "[security]\nloggingEnabled=false\ncassandraCopyrightAcknowledged=false\n\n" +
	"[ui]\ntheme=light\nlanguage=en\n\n[limit]\nsessions=10\nsandbox=1\ninsertBlobSize=1MB\n\n" +
	"[sshtunnel]\nreadyTimeout=60000\n\n[features]\ncqlSnippetsAuthorName=\ncontainersManagementTool=docker\nlocalClusters=true\n\n" +
	"[updates]\ncheckForUpdates=true\n\n[containersManagementToolsPaths]\npodman=\ndocker=\n\n"

func exportedMethods(v any) []string {
	t := reflect.TypeOf(v)
	var names []string
	for i := 0; i < t.NumMethod(); i++ {
		names = append(names, t.Method(i).Name)
	}
	slices.Sort(names)
	return names
}

func TestService_BoundSurface(t *testing.T) {
	want := []string{"Get", "GetAll", "Set", "SetMany"}
	if got := exportedMethods(&Service{}); !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
}

func TestFile_Interpolation_Bounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("[a]\nk0=x\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "k%d=%%(k%d)s%%(k%d)s\n", i, i-1, i-1)
	}
	b.WriteString("long=" + strings.Repeat("y", maxExpandedLen+1) + "\n")
	b.WriteString("ref=%(long)s\n")
	f, err := Parse(b.String())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"k40", "k30", "long", "ref"} {
		t.Run(key, func(t *testing.T) {
			done := make(chan error, 1)
			go func() { _, _, err := f.Get("a", key); done <- err }()
			select {
			case err := <-done:
				if !errors.Is(err, ErrInterpolation) {
					t.Fatalf("err = %v, want ErrInterpolation", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("expansion did not stop")
			}
		})
	}
	if v, _, err := f.Get("a", "k8"); err != nil || len(v) != 1<<8 {
		t.Errorf("a legitimate expansion was refused: len=%d err=%v", len(v), err)
	}
}

func TestParse_ErrorsCarryNoContent(t *testing.T) {
	for _, in := range []string{"[a]\nhunter2-secret-token\n", "hunter2-secret-token=1\n"} {
		_, err := Parse(in)
		if !errors.Is(err, ErrParse) {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "line ") {
			t.Errorf("error %q must name the line number but not its content", err)
		}
	}
}

func newSettingsService(t *testing.T, content string) (*Service, string) {
	t.Helper()
	p := writeTemp(t, content)
	return NewService(NewStore(p, nil)), p
}

func TestService_Set_Allowlist(t *testing.T) {
	toolDir := t.TempDir()
	tests := []struct {
		name             string
		section, key, in string
		wantErr          error
	}{
		{"bool true", "updates", "checkForUpdates", "true", nil},
		{"bool false", "security", "loggingEnabled", "false", nil},
		{"bool not a bool", "security", "loggingEnabled", "yes", ErrInvalid},
		{"bool empty", "features", "localClusters", "", ErrInvalid},
		{"enum ok", "features", "containersManagementTool", "podman", nil},
		{"enum none", "features", "containersManagementTool", "none", nil},
		{"enum unknown", "features", "containersManagementTool", "/bin/sh", ErrInvalid},
		{"int ok", "limit", "sessions", "25", nil},
		{"int zero", "limit", "sessions", "0", ErrInvalid},
		{"int too big", "limit", "sandbox", "1001", ErrInvalid},
		{"int not canonical", "limit", "sandbox", "007", ErrInvalid},
		{"int text", "limit", "sandbox", "many", ErrInvalid},
		{"language ok", "ui", "language", "en", nil},
		{"language regional", "ui", "language", "zh-Hans", nil},
		{"language traversal", "ui", "language", "../../x", ErrInvalid},
		{"author name ok", "features", "cqlSnippetsAuthorName", "Test User", nil},
		{"author name empty", "features", "cqlSnippetsAuthorName", "", nil},
		{"author name too long", "features", "cqlSnippetsAuthorName", strings.Repeat("a", 129), ErrInvalid},
		{"author name control", "features", "cqlSnippetsAuthorName", "a\x07b", ErrInvalid},
		{"author name placeholder", "features", "cqlSnippetsAuthorName", "%(x)s", ErrInvalid},
		{"copyright true", "security", "cassandraCopyrightAcknowledged", "true", nil},
		{"copyright cannot be reset", "security", "cassandraCopyrightAcknowledged", "false", ErrInvalid},
		{"tool path empty", "containersManagementToolsPaths", "docker", "", nil},
		{"tool path folder", "containersManagementToolsPaths", "docker", toolDir, nil},
		{"tool path list", "containersManagementToolsPaths", "podman", toolDir + "||" + toolDir, nil},
		{"tool path relative", "containersManagementToolsPaths", "docker", "bin", ErrInvalid},
		{"tool path missing", "containersManagementToolsPaths", "docker", filepath.Join(toolDir, "nope"), ErrInvalid},
		{"tool path is a file", "containersManagementToolsPaths", "docker", writeTemp(t, "x"), ErrInvalid},
		{"tool path quote", "containersManagementToolsPaths", "docker", toolDir + `"; touch /x; "`, ErrInvalid},
		{"tool path dollar", "containersManagementToolsPaths", "docker", "$HOME", ErrInvalid},
		{"tool path too many", "containersManagementToolsPaths", "docker", strings.Repeat(toolDir+"|", 17), ErrInvalid},
		{"unknown tool", "containersManagementToolsPaths", "evil", toolDir, ErrNotAllowed},
		{"read-only theme", "ui", "theme", "dark", ErrNotAllowed},
		{"read-only ssh", "sshtunnel", "readyTimeout", "1", ErrNotAllowed},
		{"read-only blob size", "limit", "insertBlobSize", "1GB", ErrNotAllowed},
		{"unknown key in known section", "updates", "feedURL", "http://evil.test", ErrNotAllowed},
		{"unknown section", "sidebar", "x", "y", ErrNotAllowed},
		{"bad key syntax", "ui", "a=b", "y", ErrNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, p := newSettingsService(t, settingsFile)
			err := svc.Set(context.Background(), tc.section, tc.key, tc.in)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if got, _, _ := svc.Get(context.Background(), tc.section, tc.key); got != tc.in {
					t.Errorf("stored %q, want %q", got, tc.in)
				}
				return
			}
			if err != tc.wantErr {
				t.Fatalf("err = %v, want exactly %v", err, tc.wantErr)
			}
			if got, _ := os.ReadFile(p); string(got) != settingsFile {
				t.Error("a rejected Set changed the file")
			}
		})
	}
}

func TestService_Set_AllowedKeyInMissingSection(t *testing.T) {
	svc, _ := newSettingsService(t, "[ui]\nlanguage=en\n")
	if err := svc.Set(context.Background(), "updates", "autoUpdate", "true"); err != ErrNoSection {
		t.Errorf("err = %v, want ErrNoSection", err)
	}
}

func TestService_ErrorsHideDetail(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone.cfg")
	malformed := filepath.Join(dir, "bad.cfg")
	if err := os.WriteFile(malformed, []byte("[a]\nhunter2-secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cyc := filepath.Join(dir, "cyc.cfg")
	if err := os.WriteFile(cyc, []byte("[a]\nk=%(k)s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		run  func() error
		want error
	}{
		{"get missing file", func() error { _, _, e := NewService(NewStore(missing, nil)).Get(ctx, "a", "k"); return e }, ErrUnavailable},
		{"get all missing file", func() error { _, e := NewService(NewStore(missing, nil)).GetAll(ctx); return e }, ErrUnavailable},
		{"get malformed", func() error { _, _, e := NewService(NewStore(malformed, nil)).Get(ctx, "a", "k"); return e }, ErrParse},
		{"get cycle", func() error { _, _, e := NewService(NewStore(cyc, nil)).Get(ctx, "a", "k"); return e }, ErrInterpolation},
		{"set missing file", func() error {
			return NewService(NewStore(missing, nil)).Set(ctx, "updates", "autoUpdate", "true")
		}, ErrUnavailable},
		{"set on a directory", func() error {
			return NewService(NewStore(dir, nil)).Set(ctx, "updates", "autoUpdate", "true")
		}, ErrUnavailable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err != tc.want {
				t.Fatalf("err = %v, want exactly %v", err, tc.want)
			}
			if strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error %q leaks a path or file content", err)
			}
		})
	}
}

func TestStore_ErrorsKeepSentinelsButNotPaths(t *testing.T) {
	dir := t.TempDir()
	_, err := NewStore(filepath.Join(dir, "gone.cfg"), nil).Load(context.Background())
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want ErrNotExist", err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Errorf("error %q contains the path", err)
	}
}

func TestStore_Log_DoesNotContainFileContent(t *testing.T) {
	p := writeTemp(t, "[a]\nhunter2-secret-token\n")
	rl := &recLogger{}
	_, _ = NewStore(p, rl).Load(context.Background())
	for _, l := range rl.logs {
		if strings.Contains(l, "hunter2") || strings.Contains(l, filepath.Dir(p)) {
			t.Errorf("log line %q leaks content or path", l)
		}
	}
}

func TestWriteFile_Permissions(t *testing.T) {
	f, _ := Parse(sample)
	t.Run("new file is private", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "app-config.cfg")
		if err := WriteFile(p, f); err != nil {
			t.Fatal(err)
		}
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", st.Mode().Perm())
		}
	})
	t.Run("existing mode is preserved", func(t *testing.T) {
		p := writeTemp(t, "[a]\nk=v\n")
		if err := os.Chmod(p, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := WriteFile(p, f); err != nil {
			t.Fatal(err)
		}
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o640 {
			t.Errorf("mode = %v, want 0640", st.Mode().Perm())
		}
	})
}

func TestWriteFile_SymlinkIsHonoured(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real", "app-config.cfg")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("[a]\nk=old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "app-config.cfg")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	f, _ := Parse("[a]\nk=new\n")
	if err := WriteFile(link, f); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v %v", st, err)
	}
	if got, _ := os.ReadFile(real); string(got) != "[a]\nk=new\n\n" {
		t.Errorf("target = %q", got)
	}
}

func TestStore_SweepStaleTemp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app-config.cfg")
	if err := os.WriteFile(p, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "app-config.cfg.123.tmp")
	fresh := filepath.Join(dir, "app-config.cfg.456.tmp")
	other := filepath.Join(dir, "other.cfg.789.tmp")
	for _, f := range []string{stale, fresh, other} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	for _, f := range []string{stale, other} {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	n, err := NewStore(p, nil).SweepStaleTemp()
	if err != nil || n != 1 {
		t.Fatalf("removed %d, err %v", n, err)
	}
	for f, wantExists := range map[string]bool{stale: false, fresh: true, other: true, p: true} {
		if _, err := os.Stat(f); (err == nil) != wantExists {
			t.Errorf("%s exists = %v, want %v", filepath.Base(f), err == nil, wantExists)
		}
	}
}

func TestWriteFile_DanglingSymlinkIsNotReplaced(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "app-config.cfg")
	if err := os.Symlink(filepath.Join(dir, "missing.cfg"), link); err != nil {
		t.Skip(err)
	}
	f, _ := Parse("[a]\nk=v\n")
	if err := WriteFile(link, f); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want ErrNotExist", err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the dangling symlink was replaced: %v %v", st, err)
	}
}
