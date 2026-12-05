package main

import (
	"sync/atomic"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/secondlaunch"
)

type recWindow struct {
	visible, minimised bool
	focused, restored  atomic.Int32
}

func (r *recWindow) IsVisible() bool   { return r.visible }
func (r *recWindow) IsMinimised() bool { return r.minimised }
func (r *recWindow) UnMinimise()       { r.restored.Add(1) }
func (r *recWindow) Focus()            { r.focused.Add(1) }

func TestSecondInstance_RaisesTheMainWindowNotTheArguments(t *testing.T) {
	var s secondInstance
	main := &recWindow{visible: true, minimised: true}
	s.setFinder(func(name string) (secondlaunch.Window, bool) {
		if name == ipc.WindowMain {
			return main, true
		}
		return nil, false
	})
	s.launched(application.SecondInstanceData{
		Args:           []string{"workbench", "--evil", "/etc/passwd"},
		WorkingDir:     "/tmp",
		AdditionalData: map[string]string{"open": "file:///etc/passwd"},
	})
	if main.restored.Load() != 1 || main.focused.Load() != 1 {
		t.Fatalf("restored %d, focused %d", main.restored.Load(), main.focused.Load())
	}
}

func TestSecondInstance_ALaunchBeforeTheWindowsExistDoesNothing(t *testing.T) {
	var s secondInstance
	s.launched(application.SecondInstanceData{}) // must not panic
}
