package files

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// DialogKind says which native dialog to show.
type DialogKind int

const (
	DialogOpenFile DialogKind = iota + 1
	DialogSaveFile
	DialogFolder
)

// Filter limits the files a dialog shows, by extension without the dot.
type Filter struct {
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
}

// ChooseOptions is all the webview controls about a dialog. It cannot set the
// start folder.
type ChooseOptions struct {
	Title    string   `json:"title"`
	Filters  []Filter `json:"filters"`
	Multiple bool     `json:"multiple"`
	// DefaultName pre-fills the name in a save dialog.
	DefaultName string `json:"defaultName"`
}

// DialogRequest is what the shell is asked to show.
type DialogRequest struct {
	Kind        DialogKind
	Title       string
	Filters     []Filter
	Multiple    bool
	DefaultName string
}

// Dialogs shows native dialogs. The shell implements it with the Wails dialog
// API. Choose returns the absolute paths the user picked, or none if the
// dialog was cancelled. It may block until the user answers.
type Dialogs interface {
	Choose(ctx context.Context, req DialogRequest) ([]string, error)
}

// Grant is what the webview gets for a user-picked file or folder: the token
// to pass back, and the base name to show. It never includes the folder.
type Grant struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	// Display is, for a folder grant only, text to show in place of the path
	// (see DisplayPath). It names nothing the page can use.
	Display string `json:"display,omitempty"`
}

var extRe = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)

func (o ChooseOptions) validate(kind DialogKind) error {
	if len(o.Title) > maxTitleBytes || !utf8.ValidString(o.Title) || len(o.Filters) > maxFilters {
		return ErrInvalidPath
	}
	for _, r := range o.Title {
		if r < 0x20 || r == 0x7f {
			return ErrInvalidPath
		}
	}
	for _, f := range o.Filters {
		if len(f.Name) > maxTitleBytes || !utf8.ValidString(f.Name) || len(f.Extensions) == 0 || len(f.Extensions) > maxFilterExts {
			return ErrInvalidPath
		}
		for _, r := range f.Name {
			if r < 0x20 || r == 0x7f || r == ';' {
				return ErrInvalidPath
			}
		}
		for _, e := range f.Extensions {
			if !extRe.MatchString(e) {
				return ErrInvalidPath
			}
		}
	}
	if o.DefaultName != "" {
		if kind != DialogSaveFile || checkComponent(o.DefaultName) != nil {
			return ErrInvalidPath
		}
	}
	if o.Multiple && kind != DialogOpenFile {
		return ErrInvalidPath
	}
	return nil
}

// dialogCooldown is how long after a cancelled dialog another is refused
// with ErrBusy.
const dialogCooldown = 750 * time.Millisecond

