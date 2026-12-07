package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

const upgradeDefaults = "[security]\nloggingEnabled=false\ncassandraCopyrightAcknowledged=false\n\n" +
	"[ui]\ntheme=light\nlanguage=en\n\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n\n[updates]\ncheckForUpdates=true\n"

func upgrade(t *testing.T, existing string, mode os.FileMode) (path string, n int, err error, log *recLogger) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "app-config.cfg")
	if existing != "\x00absent" {
		if err := os.WriteFile(path, []byte(existing), mode); err != nil {
			t.Fatal(err)
		}
	}
	log = &recLogger{}
	n, err = NewStore(path, log).Upgrade(context.Background(), []byte(upgradeDefaults))
	return path, n, err, log
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpgrade_AddsMissingKeysAndKeepsEverythingElse(t *testing.T) {
	old := "# my settings\n[security]\nloggingEnabled=true\n; keep\ncassandraCopyrightAcknowledged=true\n\n" +
		"[ui]\ntheme=dark\nlanguage=fr\n\n[features]\npreviewBlob=false\n"
	path, n, err, _ := upgrade(t, old, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	want := "# my settings\n[security]\nloggingEnabled=true\n; keep\ncassandraCopyrightAcknowledged=true\n\n" +
		"[ui]\ntheme=dark\nlanguage=fr\n\n[features]\npreviewBlob=false\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n" +
		"\n[updates]\ncheckForUpdates=true\n\n"
	if got := read(t, path); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
	if n != 3 {
		t.Errorf("added %d, want 3", n)
	}
}

func TestUpgrade_ExistingValuesAreNeverOverwritten(t *testing.T) {
	old := "[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\n[ui]\ntheme=dark\nlanguage=de\n" +
		"[features]\npreviewBlob=false\naxonOpsIntegration=false\ncqlSnippetsAuthorName=Me\n[updates]\ncheckForUpdates=false\n"
	path, n, err, _ := upgrade(t, old, 0o600)
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if got := read(t, path); got != old {
		t.Fatalf("a complete file was rewritten:\n%q", got)
	}
}

func TestUpgrade_ACompleteFileIsNotWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	if err := os.WriteFile(path, []byte(upgradeDefaults), 0o640); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	n, err := NewStore(path, nil).Upgrade(context.Background(), []byte(upgradeDefaults))
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Error("the file was replaced although nothing was missing")
	}
	if runtime.GOOS != "windows" && after.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %o", after.Mode().Perm())
	}
}

func TestUpgrade_ValuesOfExistingKeysThatAreEmptyCountAsPresent(t *testing.T) {
	old := "[features]\npreviewBlob=\naxonOpsIntegration=\ncqlSnippetsAuthorName=\n"
	path, _, err, _ := upgrade(t, old, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := ReadFile(path)
	for _, k := range []string{"previewBlob", "axonOpsIntegration"} {
		if v, _ := cfg.Raw("features", k); v != "" {
			t.Errorf("%s = %q, an empty value was replaced by the default", k, v)
		}
	}
}

func TestUpgrade_FileModeIs0600AndNoTempIsLeft(t *testing.T) {
	path, n, err, _ := upgrade(t, "[security]\nloggingEnabled=true\n", 0o644)
	if err != nil || n == 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %o", st.Mode().Perm())
		}
	}
	if left, _ := filepath.Glob(path + ".*.tmp"); len(left) != 0 {
		t.Errorf("leftover %v", left)
	}
}

func TestUpgrade_TextShapes(t *testing.T) {
	cases := []struct {
		name, old, want string
	}{
		{"empty file", "", upgradeDefaults + "\n"},
		{
			"no final newline",
			"[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true",
			"",
		},
		{
			"crlf",
			"[security]\r\nloggingEnabled=true\r\ncassandraCopyrightAcknowledged=true\r\n\r\n[ui]\r\ntheme=dark\r\nlanguage=en\r\n\r\n[features]\r\npreviewBlob=true\r\n\r\n[updates]\r\ncheckForUpdates=true\r\n",
			"[security]\r\nloggingEnabled=true\r\ncassandraCopyrightAcknowledged=true\r\n\r\n[ui]\r\ntheme=dark\r\nlanguage=en\r\n\r\n[features]\r\npreviewBlob=true\r\naxonOpsIntegration=true\r\ncqlSnippetsAuthorName=\r\n\r\n[updates]\r\ncheckForUpdates=true\r\n",
		},
		{
			"last section missing keys and no final newline",
			"[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]",
			"[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
		},
		{
			"keys with a colon separator and a comment after the last key",
			"[security]\nloggingEnabled: true\ncassandraCopyrightAcknowledged: true\n# trailing\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
			"",
		},
		{
			"an empty section gets its keys",
			"[security]\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
			"[security]\nloggingEnabled=false\ncassandraCopyrightAcknowledged=false\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
		},
		{
			"a section that appears twice is completed where it counts, the last copy",
			"[ui]\ntheme=dark\n[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\n[ui]\nlanguage=fr\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
			"[ui]\ntheme=dark\n[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\n[ui]\nlanguage=fr\ntheme=light\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
		},
		{
			"keys the release no longer knows are kept",
			"[security]\nloggingEnabled=true\ncassandraCopyrightAcknowledged=true\nretired=1\n[old]\nx=1\n[ui]\ntheme=dark\nlanguage=en\n[features]\npreviewBlob=true\naxonOpsIntegration=true\ncqlSnippetsAuthorName=\n[updates]\ncheckForUpdates=true\n",
			"",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, _, err, _ := upgrade(t, c.old, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			got := read(t, path)
			want := c.want
			if want == "" {
				want = c.old // checked below by content
			}
			if c.want != "" && got != want {
				t.Fatalf("got\n%q\nwant\n%q", got, want)
			}
			// Whatever the shape: the result parses, holds every default key,
			// and keeps every key and value that was there.
			cfg, err := Parse(got)
			if err != nil {
				t.Fatalf("result does not parse: %v\n%q", err, got)
			}
			def, _ := Parse(upgradeDefaults)
			for _, sec := range def.sections {
				for _, k := range sec.keys {
					if _, ok := cfg.Raw(sec.name, k); !ok {
						t.Errorf("[%s] %s is missing", sec.name, k)
					}
				}
			}
			oldCfg, _ := Parse(c.old)
			for _, sec := range oldCfg.sections {
				for _, k := range sec.keys {
					a, _ := oldCfg.Raw(sec.name, k)
					if b, ok := cfg.Raw(sec.name, k); !ok || a != b {
						t.Errorf("[%s] %s: %q became %q", sec.name, k, a, b)
					}
				}
			}
			// Every line that was there is still there, in the same order.
			nl := physicalLines(got)
			k := 0
			for _, ol := range physicalLines(c.old) {
				for k < len(nl) && nl[k].body != ol.body {
					k++
				}
				if k == len(nl) {
					t.Fatalf("the line %q was lost or moved:\n%q", ol.body, got)
				}
				k++
			}
		})
	}
}

