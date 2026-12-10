//go:build unix

package docker

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		// A killed child of a dead parent is reaped by init; until then it
		// is a zombie, which Kill(0) still finds, so also accept ESRCH only.
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH || isZombie(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process %d is still alive", pid)
}

// isZombie is true for a dead process nobody has reaped yet (Linux only; the
// other Unix systems report ESRCH).
func isZombie(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndex(string(b), ")")
	return i >= 0 && strings.HasPrefix(strings.TrimSpace(string(b)[i+1:]), "Z")
}
