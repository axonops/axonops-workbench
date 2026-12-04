package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWithoutEnvDropsOnlyThatVariable(t *testing.T) {
	got := withoutEnv([]string{"A=1", relaunchParentEnv + "=42", "B=2", relaunchParentEnv + "X=3"}, relaunchParentEnv)
	want := []string{"A=1", "B=2", relaunchParentEnv + "X=3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v", got)
	}
}

func TestWaitForRelaunchParentIgnoresWhatIsNotAForeignProcessID(t *testing.T) {
	for _, v := range []string{"", "x", "-4", "0", strconv.Itoa(os.Getpid())} {
		t.Setenv(relaunchParentEnv, v)
		start := time.Now()
		waitForRelaunchParent()
		if time.Since(start) > 2*time.Second {
			t.Fatalf("%q: waited", v)
		}
		if _, set := os.LookupEnv(relaunchParentEnv); set {
			t.Fatalf("%q: the variable was left for children to inherit", v)
		}
	}
}

func TestWaitForExitReturnsWhenTheProcessEnds(t *testing.T) {
	exe, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep command")
	}
	cmd := exec.Command(exe, "1")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	reaped := make(chan struct{})
	go func() { _ = cmd.Wait(); close(reaped) }()
	start := time.Now()
	waitForExit(cmd.Process.Pid, 20*time.Second)
	<-reaped
	if d := time.Since(start); d < 500*time.Millisecond || d > 10*time.Second {
		t.Fatalf("waited %v", d)
	}
}

func TestWaitForExitGivesUpAtTheLimit(t *testing.T) {
	// This process does not end during the test.
	start := time.Now()
	waitForExit(os.Getpid(), 300*time.Millisecond)
	if d := time.Since(start); d < 250*time.Millisecond || d > 3*time.Second {
		t.Fatalf("waited %v", d)
	}
}
