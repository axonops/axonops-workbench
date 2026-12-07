//go:build !windows

package main

import (
	"os/exec"
	"testing"
)

func TestDetach_PutsTheNewInstanceInASessionOfItsOwn(t *testing.T) {
	cmd := exec.Command("true")
	detach(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatalf("SysProcAttr = %+v, want Setsid", cmd.SysProcAttr)
	}
}
