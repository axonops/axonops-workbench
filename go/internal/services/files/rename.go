package files

import (
	"errors"
	"io/fs"
	"os"
)

// renameAdvisory refuses an existing target with Lstat and then renames. The
// two steps are not atomic.
func renameAdvisory(r *os.Root, from, to string) error {
	if _, err := r.Lstat(to); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return r.Rename(from, to)
}