func TestUpgrade_ARunIsIdempotent(t *testing.T) {
	path, _, err, _ := upgrade(t, "[security]\nloggingEnabled=true\n", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	first := read(t, path)
	n, err := NewStore(path, nil).Upgrade(context.Background(), []byte(upgradeDefaults))
	if err != nil || n != 0 || read(t, path) != first {
		t.Fatalf("second run: n=%d err=%v", n, err)
	}
}

func TestUpgrade_AFileThatDoesNotParseIsLeftAlone(t *testing.T) {
	for _, old := range []string{
		"loggingEnabled=true\n",           // outside any section
		"[security]\nno separator here\n", // no separator
		"[security]\n   \n",               // whitespace-only line
		"[security]\nloggingEnabled=\xff\xfe\n",
	} {
		path, n, err, log := upgrade(t, old, 0o644)
		if err == nil || n != 0 {
			t.Errorf("%q: n=%d err=%v", old, n, err)
		}
		if got := read(t, path); got != old {
			t.Errorf("%q was rewritten as %q", old, got)
		}
		if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o644 {
			t.Errorf("mode changed to %o", st.Mode().Perm())
		}
		if strings.Contains(err.Error(), "no separator here") {
			t.Errorf("the error quotes the file: %v", err)
		}
		_ = log
	}
}

func TestUpgrade_MissingFileIsAnErrorAndCreatesNothing(t *testing.T) {
	path, n, err, _ := upgrade(t, "\x00absent", 0)
	if err == nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, serr := os.Stat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("a file appeared: %v", serr)
	}
}

func TestUpgrade_DefaultsThatDoNotParseChangeNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	_ = os.WriteFile(path, []byte("[ui]\ntheme=dark\n"), 0o600)
	if _, err := NewStore(path, nil).Upgrade(context.Background(), []byte("orphan=1\n")); err == nil {
		t.Fatal("defaults outside a section were accepted")
	}
	if read(t, path) != "[ui]\ntheme=dark\n" {
		t.Error("the file changed")
	}
}

func TestUpgrade_TooLargeAFileIsRefused(t *testing.T) {
	big := "[ui]\ntheme=" + strings.Repeat("x", maxFileBytes) + "\n"
	path, n, err, _ := upgrade(t, big, 0o600)
	if err == nil || n != 0 || read(t, path) != big {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestUpgrade_CanceledContextDoesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	_ = os.WriteFile(path, []byte("[ui]\ntheme=dark\n"), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewStore(path, nil).Upgrade(ctx, []byte(upgradeDefaults)); err == nil {
		t.Fatal("canceled upgrade succeeded")
	}
	if read(t, path) != "[ui]\ntheme=dark\n" {
		t.Error("the file changed")
	}
}

func TestUpgrade_ASymlinkedConfigIsWrittenThrough(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "real.cfg")
	link := filepath.Join(dir, "app-config.cfg")
	_ = os.WriteFile(real, []byte("[ui]\ntheme=dark\n"), 0o600)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(link, nil).Upgrade(context.Background(), []byte(upgradeDefaults)); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced by a file")
	}
	if !strings.Contains(read(t, real), "language=en") || !strings.Contains(read(t, real), "theme=dark") {
		t.Errorf("target = %q", read(t, real))
	}
}

func TestUpgrade_LogsTheCountAndNoValue(t *testing.T) {
	_, n, err, log := upgrade(t, "[ui]\ntheme=secret-theme-value\n", 0o600)
	if err != nil || n == 0 {
		t.Fatal(n, err)
	}
	all := strings.Join(log.logs, "\n")
	if !strings.Contains(all, "Add ") || strings.Contains(all, "secret-theme-value") {
		t.Errorf("log = %q", all)
	}
}

func TestUpgrade_ConcurrentCallsEndWithAWholeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	_ = os.WriteFile(path, []byte("[security]\nloggingEnabled=true\n"), 0o600)
	s := NewStore(path, nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = s.Upgrade(context.Background(), []byte(upgradeDefaults))
		}()
	}
	wg.Wait()
	cfg, err := ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := cfg.Raw("security", "loggingEnabled"); v != "true" {
		t.Errorf("loggingEnabled = %q", v)
	}
	if _, ok := cfg.Raw("updates", "checkForUpdates"); !ok {
		t.Error("defaults not added")
	}
	if strings.Count(read(t, path), "[updates]") != 1 {
		t.Errorf("file = %q", read(t, path))
	}
}
