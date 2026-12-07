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

// relaunchCommand is the program to start, its arguments and its environment
// for a restart.
type relaunchCommand struct {
	path string
	args []string
	env  []string
}

// relaunchSelf starts this executable again with this process's own
// arguments, with no shell. Nothing of it comes from a page.
func relaunchSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	rc := newRelaunchCommand(runtime.GOOS, exe, os.Args[1:], os.Environ(), os.Getpid(), os.Getenv, statFile)
	cmd := exec.Command(rc.path, rc.args...)
	cmd.Env = rc.env
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func statFile(path string) error {
	_, err := os.Stat(path)
	return err
}

// newRelaunchCommand builds what relaunchSelf runs. The new instance gets the
// process ID of this one so that it can wait for it (see waitForRelaunchParent).
// On macOS, inside an app bundle, the bundle is opened with `open -n`: started
// by LaunchServices it keeps the Dock icon and the permissions of a normal
// launch, which a child of this process would not, and -n allows a second copy
// while this one is still ending. open does not pass its own environment on, so
// the variable goes through --env.
func newRelaunchCommand(goos, exe string, args, environ []string, pid int, getenv func(string) string, stat func(string) error) relaunchCommand {
	parent := relaunchParentEnv + "=" + strconv.Itoa(pid)
	if goos == "darwin" {
		if bundle := macBundle(exe); bundle != "" {
			oa := []string{"-n", "--env", parent, bundle}
			if len(args) > 0 {
				oa = append(oa, "--args")
				oa = append(oa, args...)
			}
			return relaunchCommand{path: "/usr/bin/open", args: oa, env: withoutEnv(environ, relaunchParentEnv)}
		}
	}
	return relaunchCommand{
		path: relaunchTarget(goos, exe, getenv, stat),
		args: args,
		env:  append(withoutEnv(environ, relaunchParentEnv), parent),
	}
}

// macBundle is the .app folder that exe is the main executable of, or "".
func macBundle(exe string) string {
	macOS := filepath.Dir(exe)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	if filepath.Base(macOS) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") {
		return ""
	}
	return bundle
}

// relaunchTarget is the file to start again. Inside an AppImage the
// executable lives on a mount that goes away with this process, so the
// AppImage file itself is started instead, if it can still be found.
func relaunchTarget(goos, exe string, getenv func(string) string, stat func(string) error) string {
	if goos == "linux" {
		if img := getenv("APPIMAGE"); filepath.IsAbs(img) && stat(img) == nil {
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
