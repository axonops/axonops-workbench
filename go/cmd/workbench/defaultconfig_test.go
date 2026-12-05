package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
)

func writeDefaultsTo(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "defaults.cfg")
	if err := os.WriteFile(p, defaultConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// The embedded file is a copy of the one the Electron app ships, which the Go
// build cannot embed from outside its module. Every section and key must be
// the same; only the values the first start decides differ.
func TestDefaultConfig_FollowsTheSourceTree(t *testing.T) {
	src, err := config.ReadFile(filepath.Join("..", "..", "..", "config", "app-config.cfg"))
	if err != nil {
		t.Skipf("no source tree beside the module: %v", err)
	}
	mine, err := config.ReadFile(writeDefaultsTo(t))
	if err != nil {
		t.Fatal(err)
	}
	keys := func(f *config.File) map[string]string {
		out := map[string]string{}
		for _, sec := range f.Sections() {
			items, err := f.Items(sec)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range items {
				out[sec+"."+it.Key] = it.Value
			}
		}
		return out
	}
	want, got := keys(src), keys(mine)
	free := map[string]bool{"security.loggingEnabled": true, "security.cassandraCopyrightAcknowledged": true}
	for k, v := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("default is missing %s", k)
			continue
		}
		if !free[k] && g != v {
			t.Errorf("%s = %q, source tree has %q", k, g, v)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("default has %s, source tree does not", k)
		}
	}
}

func TestDefaultConfig_FirstStartValues(t *testing.T) {
	f, err := config.ReadFile(writeDefaultsTo(t))
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[[2]string]string{
		{"security", "cassandraCopyrightAcknowledged"}: "false",
		{"security", "loggingEnabled"}:                 "false",
		{"ui", "language"}:                             "en",
	} {
		if v, ok, _ := f.Get(k[0], k[1]); !ok || v != want {
			t.Errorf("%v = %q (%v), want %q", k, v, ok, want)
		}
	}
}

func TestSeedConfig_CreatesOnceAndKeepsAcknowledgement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "app-config.cfg")
	if err := ensureConfigDir(path); err != nil {
		t.Fatal(err)
	}
	st := config.NewStore(path, nil)
	seedConfig(context.Background(), st)
	if err := st.Set(context.Background(), "security", "cassandraCopyrightAcknowledged", "true"); err != nil {
		t.Fatal(err)
	}
	// The next launch finds the file and leaves the acknowledgement alone.
	seedConfig(context.Background(), st)
	if v, _, _ := st.Get(context.Background(), "security", "cassandraCopyrightAcknowledged"); v != "true" {
		t.Fatalf("acknowledged = %q after the second start", v)
	}
}
