//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// detach puts the new instance in a session of its own, so it outlives the one
// that started it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// waitForExit polls until the process is gone and reports whether it went
// within limit. Signal 0 only checks that the process exists (EPERM means it
// does).
func waitForExit(pid int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}
