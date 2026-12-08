package main

import (
	"os"
	"strings"
	"testing"
)

// The window class (X11) and app id (Wayland) come from the program name; the
// desktop entry has to be named after it and carry it as StartupWMClass or the
// window does not group with the launcher.
func TestLinuxIdentity_MatchesDesktopEntry(t *testing.T) {
	const file = "../../packaging/linux/axonops-workbench.desktop"
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if want := linuxProgramName + ".desktop"; !strings.HasSuffix(file, "/"+want) {
		t.Errorf("desktop entry file is not %s", want)
	}
	vals := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			vals[k] = v
		}
	}
	if vals["StartupWMClass"] != linuxProgramName {
		t.Errorf("StartupWMClass = %q, want %q", vals["StartupWMClass"], linuxProgramName)
	}
	if vals["Exec"] != linuxProgramName || vals["Icon"] != linuxProgramName {
		t.Errorf("Exec/Icon = %q/%q, want %q", vals["Exec"], vals["Icon"], linuxProgramName)
	}
}
