package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// relaunchParentEnv carries the process ID of the instance that asked for a
// restart. The new instance waits for it to end before it does anything else,
// because the single-instance lock is held until then and a second instance
// would hand over and exit.
const relaunchParentEnv = "AXONOPS_WORKBENCH_RELAUNCH_PARENT"

// relaunchWait is the longest the new instance waits for the old one.
const relaunchWait = 30 * time.Second

// relaunchSelf starts this executable again with this process's own
// arguments, with no shell. Nothing of it comes from a page.
func relaunchSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(relaunchTarget(runtime.GOOS, exe, os.Getenv), os.Args[1:]...)
	cmd.Env = append(withoutEnv(os.Environ(), relaunchParentEnv), relaunchParentEnv+"="+strconv.Itoa(os.Getpid()))
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// relaunchTarget is the file to start again. Inside an AppImage the
// executable lives on a mount that goes away with this process, so the
// AppImage file itself is started instead.
func relaunchTarget(goos, exe string, getenv func(string) string) string {
	if goos == "linux" {
		if img := getenv("APPIMAGE"); filepath.IsAbs(img) {
			return img
		}
	}
	return exe
}

func withoutEnv(env []string, name string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// waitForRelaunchParent holds a relaunched instance back until the instance
// that started it has ended (or relaunchWait has passed). It forgets the
// variable so that nothing this process starts inherits it.
func waitForRelaunchParent() {
	v, ok := os.LookupEnv(relaunchParentEnv)
	if !ok {
		return
	}
	_ = os.Unsetenv(relaunchParentEnv)
	pid, err := strconv.Atoi(v)
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return
	}
	if !waitForExit(pid, relaunchWait) {
		// The single-instance check that follows may hand over to the old
		// instance and end this one.
		log.Printf("restart: the previous instance (pid %d) did not end within %s", pid, relaunchWait)
	}
}
