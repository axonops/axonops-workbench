//go:build windows

package main

import (
	"os"
	"os/exec"
	"time"
)

// detach does nothing: a process started on Windows is not ended with its
// parent.
func detach(*exec.Cmd) {}

// waitForExit waits on a handle of the process, which returns when it ends.
func waitForExit(pid int, limit time.Duration) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}
