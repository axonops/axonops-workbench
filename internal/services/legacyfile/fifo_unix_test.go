//go:build !windows

package legacyfile

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRead_PipesAndDevicesAreNotOpened(t *testing.T) {
	d := t.TempDir()
	fifo := filepath.Join(d, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("no fifo")
	}
	done := make(chan error, 1)
	go func() { _, err := New().Read(fifo, PrivateKey); done <- err }()
	if err := <-done; !errors.Is(err, ErrRefused) {
		t.Fatalf("fifo: %v", err)
	}
	for _, p := range []string{"/dev/null", "/proc/self/environ", "/sys/kernel/notes"} {
		if _, err := New().Read(p, PrivateKey); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", p, err)
		}
	}
}