// choose shows one dialog and turns each picked path into a grant. Only one
// dialog is open at a time. The dialog call cannot be interrupted, so on
// cancellation the call returns at once and the answer, if any, is dropped
// without minting anything.
func (m *Manager) choose(ctx context.Context, kind DialogKind, opts ChooseOptions) ([]Grant, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := opts.validate(kind); err != nil {
		return nil, err
	}
	m.mu.RLock()
	dialogs := m.dialogs
	cooling := m.now().Before(m.dialogCooldownEnd)
	m.mu.RUnlock()
	if dialogs == nil {
		return nil, ErrDialog
	}
	if cooling {
		return nil, ErrBusy
	}
	select {
	case m.dialog <- struct{}{}:
	default:
		return nil, ErrBusy
	}
	type result struct {
		paths []string
		err   error
	}
	done := make(chan result, 1)
	req := DialogRequest{Kind: kind, Title: opts.Title, Filters: slices.Clone(opts.Filters), Multiple: opts.Multiple, DefaultName: opts.DefaultName}
	go func() {
		p, err := dialogs.Choose(ctx, req)
		if err == nil && len(p) == 0 {
			// Cancelled: a page that reopens the dialog in a loop would
			// otherwise trap the user in it.
			m.mu.Lock()
			m.dialogCooldownEnd = m.now().Add(dialogCooldown)
			m.mu.Unlock()
		}
		<-m.dialog // free the slot before answering, so a follow-up call is not refused
		done <- result{p, err}
	}()
	var res result
	select {
	case res = <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if res.err != nil {
		return nil, ErrDialog
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(res.paths) > m.limits.MaxDialogFiles || (!opts.Multiple && len(res.paths) > 1) {
		return nil, ErrDialog
	}
	grants := make([]Grant, 0, len(res.paths))
	for _, p := range res.paths {
		g, err := bindPath(kind, p)
		if err != nil {
			m.revoke(grants)
			return nil, err
		}
		token, err := m.grants.mint(g)
		if err != nil {
			m.revoke(grants)
			return nil, err
		}
		gr := Grant{Token: token, Name: g.displayName(), Kind: g.kind.String()}
		if g.kind == grantFolder {
			gr.Display = m.display(g.dir)
		}
		grants = append(grants, gr)
	}
	return grants, nil
}

func (m *Manager) revoke(gs []Grant) {
	for _, g := range gs {
		m.grants.mu.Lock()
		delete(m.grants.m, g.Token)
		m.grants.mu.Unlock()
	}
}

func (g grant) displayName() string {
	if g.name != "" {
		return g.name
	}
	return filepath.Base(g.dir)
}

// bindPath checks a path a dialog returned and resolves it to what a grant
// is bound to. A picked symlink is resolved here, once; after that the grant
// only reaches the resolved file and refuses a symlink in its place.
func bindPath(kind DialogKind, p string) (grant, error) {
	if p == "" || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return grant{}, ErrDialog
	}
	p = filepath.Clean(p)
	switch kind {
	case DialogFolder:
		dir, err := filepath.EvalSymlinks(p)
		if err != nil {
			return grant{}, ErrDialog
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return grant{}, ErrDialog
		}
		return grant{kind: grantFolder, dir: dir}, nil
	case DialogOpenFile:
		full, err := filepath.EvalSymlinks(p)
		if err != nil {
			return grant{}, ErrDialog
		}
		if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
			return grant{}, ErrDialog
		}
		return grant{kind: grantOpenFile, dir: filepath.Dir(full), name: filepath.Base(full)}, nil
	case DialogSaveFile:
		dir, err := filepath.EvalSymlinks(filepath.Dir(p))
		if err != nil {
			return grant{}, ErrDialog
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return grant{}, ErrDialog
		}
		name := filepath.Base(p)
		if checkComponent(name) != nil || len(name) > maxGrantNameSize {
			return grant{}, ErrDialog
		}
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err == nil && !fi.Mode().IsRegular() {
			return grant{}, ErrDialog
		}
		return grant{kind: grantSaveFile, dir: dir, name: name, existedAtPick: err == nil}, nil
	}
	return grant{}, ErrDialog
}

// ChooseOpenFile shows an open-file dialog.
func (m *Manager) ChooseOpenFile(ctx context.Context, o ChooseOptions) ([]Grant, error) {
	return m.choose(ctx, DialogOpenFile, o)
}

// ChooseSaveFile shows a save-file dialog.
func (m *Manager) ChooseSaveFile(ctx context.Context, o ChooseOptions) ([]Grant, error) {
	return m.choose(ctx, DialogSaveFile, o)
}

// ChooseFolder shows a select-folder dialog.
func (m *Manager) ChooseFolder(ctx context.Context, o ChooseOptions) ([]Grant, error) {
	return m.choose(ctx, DialogFolder, o)
}

// redeem consumes a token and opens the folder it is bound to.
func (m *Manager) redeem(ctx context.Context, token string, kind grantKind) (grant, *os.Root, error) {
	if err := ctx.Err(); err != nil {
		return grant{}, nil, err
	}
	g, err := m.grants.take(token, kind)
	if err != nil {
		return grant{}, nil, err
	}
	r, err := os.OpenRoot(g.dir)
	if err != nil {
		return grant{}, nil, mapFS(err)
	}
	return g, r, nil
}

// ReadGrant returns the content of the file a token stands for, up to
// MaxFileBytes. The token is used up.
func (m *Manager) ReadGrant(ctx context.Context, token string) ([]byte, error) {
	g, r, err := m.redeem(ctx, token, grantOpenFile)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readCapped(ctx, r, g.name, m.limits.MaxFileBytes)
}

// ReadGrantLimit is ReadGrant with a cap of the caller's own, used when it is
// lower than the service's: a file over it is ErrTooLarge and is not read.
// The token is used up either way.
func (m *Manager) ReadGrantLimit(ctx context.Context, token string, limit int64) ([]byte, error) {
	g, r, err := m.redeem(ctx, token, grantOpenFile)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return readCapped(ctx, r, g.name, min(limit, m.limits.MaxFileBytes))
}

