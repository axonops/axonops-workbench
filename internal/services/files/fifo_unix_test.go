//go:build unix

package files

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadFile_FIFODoesNotHang(t *testing.T) {
	e := newEnv(t, Limits{})
	if err := syscall.Mkfifo(filepath.Join(e.ws, "pipe"), 0o600); err != nil {
		t.Skip("mkfifo unavailable")
	}
	done := make(chan error, 1)
	go func() { _, err := e.m.ReadFile(context.Background(), "ws", "pipe"); done <- err }()
	select {
	case err := <-done:
		wantErr(t, err, ErrNotRegular)
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO blocked")
	}
}
