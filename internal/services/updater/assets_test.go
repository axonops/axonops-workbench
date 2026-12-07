package updater

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testVersion = "2.0.0-rc1"

// manifest reads the release file names from packaging/assets.txt.
func manifest(t *testing.T) (all []string, required []string) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "..", "packaging", "assets.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		name := strings.ReplaceAll(fields[1], "@VERSION@", testVersion)
		all = append(all, name)
		if fields[0] == "required" {
			required = append(required, name)
		}
	}
	if len(all) == 0 {
		t.Fatal("no names in assets.txt")
	}
	return all, required
}

// pick is the update dialog's choice (renderer/js/init.js, the block that
// builds the asset list): names are lower-cased with spaces removed; the
// platform word must appear and "sha256" must not; the architecture words are
// then applied, and dropped again when they leave nothing.
func pick(names []string, platform, arch string) []string {
	min := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	archs := []string{arch}
	if arch == "x64" {
		archs = []string{"x64", "amd64"}
	}
	var byPlatform, byArch []string
	for _, n := range names {
		if strings.Contains(min(n), platform) && !strings.Contains(strings.ToLower(n), "sha256") {
			byPlatform = append(byPlatform, n)
		}
	}
	for _, n := range byPlatform {
		for _, a := range archs {
			if strings.Contains(min(n), a) {
				byArch = append(byArch, n)
				break
			}
		}
	}
	if len(byArch) == 0 {
		return byPlatform
	}
	return byArch
}

func TestReleaseAssetNamesPassTheUpdaterRules(t *testing.T) {
	all, _ := manifest(t)
	var offered []releaseAsset
	for _, n := range all {
		offered = append(offered, releaseAsset{Name: n, Size: 1})
	}
	kept := cleanAssets("v"+testVersion, offered)
	if len(kept) != len(all) {
		have := map[string]bool{}
		for _, a := range kept {
			have[a.Name] = true
		}
		for _, n := range all {
			if !have[n] {
				t.Errorf("cleanAssets drops release file %q", n)
			}
		}
	}
}

func TestUpdateDialogOffersAnInstallerPerPlatform(t *testing.T) {
	all, _ := manifest(t)
	for _, tc := range []struct {
		platform, arch string // as the renderer names them: linux, mac, win; x64, arm64
		want           []string
	}{
		{"linux", "x64", []string{"-linux-amd64.deb", "-linux-x64.tar.gz"}},
		{"linux", "arm64", []string{"-linux-arm64.deb", "-linux-arm64.tar.gz"}},
		{"mac", "arm64", []string{"-mac-arm64.zip", "-mac-arm64.dmg", "-mac-arm64.pkg"}},
		{"mac", "x64", []string{"-mac-x64.zip", "-mac-x64.dmg", "-mac-x64.pkg"}},
		{"win", "x64", []string{"-win-x64.exe", "-win-x64.msi"}},
	} {
		got := strings.Join(pick(all, tc.platform, tc.arch), "\n")
		for _, w := range tc.want {
			if !strings.Contains(got, testVersion+w) {
				t.Errorf("%s/%s: %s not offered; got:\n%s", tc.platform, tc.arch, w, got)
			}
		}
		// Checksums, the SBOMs and other platforms' files stay out.
		for _, n := range pick(all, tc.platform, tc.arch) {
			if strings.Contains(n, "sha256") || strings.HasPrefix(n, "sbom") || strings.Contains(n, "SHA256SUMS") {
				t.Errorf("%s/%s: %s should not be offered", tc.platform, tc.arch, n)
			}
		}
	}
	// The arm64 and x64 lists do not mix.
	for _, platform := range []string{"linux", "mac"} {
		for _, n := range pick(all, platform, "arm64") {
			if strings.Contains(n, "amd64") || strings.Contains(n, "x64") {
				t.Errorf("%s/arm64 is offered %s", platform, n)
			}
		}
	}
	for _, n := range pick(all, "mac", "x64") {
		if strings.Contains(n, "arm64") {
			t.Errorf("mac/x64 is offered %s", n)
		}
	}
	// The rpm names (x86_64, aarch64) match neither architecture word, as in
	// the Electron release: they are not offered when other files match.
	for _, n := range pick(all, "linux", "x64") {
		if strings.HasSuffix(n, ".rpm") {
			t.Errorf("rpm offered for linux/x64 (%s): the architecture rule changed, update docs/go-packaging.md", n)
		}
	}
}

// check-assets.sh is what the release workflow runs on the files it is about
// to upload; this keeps it and the manifest in step.
func TestCheckAssetsScript(t *testing.T) {
	_, required := manifest(t)
	script := filepath.Join("..", "..", "..", "scripts", "check-assets.sh")
	run := func(dir string) error {
		return exec.Command("bash", script, dir, "v"+testVersion).Run()
	}
	dir := t.TempDir()
	for _, n := range required {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(dir); err != nil {
		t.Fatalf("complete folder rejected: %v", err)
	}
	// An optional entry may be absent or present.
	optManifest := filepath.Join(t.TempDir(), "assets.txt")
	if err := os.WriteFile(optManifest, []byte("required a-"+testVersion+".bin\noptional b-@VERSION@.bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	optDir := t.TempDir()
	os.WriteFile(filepath.Join(optDir, "a-"+testVersion+".bin"), nil, 0o644)
	runWith := func() error {
		return exec.Command("bash", script, optDir, "v"+testVersion, optManifest).Run()
	}
	if err := runWith(); err != nil {
		t.Fatalf("absent optional file rejected: %v", err)
	}
	os.WriteFile(filepath.Join(optDir, "b-"+testVersion+".bin"), nil, 0o644)
	if err := runWith(); err != nil {
		t.Fatalf("present optional file rejected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AxonOps.Workbench-"+testVersion+"-windows-x64.exe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if run(dir) == nil {
		t.Error("a renamed file was accepted")
	}
	os.Remove(filepath.Join(dir, "AxonOps.Workbench-"+testVersion+"-windows-x64.exe"))
	os.Remove(filepath.Join(dir, "sbom.spdx.json"))
	if run(dir) == nil {
		t.Error("a missing required file was accepted")
	}
}
