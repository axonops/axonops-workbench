package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// A build with the probe tag and without dev must not compile, so a probe
// binary (in-memory keychain, reporting service bound to every page) cannot
// be made by leaving a tag out.
func TestProbeBuild_RefusesToCompileWithoutDev(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the package")
	}
	tags := "probe"
	if runtime.GOOS == "linux" {
		tags = "gtk3 probe"
	}
	out, err := exec.Command("go", "build", "-tags", tags, "-o", os.DevNull, ".").CombinedOutput()
	if err == nil {
		t.Fatal("a build with -tags probe and no dev tag compiled")
	}
	if !strings.Contains(string(out), "the_probe_build_needs_the_dev_tag") {
		t.Fatalf("the build failed, but not on the sentinel:\n%s", out)
	}
}
