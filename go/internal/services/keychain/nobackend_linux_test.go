package keychain

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// noSecretService points the process at a session bus that does not exist,
// as on a headless host or a minimal desktop, and at empty home and runtime
// folders, so the test can see whether anything is written there.
func noSecretService(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(home, "no-such-bus"))
	return home
}

func files(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// Without a Secret Service the real Linux backend fails every call with the
// bare unavailable sentinel, and the secret is written nowhere.
func TestNoSecretService_FailsClosedAndStoresNothing(t *testing.T) {
	home := noSecretService(t)
	const secret = "hunter2-top-secret"
	svc := NewService(NewStore())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	setErr := svc.Set(ctx, SlotClusterSecrets, "conn-1", `{"password":"`+secret+`"}`)
	_, getErr := svc.Get(ctx, SlotClusterSecrets, "conn-1")
	delErr := svc.Delete(ctx, SlotClusterSecrets, "conn-1")
	// Get is ErrUnavailable and not ErrNotFound: not found would hide the loss.
	for name, e := range map[string]error{"Set": setErr, "Get": getErr, "Delete": delErr} {
		if !errors.Is(e, ErrUnavailable) {
			t.Fatalf("%s: err = %v, want ErrUnavailable", name, e)
		}
		for _, bad := range []string{home, "no-such-bus", "dbus", "/", secret, "AxonOps"} {
			if strings.Contains(e.Error(), bad) {
				t.Fatalf("%s: error %q names %q", name, e, bad)
			}
		}
	}
	if got := files(t, home); len(got) != 0 {
		t.Fatalf("something was written without a keychain: %v", got)
	}
	// Nothing else holds the value: not the working directory either.
	if wd, err := os.Getwd(); err == nil {
		for _, f := range files(t, wd) {
			if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), secret) && !strings.HasSuffix(f, "_test.go") {
				t.Fatalf("%s holds the secret", f)
			}
		}
	}
}
