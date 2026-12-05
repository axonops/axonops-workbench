package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestMainWindow_HasElectronProperties(t *testing.T) {
	o := mainWindowOptions()
	if o.MinWidth != 1266 || o.MinHeight != 768 {
		t.Errorf("minimum size = %dx%d, want 1266x768", o.MinWidth, o.MinHeight)
	}
	if o.Width < o.MinWidth || o.Height < o.MinHeight {
		t.Errorf("initial size %dx%d is below the minimum", o.Width, o.Height)
	}
	if want := (application.RGBA{Red: 0x17, Green: 0x18, Blue: 0x1a, Alpha: 0xff}); o.BackgroundColour != want {
		t.Errorf("background = %+v, want #17181a", o.BackgroundColour)
	}
	if o.InitialPosition != application.WindowCentered {
		t.Error("the main window is not centred")
	}
	if !o.Hidden {
		t.Error("the main window must stay hidden until the renderer is ready")
	}
	if len(o.Linux.Icon) == 0 {
		t.Error("the main window has no icon")
	}
}

func TestIntroWindow_IsCentredWithTheIcon(t *testing.T) {
	o := introWindowOptions()
	if o.InitialPosition != application.WindowCentered {
		t.Error("the intro window is not centred")
	}
	if o.BackgroundColour == windowBackground {
		t.Error("the intro window is transparent in Electron; it must not take the opaque dark colour of the main window")
	}
	if len(o.Linux.Icon) == 0 {
		t.Error("the intro window has no icon")
	}
	if o.MinWidth != 0 || o.MinHeight != 0 {
		t.Error("the fixed-size intro window must not carry the main window minimum")
	}
}

func TestWindowIcon_IsThePNGTheRendererShips(t *testing.T) {
	if !bytes.HasPrefix(windowIcon, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("the embedded icon is not a PNG")
	}
	src, err := os.ReadFile("../../../renderer/assets/images/axonops-icon-256x256.png")
	if err != nil {
		t.Skipf("source tree not available: %v", err)
	}
	if !bytes.Equal(src, windowIcon) {
		t.Error("cmd/workbench/icon is out of date; copy renderer/assets/images/axonops-icon-256x256.png over it")
	}
}
