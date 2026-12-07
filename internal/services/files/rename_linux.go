//go:build linux

package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// renameNoReplace moves from to to inside r and fails with fs.ErrExist if to
// exists, atomically: the kernel does the check (renameat2 with
// RENAME_NOREPLACE). Both parent folders are opened through the os.Root, so
// they are confined to it, and the call itself only takes final components,
// which rename never follows.
//
// When the kernel or the filesystem lacks the flag the check is made with a
// hard link (regular files) or, failing that, with Lstat before a plain
// rename; those two are advisory against a concurrent creator.
func renameNoReplace(r *os.Root, from, to string) error {
	fd, err := r.Open(filepath.Dir(from))
	if err != nil {
		return err
	}
	defer fd.Close()
	td, err := r.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer td.Close()
	err = unix.Renameat2(int(fd.Fd()), filepath.Base(from), int(td.Fd()), filepath.Base(to), unix.RENAME_NOREPLACE)
	runtime.KeepAlive(fd)
	runtime.KeepAlive(td)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENOTSUP):
		return renameNoReplaceFallback(r, from, to)
	case errors.Is(err, syscall.EEXIST):
		return fs.ErrExist
	}
	return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
}

func renameNoReplaceFallback(r *os.Root, from, to string) error {
	if fi, err := r.Lstat(from); err == nil && fi.Mode().IsRegular() {
		switch err := r.Link(from, to); {
		case err == nil:
			return r.Remove(from)
		case errors.Is(err, fs.ErrExist):
			return fs.ErrExist
		}
		// No hard links here: fall through to the advisory check.
	}
	return renameAdvisory(r, from, to)
}