// GrantInfo is what the webview may learn about a picked file without
// reading it.
type GrantInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// StatGrant returns the name and size of the regular file an open-file token
// stands for. The token is not used up.
func (m *Manager) StatGrant(ctx context.Context, token string) (GrantInfo, error) {
	if err := ctx.Err(); err != nil {
		return GrantInfo{}, err
	}
	g, err := m.grants.peek(token, grantOpenFile)
	if err != nil {
		return GrantInfo{}, err
	}
	r, err := os.OpenRoot(g.dir)
	if err != nil {
		return GrantInfo{}, mapFS(err)
	}
	defer r.Close()
	fi, err := r.Lstat(g.name)
	if err != nil {
		return GrantInfo{}, mapFS(err)
	}
	if !fi.Mode().IsRegular() {
		return GrantInfo{}, ErrNotRegular
	}
	return GrantInfo{Name: g.name, Size: fi.Size()}, nil
}

// WriteGrant writes the file a save-dialog token stands for, atomically. A
// new file is 0600. The token is used up.
//
// Replacing is only allowed if the picked file already existed when the
// dialog returned (see grant.existedAtPick). The shell cannot be relied on to
// have asked the user: Wails v3.1.0 sets no overwrite confirmation on its GTK3
// save dialog, and for Windows and macOS it relies on the platform default. A
// file that appeared after the pick is ErrExists.
func (m *Manager) WriteGrant(ctx context.Context, token string, data []byte) error {
	if int64(len(data)) > m.limits.MaxFileBytes {
		return ErrTooLarge
	}
	g, r, err := m.redeem(ctx, token, grantSaveFile)
	if err != nil {
		return err
	}
	defer r.Close()
	return m.writeAtomic(ctx, r, g.name, bytesReader(data), int64(len(data)), g.existedAtPick)
}

// ImportFile copies the file an open-dialog token stands for to dstRel in a
// writable root, replacing an existing file atomically. The token is used up.
func (m *Manager) ImportFile(ctx context.Context, token, root, dstRel string) error {
	dst, err := m.resolve(ctx, root, dstRel, write, false)
	if err != nil {
		return err
	}
	defer dst.close()
	g, r, err := m.redeem(ctx, token, grantOpenFile)
	if err != nil {
		return err
	}
	defer r.Close()
	return m.copyFileAtomic(ctx, r, g.name, dst.root, dst.rel, true)
}

// ExportFile copies the file at srcRel in a root to the place a save-dialog
// token stands for. As with WriteGrant, an existing target is only replaced if
// it already existed when the dialog returned. The token is used up.
func (m *Manager) ExportFile(ctx context.Context, root, srcRel, token string) error {
	src, err := m.resolve(ctx, root, srcRel, read, false)
	if err != nil {
		return err
	}
	defer src.close()
	g, r, err := m.redeem(ctx, token, grantSaveFile)
	if err != nil {
		return err
	}
	defer r.Close()
	return m.copyFileAtomic(ctx, src.root, src.rel, r, g.name, g.existedAtPick)
}

// ImportTree copies the whole folder a folder token stands for into a new
// folder dstRel in a writable root. Symlinks and special files inside make it
// fail; a failed copy leaves nothing behind. The token is used up.
func (m *Manager) ImportTree(ctx context.Context, token, root, dstRel string) error {
	dst, err := m.resolve(ctx, root, dstRel, write, false)
	if err != nil {
		return err
	}
	defer dst.close()
	if len(dst.spec.Suffixes) > 0 {
		return ErrInvalidPath
	}
	_, r, err := m.redeem(ctx, token, grantFolder)
	if err != nil {
		return err
	}
	defer r.Close()
	return m.copyTree(ctx, r, ".", dst.root, dst.rel)
}

// ExportTree copies the file or folder at srcRel in a root into a new entry
// called name inside the folder a folder token stands for. The token is used
// up.
func (m *Manager) ExportTree(ctx context.Context, root, srcRel, token, name string) error {
	if err := checkComponent(name); err != nil {
		return err
	}
	src, err := m.resolve(ctx, root, srcRel, read, false)
	if err != nil {
		return err
	}
	defer src.close()
	_, r, err := m.redeem(ctx, token, grantFolder)
	if err != nil {
		return err
	}
	defer r.Close()
	return m.copyTree(ctx, src.root, src.rel, r, name)
}
