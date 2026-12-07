package main

import (
	"sync/atomic"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// quitGate is the app's ShouldQuit hook. The terminator needs the IPC deps,
// which need the app, which needs the hook, so the hook reads the terminator
// from here once it is set. Run starts after that; a quit asked before it
// (nothing to give a grace to) is let through.
type quitGate struct {
	term atomic.Pointer[ipc.Terminator]
}

func (g *quitGate) set(t *ipc.Terminator) { g.term.Store(t) }

func (g *quitGate) shouldQuit() bool {
	t := g.term.Load()
	return t == nil || t.ShouldQuit()
}
