package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// copier copies one file or tree between two os.Roots with the caps of the
// Manager. Destination files are created exclusively (0600) and folders are
// 0700; nothing is overwritten.
type copier struct {
	m       *Manager
	ctx     context.Context
	src     *os.Root
	dst     *os.Root
	entries int
	bytes   int64
	created bool // the top-level destination was created by this copy
}

// copyTree copies srcRel (a file or a folder) to the absent dstRel. If it
// fails, whatever it created is removed again.
func (m *Manager) copyTree(ctx context.Context, src *os.Root, srcRel string, dst *os.Root, dstRel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := dst.Lstat(dstRel); err == nil {
		return ErrExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return mapFS(err)
	}
	c := &copier{m: m, ctx: ctx, src: src, dst: dst}
	if err := c.node(srcRel, dstRel, 1); err != nil {
		if c.created {
			_ = dst.RemoveAll(dstRel)
		}
		return err
	}
	return nil
}

func (c *copier) node(srcRel, dstRel string, depth int) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if depth > c.m.limits.MaxDepth {
		return ErrTooMany
	}
	if c.entries++; c.entries > c.m.limits.MaxEntries {
		return ErrTooMany
	}
	fi, err := c.src.Lstat(srcRel)
	if err != nil {
		return mapFS(err)
	}
	switch {
	case fi.Mode().IsRegular():
		return c.file(srcRel, dstRel, depth)
	case fi.IsDir():
		return c.dir(srcRel, dstRel, depth)
	}
	return ErrNotRegular
}

func (c *copier) dir(srcRel, dstRel string, depth int) error {
	if err := c.dst.Mkdir(dstRel, 0o700); err != nil {
		return mapFS(err)
	}
	if depth == 1 {
		c.created = true
	}
	d, err := c.src.Open(srcRel)
	if err != nil {
		return mapFS(err)
	}
	defer d.Close()
	for {
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			name := e.Name()
			if err := checkComponent(name); err != nil {
				return ErrNotRegular
			}
			if err := c.node(filepath.Join(srcRel, name), filepath.Join(dstRel, name), depth+1); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return mapFS(err)
		}
	}
}

func (c *copier) file(srcRel, dstRel string, depth int) error {
	in, size, err := openRegular(c.src, srcRel)
	if err != nil {
		return err
	}
	defer in.Close()
	left := c.m.limits.MaxCopyBytes - c.bytes
	if size > left {
		return ErrTooLarge
	}
	out, err := c.dst.OpenFile(dstRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, defaultFMode)
	if err != nil {
		return mapFS(err)
	}
	if depth == 1 {
		c.created = true
	}
	n, err := io.Copy(out, io.LimitReader(ctxReader{c.ctx, in}, left+1))
	c.bytes += n
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return mapFS(err)
	}
	if n > left {
		return ErrTooLarge
	}
	return nil
}

// copyFileAtomic copies one regular file to dstRel below dst, atomically.
// With overwrite false an existing target is ErrExists.
func (m *Manager) copyFileAtomic(ctx context.Context, src *os.Root, srcRel string, dst *os.Root, dstRel string, overwrite bool) error {
	in, size, err := openRegular(src, srcRel)
	if err != nil {
		return err
	}
	defer in.Close()
	if size > m.limits.MaxCopyBytes {
		return ErrTooLarge
	}
	return m.writeAtomic(ctx, dst, dstRel, in, m.limits.MaxCopyBytes, overwrite)
}
