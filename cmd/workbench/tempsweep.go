package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	tempPrefix    = "axonops-workbench-"
	staleTempDirs = time.Hour
)

// isTempDirName matches what os.MkdirTemp(dir, tempPrefix) creates: the
// prefix and a run of digits.
func isTempDirName(name string) bool {
	rest, ok := strings.CutPrefix(name, tempPrefix)
	if !ok || rest == "" {
		return false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// sweepStaleTempDirs removes the private temp folders of earlier runs that
// were killed before they could clean up. Only real folders (never a link)
// named like MkdirTemp makes them, owned by the current user and not modified
// for over an hour are removed. It returns how many were removed.
func sweepStaleTempDirs(parent string, now time.Time) int {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if !isTempDirName(e.Name()) {
			continue
		}
		p := filepath.Join(parent, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if now.Sub(fi.ModTime()) < staleTempDirs || !ownedByCurrentUser(fi) {
			continue
		}
		if os.RemoveAll(p) == nil {
			removed++
		}
	}
	return removed
}
