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

const seedDefaults = "[security]\nloggingEnabled=false\ncassandraCopyrightAcknowledged=false\n\n[ui]\nlanguage=en\n"

func TestSeed_WritesTheDefaultsWhenThereIsNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	log := &recLogger{}
	s := NewStore(path, log)
	created, err := s.Seed(context.Background(), []byte(seedDefaults))
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	v, found, err := s.Get(context.Background(), "security", "cassandraCopyrightAcknowledged")
	if err != nil || !found || v != "false" {
		t.Fatalf("acknowledged = %q %v %v", v, found, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %o", st.Mode().Perm())
		}
	}
	// The acknowledgement can now be written, which a missing file refused.
	if err := s.Set(context.Background(), "security", "cassandraCopyrightAcknowledged", "true"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := s.Get(context.Background(), "security", "cassandraCopyrightAcknowledged"); v != "true" {
		t.Fatalf("acknowledged after Set = %q", v)
	}
	// No temp file is left.
	left, _ := filepath.Glob(path + ".*.tmp")
	if len(left) != 0 {
		t.Errorf("leftover %v", left)
	}
}

func TestSeed_NeverReplacesWhatIsThere(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"a file": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("[ui]\ntheme=dark\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"an empty file": func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a malformed file": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("junk\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a dangling symlink": func(t *testing.T, path string) {
			if err := os.Symlink(filepath.Join(filepath.Dir(path), "nowhere"), path); err != nil {
				t.Skip("no symlinks")
			}
		},
		"a folder": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, make := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app-config.cfg")
			make(t, path)
			before, _ := os.Lstat(path)
			created, err := NewStore(path, nil).Seed(context.Background(), []byte(seedDefaults))
			if err != nil || created {
				t.Fatalf("created=%v err=%v", created, err)
			}
			after, aerr := os.Lstat(path)
			if aerr != nil || !os.SameFile(before, after) || before.Size() != after.Size() {
				t.Fatalf("the entry changed: %v", aerr)
			}
			left, _ := filepath.Glob(path + ".*.tmp")
			if len(left) != 0 {
				t.Errorf("leftover %v", left)
			}
		})
	}
}

func TestSeed_RefusesDefaultsThatDoNotParse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	_, err := NewStore(path, nil).Seed(context.Background(), []byte("key=before any section\n"))
	if !errors.Is(err, ErrParse) {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Lstat(path); !os.IsNotExist(serr) {
		t.Fatal("a file was written")
	}
}

func TestSeed_CanceledAndMissingFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewStore(path, nil).Seed(ctx, []byte(seedDefaults)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	missing := filepath.Join(t.TempDir(), "no", "such", "app-config.cfg")
	log := &recLogger{}
	created, err := NewStore(missing, log).Seed(context.Background(), []byte(seedDefaults))
	if err == nil || created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if strings.Contains(err.Error(), filepath.Dir(missing)) {
		t.Errorf("the error carries the path: %v", err)
	}
	if len(log.logs) != 1 || !strings.HasPrefix(log.logs[0], "error:") {
		t.Errorf("logs %v", log.logs)
	}
}

func TestSeed_ConcurrentStartsEndWithOneFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-config.cfg")
	var wg sync.WaitGroup
	var mu sync.Mutex
	made := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Separate stores: the mutex of one cannot help.
			created, err := NewStore(path, nil).Seed(context.Background(), []byte(seedDefaults))
			if err != nil {
				t.Error(err)
			}
			if created {
				mu.Lock()
				made++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if made != 1 {
		t.Fatalf("%d starts created the file", made)
	}
	if _, err := ReadFile(path); err != nil {
		t.Fatal(err)
	}
}
