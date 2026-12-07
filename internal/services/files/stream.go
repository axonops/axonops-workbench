package files

import (
	"context"
	"io"
	"os"
)

// grantReadCloser reads the file an open-file grant stood for and closes the
// folder it was opened in.
type grantReadCloser struct {
	f    *os.File
	root *os.Root
	ctx  context.Context
}

func (g *grantReadCloser) Read(p []byte) (int, error) {
	if err := g.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := g.f.Read(p)
	if err != nil && err != io.EOF {
		err = mapFS(err)
	}
	return n, err
}

func (g *grantReadCloser) Close() error {
	err := g.f.Close()
	if cerr := g.root.Close(); err == nil {
		err = cerr
	}
	return err
}

// OpenGrant opens the file an open-file token stands for, to be read as a
// stream, and returns it with its size at the time it was opened. A file over
// limit (or over MaxCopyBytes, whichever is lower) is ErrTooLarge and is not
// opened. The token is used up whatever the outcome. The reader stops with the
// context's error when ctx ends.
func (m *Manager) OpenGrant(ctx context.Context, token string, limit int64) (io.ReadCloser, int64, error) {
	g, r, err := m.redeem(ctx, token, grantOpenFile)
	if err != nil {
		return nil, 0, err
	}
	f, size, err := openRegular(r, g.name)
	if err != nil {
		_ = r.Close()
		return nil, 0, err
	}
	if size > min(limit, m.limits.MaxCopyBytes) {
		_ = f.Close()
		_ = r.Close()
		return nil, 0, ErrTooLarge
	}
	return &grantReadCloser{f: f, root: r, ctx: ctx}, size, nil
}

// WriteGrantStream writes the file a save-dialog token stands for from src,
// atomically and under the same rules as WriteGrant: a new file is 0600, an
// existing file is replaced only if it existed when the dialog returned, and
// on any failure, including src ending in an error or ctx ending, the target is
// left as it was. More than limit bytes (or MaxCopyBytes, whichever is lower)
// is ErrTooLarge. The token is used up.
func (m *Manager) WriteGrantStream(ctx context.Context, token string, src io.Reader, limit int64) error {
	g, r, err := m.redeem(ctx, token, grantSaveFile)
	if err != nil {
		return err
	}
	defer r.Close()
	return m.writeAtomic(ctx, r, g.name, src, min(limit, m.limits.MaxCopyBytes), g.existedAtPick)
}
