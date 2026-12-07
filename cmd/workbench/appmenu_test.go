package main

import "testing"

func TestApplicationMenu_OnlyMacOSHasOne(t *testing.T) {
	for goos, want := range map[string]bool{"darwin": true, "linux": false, "windows": false} {
		if got := hasApplicationMenu(goos); got != want {
			t.Errorf("hasApplicationMenu(%q) = %v, want %v", goos, got, want)
		}
	}
}

// Wails draws the application menu in a window only when the window asks for
// it or has a menu of its own.
func TestWindows_ShowNoMenuBar(t *testing.T) {
	for name, o := range map[string]bool{"main": mainWindowOptions().UseApplicationMenu, "intro": introWindowOptions().UseApplicationMenu} {
		if o {
			t.Errorf("the %s window uses the application menu", name)
		}
	}
	if mainWindowOptions().Linux.Menu != nil || introWindowOptions().Linux.Menu != nil {
		t.Error("a window has a menu of its own on Linux")
	}
	if mainWindowOptions().Windows.Menu != nil || introWindowOptions().Windows.Menu != nil {
		t.Error("a window has a menu of its own on Windows")
	}
}
