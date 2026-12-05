package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	if waitForExit(os.Getpid(), 300*time.Millisecond) {
		t.Fatal("reported a running process as ended")
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 3*time.Second {
		t.Fatalf("waited %v", d)
	}
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func statOK(string) error { return nil }

func statMissing(string) error { return os.ErrNotExist }

func TestRelaunchTarget(t *testing.T) {
	const exe = "/tmp/.mount_x/workbench"
	const img = "/home/u/Workbench.AppImage"
	cases := []struct {
		name, goos, appimage string
		stat                 func(string) error
		want                 string
	}{
		{"linux AppImage that exists", "linux", img, statOK, img},
		{"linux AppImage that is gone", "linux", img, statMissing, exe},
		{"linux no AppImage", "linux", "", statOK, exe},
		{"linux relative AppImage", "linux", "relative.AppImage", statOK, exe},
		{"darwin ignores APPIMAGE", "darwin", img, statOK, exe},
		{"windows ignores APPIMAGE", "windows", img, statOK, exe},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := relaunchTarget(c.goos, exe, envOf(map[string]string{"APPIMAGE": c.appimage}), c.stat); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestMacBundle(t *testing.T) {
	cases := map[string]string{
		"/Applications/AxonOps Workbench.app/Contents/MacOS/workbench": "/Applications/AxonOps Workbench.app",
		"/tmp/bin/workbench":                         "",
		"/Applications/X.app/Contents/Resources/exe": "",
		"/Applications/X.app/Contents/MacOS/sub/exe": "",
		"/Applications/X/Contents/MacOS/workbench":   "",
		"/Applications/X.app/Other/MacOS/workbench":  "",
		"workbench": "",
	}
	for exe, want := range cases {
		t.Run(exe, func(t *testing.T) {
			if got := macBundle(exe); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestNewRelaunchCommand(t *testing.T) {
	const exe = "/opt/workbench/workbench"
	parent := relaunchParentEnv + "=77"
	environ := []string{"A=1", relaunchParentEnv + "=5", "B=2"}
	args := []string{"--flag", "value with space"}

	t.Run("plain executable keeps the arguments and replaces the parent variable", func(t *testing.T) {
		rc := newRelaunchCommand("linux", exe, args, environ, 77, envOf(nil), statOK)
		if rc.path != exe || !reflect.DeepEqual(rc.args, args) {
			t.Fatalf("%+v", rc)
		}
		if want := []string{"A=1", "B=2", parent}; !reflect.DeepEqual(rc.env, want) {
			t.Fatalf("env %v, want %v", rc.env, want)
		}
	})
	t.Run("AppImage is started instead of the mounted executable", func(t *testing.T) {
		rc := newRelaunchCommand("linux", "/tmp/.mount_x/workbench", nil, nil, 77, envOf(map[string]string{"APPIMAGE": "/h/W.AppImage"}), statOK)
		if rc.path != "/h/W.AppImage" || len(rc.args) != 0 || !reflect.DeepEqual(rc.env, []string{parent}) {
			t.Fatalf("%+v", rc)
		}
	})
	t.Run("macOS bundle is opened with a new instance and the variable passed on", func(t *testing.T) {
		rc := newRelaunchCommand("darwin", "/Applications/W.app/Contents/MacOS/workbench", args, environ, 77, envOf(nil), statOK)
		want := []string{"-n", "--env", parent, "/Applications/W.app", "--args", "--flag", "value with space"}
		if rc.path != "/usr/bin/open" || !reflect.DeepEqual(rc.args, want) {
			t.Fatalf("%+v", rc)
		}
		for _, kv := range rc.env {
			if strings.HasPrefix(kv, relaunchParentEnv+"=") {
				t.Fatalf("the variable is left in open's own environment: %v", rc.env)
			}
		}
	})
	t.Run("macOS bundle without arguments has no --args", func(t *testing.T) {
		rc := newRelaunchCommand("darwin", "/Applications/W.app/Contents/MacOS/workbench", nil, nil, 77, envOf(nil), statOK)
		if want := []string{"-n", "--env", parent, "/Applications/W.app"}; !reflect.DeepEqual(rc.args, want) {
			t.Fatalf("%v", rc.args)
		}
	})
	t.Run("macOS outside a bundle starts the executable", func(t *testing.T) {
		rc := newRelaunchCommand("darwin", "/tmp/workbench", args, nil, 77, envOf(nil), statOK)
		if rc.path != "/tmp/workbench" || !reflect.DeepEqual(rc.args, args) || !reflect.DeepEqual(rc.env, []string{parent}) {
			t.Fatalf("%+v", rc)
		}
	})
}

// TestRelaunchSelf_StartsANewProcessWithTheParentVariable runs this
// test binary again as the helper below, through the same path a restart uses.
func TestRelaunchSelf_StartsANewProcessWithTheParentVariable(t *testing.T) {
	out := filepath.Join(t.TempDir(), "child.txt")
	t.Setenv("RELAUNCH_HELPER_OUT", out)
	t.Setenv(relaunchParentEnv, "1")
	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = []string{origArgs[0], "-test.run=^TestRelaunchHelper$", "--", "an arg"}
	if err := relaunchSelf(); err != nil {
		t.Fatal(err)
	}
	var b []byte
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		if b, err = os.ReadFile(out); err == nil && strings.HasSuffix(string(b), "\n") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	want := relaunchParentEnv + "=" + strconv.Itoa(os.Getpid())
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 2 || lines[0] != want || lines[1] != "an arg" {
		t.Fatalf("child saw %q, want %q then the argument", b, want)
	}
}

// TestRelaunchHelper is the child of the test above; it does nothing when run
// on its own.
func TestRelaunchHelper(t *testing.T) {
	out := os.Getenv("RELAUNCH_HELPER_OUT")
	if out == "" || os.Getenv(relaunchParentEnv) == "" {
		t.Skip("only runs as the child of the relaunch test")
	}
	arg := flag.Arg(0)
	line := relaunchParentEnv + "=" + os.Getenv(relaunchParentEnv) + "\n" + arg + "\n"
	if err := os.WriteFile(out, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}
