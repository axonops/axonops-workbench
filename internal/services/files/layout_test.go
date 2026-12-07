package files

import (
	"path/filepath"
	"testing"
)

func TestDefaultRoots(t *testing.T) {
	byName := func(rs []RootSpec) map[string]RootSpec {
		m := map[string]RootSpec{}
		for _, r := range rs {
			m[r.Name] = r
		}
		return m
	}
	t.Run("packaged unix", func(t *testing.T) {
		rs := byName(DefaultRoots("linux", true, "/src", "/home/u", "/home/u/.config/AxonOps Workbench/logs", "/tmp/x"))
		want := map[string]string{
			RootWorkspaces:    "/home/u/.axonops-workbench/data/workspaces",
			RootLocalClusters: "/home/u/.axonops-workbench/data/localclusters",
			RootInternalData:  "/home/u/.axonops-workbench/internal_data",
			RootLogs:          "/home/u/.config/AxonOps Workbench/logs",
			RootTemp:          "/tmp/x",
		}
		for n, dir := range want {
			if rs[n].Dir != filepath.FromSlash(dir) {
				t.Errorf("%s = %q, want %q", n, rs[n].Dir, dir)
			}
		}
		if !rs[RootLogs].ReadOnly || rs[RootWorkspaces].ReadOnly || len(rs[RootInternalData].Suffixes) != 1 {
			t.Errorf("flags: %+v", rs)
		}
	})
	t.Run("windows packaged has no leading dot", func(t *testing.T) {
		rs := byName(DefaultRoots("windows", true, "", `C:\Users\u`, "", ""))
		if got, want := rs[RootWorkspaces].Dir, filepath.Join(`C:\Users\u`, "axonops-workbench", "data", "workspaces"); got != want {
			t.Errorf("workspaces = %q, want %q", got, want)
		}
		if _, ok := rs[RootLogs]; ok {
			t.Error("logs root without a folder")
		}
		if _, ok := rs[RootTemp]; ok {
			t.Error("temp root without a folder")
		}
	})
	t.Run("development uses the source tree", func(t *testing.T) {
		rs := byName(DefaultRoots("linux", false, "/src", "/home/u", "/src/data/logging", ""))
		if got, want := rs[RootWorkspaces].Dir, filepath.FromSlash("/src/data/workspaces"); got != want {
			t.Errorf("workspaces = %q, want %q", got, want)
		}
		if got, want := rs[RootInternalData].Dir, filepath.FromSlash("/src/internal_data"); got != want {
			t.Errorf("internalData = %q, want %q", got, want)
		}
	})
	t.Run("config folder is not a root", func(t *testing.T) {
		for _, r := range DefaultRoots("linux", true, "/src", "/home/u", "/l", "/t") {
			if filepath.Base(r.Dir) == "config" || filepath.Base(filepath.Dir(r.Dir)) == "config" {
				t.Errorf("root %s exposes config/", r.Name)
			}
		}
	})
}
