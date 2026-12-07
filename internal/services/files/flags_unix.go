//go:build unix

package files

import "syscall"

// noFollow makes open fail on a symlink at the final path component.
// nonBlock keeps a swapped-in FIFO from hanging a read-only open; the handle
// is checked to be a regular file afterwards.
const (
	noFollow = syscall.O_NOFOLLOW
	nonBlock = syscall.O_NONBLOCK
)
