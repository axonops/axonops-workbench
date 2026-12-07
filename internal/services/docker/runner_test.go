package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests of ExecRunner start this test binary again as the child, so they
// need neither docker nor a shell.

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("DOCKER_TEST_HELPER")
	if mode == "" {
		t.Skip("helper process")
	}
	switch mode {
	case "args":
		fmt.Print(strings.Join(helperArgs(), "|"))
	case "flood":
		chunk := strings.Repeat("x", 1024)
		for range 4096 {
			fmt.Print(chunk)
		}
		fmt.Print("END")
	case "exit3":
		fmt.Print("failing")
		os.Exit(3)
	case "tree":
		// Start a child that sleeps, tell the parent test its pid, then sleep.
		c := exec.Command(os.Args[0], "-test.run=TestHelperProcess")
		c.Env = append(os.Environ(), "DOCKER_TEST_HELPER=sleep")
		if err := c.Start(); err != nil {
			os.Exit(2)
		}
		_ = os.WriteFile(os.Getenv("DOCKER_TEST_PIDFILE"), []byte(strconv.Itoa(c.Process.Pid)), 0o600)
		time.Sleep(time.Minute)
	case "sleep":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func helperArgs() []string {
	for i, a := range os.Args {
		if a == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func helperCmd(mode string, extraEnv []string, args ...string) Command {
	exe, _ := os.Executable()
	env := append([]string{"DOCKER_TEST_HELPER=" + mode}, extraEnv...)
	if runtime.GOOS == "windows" {
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	return Command{Path: exe, Args: append([]string{"-test.run=TestHelperProcess", "--"}, args...), Env: env, MaxOutput: 1024}
}

func TestExecRunner_ArgumentsAreNotInterpreted(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pwned")
	out, err := ExecRunner{}.Run(context.Background(), helperCmd("args", nil, "; touch "+marker, "$(touch "+marker+")", "a b"))
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("Run = %+v, %v", out, err)
	}
	if !strings.Contains(string(out.Data), "; touch "+marker+"|$(touch "+marker+")|a b") {
		t.Fatalf("output = %q", out.Data)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("an argument was run by a shell")
	}
}

func TestExecRunner_EnvironmentIsExactlyWhatWasGiven(t *testing.T) {
	t.Setenv("DOCKER_TEST_LEAK", "leaked")
	c := helperCmd("args", nil)
	out, err := ExecRunner{}.Run(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Data), "leaked") {
		t.Fatal("parent environment leaked")
	}
}

func TestExecRunner_NonZeroExitIsNotAnError(t *testing.T) {
	out, err := ExecRunner{}.Run(context.Background(), helperCmd("exit3", nil))
	if err != nil || out.ExitCode != 3 || !strings.Contains(string(out.Data), "failing") {
		t.Fatalf("Run = %+v, %v", out, err)
	}
}

func TestExecRunner_OutputIsCappedAndDrained(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := ExecRunner{}.Run(ctx, helperCmd("flood", nil))
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("Run = %d bytes, %+v, %v", len(out.Data), out.ExitCode, err)
	}
	if len(out.Data) > 1024 || !out.Truncated || !strings.Contains(string(out.Data), "END") {
		t.Fatalf("len = %d truncated = %v tail = %q", len(out.Data), out.Truncated, tail(out.Data))
	}
}

func tail(b []byte) string {
	if len(b) > 8 {
		b = b[len(b)-8:]
	}
	return string(b)
}

func TestExecRunner_RejectsRelativePathAndMissingFile(t *testing.T) {
	if _, err := (ExecRunner{}).Run(context.Background(), Command{Path: "docker"}); !errors.Is(err, ErrRun) {
		t.Fatalf("relative: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "nope")
	if _, err := (ExecRunner{}).Run(context.Background(), Command{Path: missing}); !errors.Is(err, ErrRun) || strings.Contains(err.Error(), missing) {
		t.Fatalf("missing: %v", err)
	}
}

func TestExecRunner_CancelledContextStartsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (ExecRunner{}).Run(ctx, helperCmd("sleep", nil)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestExecRunner_CancelKillsTheWholeTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ExecRunner{}.Run(ctx, helperCmd("tree", []string{"DOCKER_TEST_PIDFILE=" + pidFile}))
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			if n, err := strconv.Atoi(string(b)); err == nil {
				pid = n
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("grandchild never started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	waitGone(t, pid)
}

func TestExecRunner_DeadlineKillsTheProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ExecRunner{}.Run(ctx, helperCmd("sleep", nil))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 15*time.Second {
		t.Fatal("took too long to stop")
	}
}
