//go:build unix

package docker

import (
	"os/exec"
	"syscall"
)

// group kills a process tree through the process group the child leads.
type group struct{}

func newGroup() *group { return &group{} }

func (g *group) configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func (g *group) attach(*exec.Cmd) error { return nil }

func (g *group) kill(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// With Setpgid the group id is the child's pid.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

func (g *group) close() {}
