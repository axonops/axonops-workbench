package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Seed writes defaults as the config file when there is none. It returns true
// when it wrote one. Whatever already sits at the path (a file, a symlink, a
// folder) is left alone, so a user's settings are never replaced, and two
// instances that start together end with one file. The new file is complete
// before it is visible and has mode 0600. The folder must already exist.
// defaults must come from Go code and must parse.
func (s *Store) Seed(ctx context.Context, defaults []byte) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	f, err := Parse(string(defaults))
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	created, err := seedFile(s.path, f)
	switch {
	case err != nil:
		s.logf(ctx, "error", "Error in process configuration. Details: "+err.Error())
	case created:
		s.logf(ctx, "process", "Create the app's configuration file 'app-config.cfg' from the defaults")
	}
	return created, err
}

func seedFile(path string, f *File) (bool, error) {
	if _, err := os.Lstat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("seed config: %w", bare(err))
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return false, fmt.Errorf("seed config: %w", bare(err))
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(f.String()); err != nil {
		tmp.Close()
		return false, fmt.Errorf("seed config: %w", bare(err))
	}
	if err := tmp.Chmod(defaultFileMod); err != nil && !errors.Is(err, os.ErrPermission) {
		tmp.Close()
		return false, fmt.Errorf("seed config: %w", bare(err))
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, fmt.Errorf("seed config: %w", bare(err))
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("seed config: %w", bare(err))
	}
	// A hard link fails when the name is taken, which a rename would not.
	switch err := os.Link(tmp.Name(), path); {
	case err == nil:
	case errors.Is(err, fs.ErrExist):
		return false, nil
	default:
		// No hard links on this file system: rename, once the name is seen free.
		if _, serr := os.Lstat(path); serr == nil {
			return false, nil
		}
		if rerr := os.Rename(tmp.Name(), path); rerr != nil {
			return false, fmt.Errorf("seed config: %w", bare(rerr))
		}
	}
	syncDir(filepath.Dir(path))
	return true, nil
}
