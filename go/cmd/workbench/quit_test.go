package main

import (
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// quitHost records what the terminator does; the embedded nil Host makes any
// other call fail loudly.
type quitHost struct {
	ipc.Host
	pushed, quits int
}

func (h *quitHost) Push(string, string, any) error { h.pushed++; return nil }
func (h *quitHost) Quit()                          { h.quits++ }

func TestQuitGate_BeforeTheTerminatorExistsAQuitIsLetThrough(t *testing.T) {
	var g quitGate
	if !g.shouldQuit() {
		t.Fatal("refused a quit with no terminator")
	}
}

func TestQuitGate_AfterItIsSetTheFirstQuitIsRefusedAndGetsTheGrace(t *testing.T) {
	h := &quitHost{}
	var run func()
	term := ipc.NewTerminator(h, ipc.WithTerminateGrace(time.Second), ipc.WithTerminateTimer(func(_ time.Duration, f func()) { run = f }))
	var g quitGate
	g.set(term)

	if g.shouldQuit() {
		t.Fatal("the first quit was not held back")
	}
	if h.pushed != 1 || run == nil {
		t.Fatalf("pushed %d, timer set %v", h.pushed, run != nil)
	}
	if g.shouldQuit() {
		t.Fatal("a quit during the grace was let through")
	}
	run()
	if h.quits != 1 {
		t.Fatalf("quits = %d", h.quits)
	}
	if !g.shouldQuit() {
		t.Fatal("the quit that ends the app was refused")
	}
}
