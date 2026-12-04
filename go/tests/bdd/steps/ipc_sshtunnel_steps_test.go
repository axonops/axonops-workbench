//go:build bdd

package bdd_test

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

// labelRecorder stands in for the Go-only label API of the tunnel manager.
type labelRecorder struct {
	mu       sync.Mutex
	ended    []string
	renamed  [][2]string
	openings []string
}

func (r *labelRecorder) OpenLabeled(_ context.Context, label string, _ sshtunnel.OpenRequest) (sshtunnel.OpenResult, error) {
	r.mu.Lock()
	r.openings = append(r.openings, label)
	r.mu.Unlock()
	return sshtunnel.OpenResult{ID: "t", LocalPort: 1}, nil
}

func (r *labelRecorder) Relabel(o, n string) bool {
	r.mu.Lock()
	r.renamed = append(r.renamed, [2]string{o, n})
	r.mu.Unlock()
	return true
}

func (r *labelRecorder) Terminate(l string) bool {
	r.mu.Lock()
	r.ended = append(r.ended, l)
	r.mu.Unlock()
	return true
}

func (w *world) ipcOverTunnelManager(m ipc.TunnelLabels) error {
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, TunnelLabels: m})
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theIPCLayerOverARecordingTunnelManager() error {
	w.lbl = &labelRecorder{}
	return w.ipcOverTunnelManager(w.lbl)
}

func (w *world) theIPCLayerWithNoTunnelManager() error { return w.ipcOverTunnelManager(nil) }

func (w *world) theTunnelManagerWasAskedToEnd(label string) error {
	w.lbl.mu.Lock()
	defer w.lbl.mu.Unlock()
	if !reflect.DeepEqual(w.lbl.ended, []string{label}) {
		return fmt.Errorf("ended %v", w.lbl.ended)
	}
	return nil
}

func (w *world) theTunnelManagerWasAskedToRename(from, to string) error {
	w.lbl.mu.Lock()
	defer w.lbl.mu.Unlock()
	if !reflect.DeepEqual(w.lbl.renamed, [][2]string{{from, to}}) {
		return fmt.Errorf("renamed %v", w.lbl.renamed)
	}
	return nil
}

func (w *world) theTunnelManagerWasAskedNothing() error {
	w.lbl.mu.Lock()
	defer w.lbl.mu.Unlock()
	if len(w.lbl.ended)+len(w.lbl.renamed)+len(w.lbl.openings) != 0 {
		return fmt.Errorf("asked: ended %v, renamed %v", w.lbl.ended, w.lbl.renamed)
	}
	return nil
}

func registerIPCSSHTunnel(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over a recording tunnel manager$`, w.theIPCLayerOverARecordingTunnelManager)
	sc.Step(`^the ipc layer with no tunnel manager$`, w.theIPCLayerWithNoTunnelManager)
	sc.Step(`^the tunnel manager was asked to end "([^"]*)"$`, w.theTunnelManagerWasAskedToEnd)
	sc.Step(`^the tunnel manager was asked to rename "([^"]*)" to "([^"]*)"$`, w.theTunnelManagerWasAskedToRename)
	sc.Step(`^the tunnel manager was asked nothing$`, w.theTunnelManagerWasAskedNothing)
}
