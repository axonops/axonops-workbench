package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// tmpSuffix marks the temp files of atomic writes, so SweepStaleTemp can
	// find what a crash left behind.
	tmpSuffix    = ".axtmp"
	staleTmpAge  = time.Hour
	defaultFMode = 0o600
)

// writeAtomic writes src (at most limit bytes) to rel below r. The data goes
// to an exclusively created temp file next to the target, is synced and
// renamed over it; on any failure the temp file is removed and the old
// content is untouched. The target must be absent or a regular file; a
// symlink or folder there is refused, not replaced. An existing file keeps its
// permissions, a new one gets 0600. With overwrite false an existing target
// is ErrExists, also when it appears while the temp file is being written:
// the final step is renameNoReplace, which is atomic on Linux (renameat2) and
// only an Lstat check followed by a rename elsewhere.
func (m *Manager) writeAtomic(ctx context.Context, r *os.Root, rel string, src io.Reader, limit int64, overwrite bool) (err error) {
	mode := os.FileMode(defaultFMode)
	switch fi, lerr := r.Lstat(rel); {
	case lerr == nil:
		if !fi.Mode().IsRegular() {
			return ErrNotRegular
		}
		if !overwrite {
			return ErrExists
		}
		mode = fi.Mode().Perm()
	case !errors.Is(lerr, fs.ErrNotExist):
		return mapFS(lerr)
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("%w: random", ErrIO)
	}
	tmp := filepath.Join(filepath.Dir(rel), "."+hex.EncodeToString(rnd[:])+tmpSuffix)
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, defaultFMode)
	if err != nil {
		return mapFS(err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = r.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(ctxReader{ctx, src}, limit+1))
	if err != nil {
		return mapFS(err)
	}
	if n > limit {
		return ErrTooLarge
	}
	if err = f.Chmod(mode); err != nil {
		return mapFS(err)
	}
	if err = f.Sync(); err != nil {
		return mapFS(err)
	}
	if err = f.Close(); err != nil {
		return mapFS(err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if m.beforeRename != nil {
		if err = m.beforeRename(); err != nil {
			return fmt.Errorf("%w: %w", ErrIO, err)
		}
	}
	if overwrite {
		err = r.Rename(tmp, rel)
	} else {
		err = renameNoReplace(r, tmp, rel)
	}
	if err != nil {
		return mapFS(err)
	}
	if d, derr := r.Open(filepath.Dir(rel)); derr == nil {
		_ = d.Sync() // not supported everywhere; the rename already happened
		_ = d.Close()
	}
	return nil
}

// SweepStaleTemp removes temp files that interrupted atomic writes left in
// the top folder of each writable root, when they are over an hour old. It
// returns how many were removed.
func (m *Manager) SweepStaleTemp(ctx context.Context) (int, error) {
	m.mu.RLock()
	specs := make([]RootSpec, 0, len(m.roots))
	for _, s := range m.roots {
		if !s.ReadOnly {
			specs = append(specs, s)
		}
	}
	m.mu.RUnlock()
	removed := 0
	for _, s := range specs {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		r, err := os.OpenRoot(s.Dir)
		if err != nil {
			continue // not created yet
		}
		n, err := m.sweepDir(ctx, r)
		_ = r.Close()
		removed += n
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func (m *Manager) sweepDir(ctx context.Context, r *os.Root) (int, error) {
	d, err := r.Open(".")
	if err != nil {
		return 0, mapFS(err)
	}
	defer d.Close()
	removed, seen := 0, 0
	for {
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			if seen++; seen > m.limits.MaxEntries {
				return removed, nil
			}
			name := e.Name()
			if !strings.HasPrefix(name, ".") || !strings.HasSuffix(name, tmpSuffix) || !e.Type().IsRegular() {
				continue
			}
			fi, err := e.Info()
			if err != nil || m.now().Sub(fi.ModTime()) < staleTmpAge {
				continue
			}
			if r.Remove(name) == nil {
				removed++
			}
		}
		if cerr := ctx.Err(); cerr != nil {
			return removed, cerr
		}
		if err != nil { // io.EOF ends the listing; any other error stops the sweep
			return removed, nil
		}
	}
}
