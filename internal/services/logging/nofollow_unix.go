//go:build unix

package logging

import "syscall"

// noFollow makes open fail instead of following a symlink at the final path
// component.
const noFollow = syscall.O_NOFOLLOW
