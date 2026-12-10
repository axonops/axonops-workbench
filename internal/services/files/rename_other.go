//go:build !linux

package files

import "os"

// renameNoReplace moves from to to inside r and fails with fs.ErrExist if to
// exists. Off Linux the check is advisory: Lstat and Rename are two steps, so
// a file created in between is replaced.
func renameNoReplace(r *os.Root, from, to string) error {
	return renameAdvisory(r, from, to)
}
