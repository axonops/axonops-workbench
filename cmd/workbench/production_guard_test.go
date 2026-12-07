package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The production tag must not combine with dev or probe: the build fails at
// compile time. Needs the go tool and the native webview packages; skipped
// when the build cannot get as far as the guard.
func TestProductionTag_RefusesDevAndProbe(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the app")
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not found")
	}
	native := ""
	if runtime.GOOS == "linux" {
		native = "gtk3"
	}
	for _, extra := range []string{"dev", "probe"} {
		tags := strings.TrimSpace(native + " production " + extra)
		cmd := exec.Command(goTool, "build", "-tags", tags, "-o", os.DevNull, ".")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("go build -tags %q succeeded; a shipped binary must not have %s", tags, extra)
		}
		if !strings.Contains(string(out), "the_production_tag_cannot_be_combined") {
			t.Skipf("build failed before the guard (toolchain or packages missing): %s", out)
		}
	}
}

// release.sh refuses a dev or probe tag before it builds anything.
func TestReleaseScript_RefusesDevAndProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs bash")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"dev", "probe"} {
		cmd := exec.Command(bash, script, t.TempDir())
		cmd.Env = append(os.Environ(), "RELEASE_EXTRA_TAGS="+tag, "GOFLAGS=")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "refusing to build with the "+tag+" tag") {
			t.Errorf("tag %s: err=%v out=%s", tag, err, out)
		}
	}
	cmd := exec.Command(bash, script, t.TempDir())
	cmd.Env = append(os.Environ(), "GOFLAGS=-tags=dev")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "GOFLAGS carries -tags") {
		t.Errorf("GOFLAGS -tags: err=%v out=%s", err, out)
	}
}
