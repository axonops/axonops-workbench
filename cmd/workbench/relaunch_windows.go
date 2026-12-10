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

// waitForExit waits on a handle of the process, which returns when it ends,
// and reports whether it ended within limit.
func waitForExit(pid int, limit time.Duration) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	// A process handle cannot be waited on with a timeout through os, so the
	// wait runs on its own goroutine. After a timeout it stays blocked on the
	// old instance until that ends or this process does; the caller carries on
	// to the single-instance check, which usually ends this process.
	done := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(limit):
		return false
	}
}
