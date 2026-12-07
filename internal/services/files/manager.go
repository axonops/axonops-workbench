package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Limits bound what one call can do. Zero fields take the defaults.
type Limits struct {
	// MaxFileBytes caps what is held in memory: ReadFile, WriteFile and the
	// size an AppendFile may reach.
	MaxFileBytes int64
	// MaxCopyBytes caps the bytes of one copy, single file or whole tree.
	MaxCopyBytes int64
	// MaxEntries caps the files and folders one copy visits.
	MaxEntries int
	// MaxListEntries caps one List result. A bigger folder is an error, not a
	// silently short list.
	MaxListEntries int
	// MaxDepth caps folder nesting inside a copy.
	MaxDepth int
	// MaxRemoveEntries caps the files and folders one RemoveTree call
	// deletes. It is a work budget, not a refusal: a bigger tree is removed
	// in as many calls as it takes, each making progress.
	MaxRemoveEntries int
	// MaxRemoveDepth caps folder nesting inside a RemoveTree.
	MaxRemoveDepth int
	// MaxGrants caps outstanding grants.
	MaxGrants int
	// MaxDialogFiles caps the files one dialog may return.
	MaxDialogFiles int
	// GrantTTL is how long a grant lives.
	GrantTTL time.Duration
}

// DefaultLimits are the caps used when a field of Limits is zero.
var DefaultLimits = Limits{
	MaxFileBytes:   32 << 20,
	MaxCopyBytes:   512 << 20,
	MaxEntries:     10000,
	MaxListEntries: 5000,
	MaxDepth:       32,
	// Electron's recursive remove had no limit; a large workspace must be
	// deletable, so these only stop runaway work.
	MaxRemoveEntries: 1_000_000,
	MaxRemoveDepth:   256,
	MaxGrants:        256,
	MaxDialogFiles:   64,
	GrantTTL:         5 * time.Minute,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxFileBytes > 0 {
		d.MaxFileBytes = l.MaxFileBytes
	}
	if l.MaxCopyBytes > 0 {
		d.MaxCopyBytes = l.MaxCopyBytes
	}
	if l.MaxEntries > 0 {
		d.MaxEntries = l.MaxEntries
	}
	if l.MaxListEntries > 0 {
		d.MaxListEntries = l.MaxListEntries
	}
	if l.MaxDepth > 0 {
		d.MaxDepth = l.MaxDepth
	}
	if l.MaxRemoveEntries > 0 {
		d.MaxRemoveEntries = l.MaxRemoveEntries
	}
	if l.MaxRemoveDepth > 0 {
		d.MaxRemoveDepth = l.MaxRemoveDepth
	}
	if l.MaxGrants > 0 {
		d.MaxGrants = l.MaxGrants
	}
	if l.MaxDialogFiles > 0 {
		d.MaxDialogFiles = l.MaxDialogFiles
	}
	if l.GrantTTL > 0 {
		d.GrantTTL = l.GrantTTL
	}
	return d
}

// RootSpec describes one root.
type RootSpec struct {
	// Name is what the webview calls the root.
	Name string
	// Dir is the absolute folder. A read-write root's folder is created
	// (0700) on first write if it is missing.
	Dir      string
	ReadOnly bool
	// Suffixes, when set, make the root a flat folder of files whose names end
	// in one of them (for example ".blob"): no sub-folders, no other names.
	Suffixes []string

	// adopted marks a root made from a folder the user chose; keep stops the
	// folder from being created when it is missing.
	adopted, keep bool
}

var rootNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

// Option customises a Manager.
type Option func(*Manager)

// WithLimits replaces the default caps.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithClock replaces time.Now, for tests.
func WithClock(now func() time.Time) Option { return func(m *Manager) { m.now = now } }

// WithDialogs sets the native dialog implementation. Without one the Choose
// methods fail with ErrDialog.
func WithDialogs(d Dialogs) Option { return func(m *Manager) { m.dialogs = d } }

// WithProtected lists folders the app keeps for itself (its configuration and
// data folders). A folder the user picks is refused as a root when it is one
// of them, inside one, or holds one, so a root can never reach the keys and
// settings the built-in roots leave out.
func WithProtected(dirs ...string) Option {
	return func(m *Manager) {
		for _, d := range dirs {
			if filepath.IsAbs(d) {
				m.protected = append(m.protected, filepath.Clean(d))
			}
		}
	}
}

// Manager does the filesystem work for Go code. It must not be registered as
// a webview service: it can add roots and sweep temp files.
type Manager struct {
	limits  Limits
	now     func() time.Time
	dialogs Dialogs
	grants  *grantTable
	dialog  chan struct{} // one dialog at a time

	protected []string
	home      string

	mu    sync.RWMutex
	roots map[string]RootSpec
	// dialogCooldownEnd is when dialogs may be opened again after one was
	// cancelled.
	dialogCooldownEnd time.Time

	// beforeRename lets tests fail an atomic write after the temp file is
	// complete.
	beforeRename func() error
}

// NewManager returns a Manager serving roots.
func NewManager(roots []RootSpec, opts ...Option) (*Manager, error) {
	m := &Manager{
		limits: DefaultLimits,
		now:    time.Now,
		roots:  make(map[string]RootSpec, len(roots)),
		dialog: make(chan struct{}, 1),
	}
	for _, o := range opts {
		o(m)
	}
	m.grants = newGrantTable(m.limits.MaxGrants, m.limits.GrantTTL, func() time.Time { return m.now() })
	for _, r := range roots {
		if err := m.AddRoot(r); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// AddRoot registers another root, for example a workspace folder the user
// chose in an earlier session. It is Go-only; the webview cannot add roots.
func (m *Manager) AddRoot(r RootSpec) error { return m.addRoot(r, false) }

func (m *Manager) addRoot(r RootSpec, adopted bool) error {
	r.adopted = adopted
	r.keep = adopted
	if !rootNameRe.MatchString(r.Name) {
		return fmt.Errorf("files: bad root name %q", r.Name)
	}
	if !filepath.IsAbs(r.Dir) {
		return fmt.Errorf("files: root %q: folder is not absolute", r.Name)
	}
	for _, s := range r.Suffixes {
		if len(s) < 2 || s[0] != '.' || strings.ContainsAny(s, `/\`) {
			return fmt.Errorf("files: root %q: bad suffix %q", r.Name, s)
		}
	}
	r.Dir = filepath.Clean(r.Dir)
	r.Suffixes = slices.Clone(r.Suffixes)
	if adopted {
		dir, ok := adoptableDir(r.Dir)
		if !ok {
			return fmt.Errorf("files: root %q: folder is not usable", r.Name)
		}
		r.Dir = dir
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if adopted && (m.overlapsApp(r.Dir) || m.nestsAdopted(r.Name, r.Dir)) {
		return fmt.Errorf("files: root %q: folder is not usable", r.Name)
	}
	if _, dup := m.roots[r.Name]; dup {
		return fmt.Errorf("files: root %q already exists", r.Name)
	}
	m.roots[r.Name] = r
	return nil
}

// AdoptFolder turns a folder grant into a root called name. The root is
// exactly the granted folder, never its parent. The token is used up. Go code
// that keeps the folder (a workspace manifest) reads it with RootDir and
// registers it again with RestoreRoot at the next start.
func (m *Manager) AdoptFolder(ctx context.Context, token, name string) error {
	g, r, err := m.redeem(ctx, token, grantFolder)
	if err != nil {
		return err
	}
	_ = r.Close()
	if err := m.addRoot(RootSpec{Name: name, Dir: g.dir}, true); err != nil {
		return ErrInvalidPath
	}
	return nil
}

// TakeFolder redeems a folder grant and returns the folder, with symlinks
// resolved, to Go code that checks and keeps it (a setting). The token is used
// up. It is not part of Service: no page gets a path back.
func (m *Manager) TakeFolder(ctx context.Context, token string) (string, error) {
	g, r, err := m.redeem(ctx, token, grantFolder)
	if err != nil {
		return "", err
	}
	_ = r.Close()
	return g.dir, nil
}

// TakeFile redeems an open-file grant and returns the path of the file, with
// symlinks resolved, to Go code that checks and keeps it (a program the person
// approved). The token is used up. It is not part of Service: no page gets a
// path back.
func (m *Manager) TakeFile(ctx context.Context, token string) (string, error) {
	g, r, err := m.redeem(ctx, token, grantOpenFile)
	if err != nil {
		return "", err
	}
	defer r.Close()
	fi, err := r.Lstat(g.name)
	if err != nil {
		return "", mapFS(err)
	}
	if !fi.Mode().IsRegular() {
		return "", ErrNotRegular
	}
	return filepath.Join(g.dir, g.name), nil
}

// RestoreRoot registers a folder kept from an earlier AdoptFolder. Unlike
// AddRoot it refuses folders the app keeps for itself, and the folder is not created if it is
// missing: a folder on a drive that is not mounted stays unreadable instead
// of being rebuilt in its place.
func (m *Manager) RestoreRoot(name, dir string) error {
	return m.addRoot(RootSpec{Name: name, Dir: dir}, true)
}

// RemoveRoot forgets a root added by AdoptFolder or RestoreRoot. The built-in
// roots cannot be removed. Nothing in the folder is touched.
func (m *Manager) RemoveRoot(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.roots[name]
	if !ok {
		return ErrUnknownRoot
	}
	if !r.adopted {
		return ErrReadOnly
	}
	delete(m.roots, name)
	return nil
}

// adoptableDir returns the folder an adopted root will use. A folder that
// exists must be a folder, and is used with its links resolved: the name kept
// from an earlier session may have become a link since, and the checks below
// must see where it leads. A folder that is missing (an unmounted drive) is
// kept as it is and stays unreadable.
func adoptableDir(dir string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return dir, true
	}
	if fi, err := os.Stat(resolved); err != nil || !fi.IsDir() {
		return "", false
	}
	return resolved, true
}

// overlapsApp says whether dir is, is inside, or holds a protected folder or
// the folder of a built-in root. The caller holds m.mu.
func (m *Manager) overlapsApp(dir string) bool {
	check := func(other string) bool {
		if resolved, err := filepath.EvalSymlinks(other); err == nil {
			other = resolved
		}
		return overlap(dir, other, foldsCase())
	}
	for _, p := range m.protected {
		if check(p) {
			return true
		}
	}
	for _, r := range m.roots {
		if !r.adopted && check(r.Dir) {
			return true
		}
	}
	return false
}

// nestsAdopted says whether dir lies inside, or holds, the folder of another
// adopted root. Two workspaces may share one folder, but removing a
// workspace must never reach into another one's. The caller holds m.mu.
func (m *Manager) nestsAdopted(name, dir string) bool {
	for _, r := range m.roots {
		if r.adopted && r.Name != name && r.Dir != dir && overlap(dir, r.Dir, foldsCase()) {
			return true
		}
	}
	return false
}

// foldsCase says whether the platform's file names are matched without regard
// to case (Windows, and macOS by default).
func foldsCase() bool { return runtime.GOOS == "windows" || runtime.GOOS == "darwin" }

// overlap reports whether one of two cleaned absolute paths is the other or
// below it.
func overlap(a, b string, fold bool) bool {
	return within(a, b, fold) || within(b, a, fold)
}

// within reports whether child is dir or below it. Both are cleaned absolute
// paths.
func within(dir, child string, fold bool) bool {
	if fold {
		dir, child = strings.ToLower(dir), strings.ToLower(child)
	}
	if dir == child {
		return true
	}
	return strings.HasPrefix(child, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// SetDialogs sets the native dialog implementation after construction, for
// shells that only have one once the application exists.
func (m *Manager) SetDialogs(d Dialogs) {
	m.mu.Lock()
	m.dialogs = d
	m.mu.Unlock()
}

// RootDir returns the absolute folder of a root, for Go code that must hand a
// path to a child process. It exists on Manager only.
func (m *Manager) RootDir(name string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.roots[name]
	return r.Dir, ok
}

// RootDirs returns the absolute folder of every root, sorted, for Go code that
// must keep something out of them (the webview can write there). It exists on
// Manager only.
func (m *Manager) RootDirs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.roots))
	for _, r := range m.roots {
		out = append(out, r.Dir)
	}
	slices.Sort(out)
	return out
}

// RootInfo describes a root to the webview.
type RootInfo struct {
	Name     string `json:"name"`
	ReadOnly bool   `json:"readOnly"`
}

// Roots lists the roots, sorted by name.
func (m *Manager) Roots() []RootInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]RootInfo, 0, len(m.roots))
	for _, r := range m.roots {
		out = append(out, RootInfo{Name: r.Name, ReadOnly: r.ReadOnly})
	}
	slices.SortFunc(out, func(a, b RootInfo) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Kind names what a directory entry is.
const (
	KindFile    = "file"
	KindDir     = "dir"
	KindSymlink = "symlink"
	KindOther   = "other"
)

// Info describes one file or folder. Names are the last path component only.
type Info struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"` // Unix milliseconds
}

func infoOf(fi fs.FileInfo) Info {
	k := KindOther
	switch m := fi.Mode(); {
	case m.IsRegular():
		k = KindFile
	case m.IsDir():
		k = KindDir
	case m&fs.ModeSymlink != 0:
		k = KindSymlink
	}
	return Info{Name: fi.Name(), Kind: k, Size: fi.Size(), Modified: fi.ModTime().UnixMilli()}
}

// target is a validated root, relative path pair with the root opened.
type target struct {
	root *os.Root
	spec RootSpec
	rel  string
}

func (t target) close() { _ = t.root.Close() }

type access int

const (
	read access = iota
	write
)

// resolve validates the request and opens the root. For writes the root's
// folder is created if it is missing.
func (m *Manager) resolve(ctx context.Context, name, rel string, acc access, allowDot bool) (target, error) {
	if err := ctx.Err(); err != nil {
		return target{}, err
	}
	m.mu.RLock()
	spec, ok := m.roots[name]
	m.mu.RUnlock()
	if !ok {
		return target{}, ErrUnknownRoot
	}
	if acc == write && spec.ReadOnly {
		return target{}, ErrReadOnly
	}
	clean, err := cleanRel(rel, allowDot)
	if err != nil {
		return target{}, err
	}
	if err := spec.allows(clean); err != nil {
		return target{}, err
	}
	if acc == write && !spec.keep {
		if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
			return target{}, mapFS(err)
		}
	}
	r, err := os.OpenRoot(spec.Dir)
	if err != nil {
		return target{}, mapFS(err)
	}
	return target{root: r, spec: spec, rel: clean}, nil
}

// allows applies the flat-folder rule of a suffix root. "." (list the root)
// is always fine.
func (s RootSpec) allows(clean string) error {
	if len(s.Suffixes) == 0 || clean == "." {
		return nil
	}
	if strings.ContainsRune(clean, filepath.Separator) {
		return ErrInvalidPath
	}
	for _, suf := range s.Suffixes {
		if strings.HasSuffix(clean, suf) && len(clean) > len(suf) {
			return nil
		}
	}
	return ErrInvalidPath
}

// Stat describes the target without following a final symlink.
func (m *Manager) Stat(ctx context.Context, root, rel string) (Info, error) {
	t, err := m.resolve(ctx, root, rel, read, true)
	if err != nil {
		return Info{}, err
	}
	defer t.close()
	fi, err := t.root.Lstat(t.rel)
	if err != nil {
		return Info{}, mapFS(err)
	}
	return infoOf(fi), nil
}

// Exists reports whether the target exists. Only "does not exist" is false;
// any other failure is an error.
func (m *Manager) Exists(ctx context.Context, root, rel string) (bool, error) {
	_, err := m.Stat(ctx, root, rel)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNotFound):
		return false, nil
	}
	return false, err
}

// List returns the entries of a folder sorted by name. In a suffix root only
// matching names are shown. Over MaxListEntries it fails with ErrTooMany.
func (m *Manager) List(ctx context.Context, root, rel string) ([]Info, error) {
	t, err := m.resolve(ctx, root, rel, read, true)
	if err != nil {
		return nil, err
	}
	defer t.close()
	fi, err := t.root.Lstat(t.rel)
	if err != nil {
		return nil, mapFS(err)
	}
	if !fi.IsDir() {
		return nil, ErrNotRegular
	}
	d, err := t.root.Open(t.rel)
	if err != nil {
		return nil, mapFS(err)
	}
	defer d.Close()
	var out []Info
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			if t.spec.allows(e.Name()) != nil {
				continue
			}
			if len(out) >= m.limits.MaxListEntries {
				return nil, ErrTooMany
			}
			ei, ierr := e.Info()
			if ierr != nil {
				if errors.Is(ierr, fs.ErrNotExist) {
					continue // removed while listing
				}
				return nil, mapFS(ierr)
			}
			out = append(out, infoOf(ei))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, mapFS(err)
		}
	}
	slices.SortFunc(out, func(a, b Info) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// ReadFile returns the content of a regular file, up to MaxFileBytes.
func (m *Manager) ReadFile(ctx context.Context, root, rel string) ([]byte, error) {
	t, err := m.resolve(ctx, root, rel, read, false)
	if err != nil {
		return nil, err
	}
	defer t.close()
	return readCapped(ctx, t.root, t.rel, m.limits.MaxFileBytes)
}

// readCapped reads one regular file below r, never following a symlink at the
// final component and never reading more than max bytes.
func readCapped(ctx context.Context, r *os.Root, rel string, max int64) ([]byte, error) {
	f, size, err := openRegular(r, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if size > max {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(ctxReader{ctx, f}, max+1))
	if err != nil {
		return nil, mapFS(err)
	}
	if int64(len(data)) > max {
		return nil, ErrTooLarge
	}
	return data, nil
}

// openRegular opens rel for reading after checking, before and after the
// open, that it is a regular file.
func openRegular(r *os.Root, rel string) (*os.File, int64, error) {
	fi, err := r.Lstat(rel)
	if err != nil {
		return nil, 0, mapFS(err)
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, ErrNotRegular
	}
	f, err := r.OpenFile(rel, os.O_RDONLY|noFollow|nonBlock, 0)
	if err != nil {
		return nil, 0, mapFS(err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, mapFS(err)
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, 0, ErrNotRegular
	}
	return f, st.Size(), nil
}

// WriteFile replaces or creates a regular file atomically: the data goes to a
// temp file in the same folder, is synced, and is renamed over the target. An
// existing file keeps its permissions; a new file is 0600. The folder must
// exist.
func (m *Manager) WriteFile(ctx context.Context, root, rel string, data []byte) error {
	if int64(len(data)) > m.limits.MaxFileBytes {
		return ErrTooLarge
	}
	t, err := m.resolve(ctx, root, rel, write, false)
	if err != nil {
		return err
	}
	defer t.close()
	return m.writeAtomic(ctx, t.root, t.rel, bytesReader(data), int64(len(data)), true)
}

// AppendFile appends to a regular file, creating it (0600) if needed. The
// file may not grow past MaxFileBytes. The folder must exist.
func (m *Manager) AppendFile(ctx context.Context, root, rel string, data []byte) error {
	if int64(len(data)) > m.limits.MaxFileBytes {
		return ErrTooLarge
	}
	t, err := m.resolve(ctx, root, rel, write, false)
	if err != nil {
		return err
	}
	defer t.close()
	if fi, err := t.root.Lstat(t.rel); err == nil {
		if !fi.Mode().IsRegular() {
			return ErrNotRegular
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return mapFS(err)
	}
	f, err := t.root.OpenFile(t.rel, os.O_WRONLY|os.O_APPEND|os.O_CREATE|noFollow|nonBlock, 0o600)
	if err != nil {
		return mapFS(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return mapFS(err)
	}
	if !st.Mode().IsRegular() {
		return ErrNotRegular
	}
	if st.Size()+int64(len(data)) > m.limits.MaxFileBytes {
		return ErrTooLarge
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return mapFS(err)
	}
	return mapFS(f.Close())
}

// Mkdir creates a folder and its missing parents (0700). An existing folder is
// not an error, an existing file is. Suffix roots have no sub-folders.
func (m *Manager) Mkdir(ctx context.Context, root, rel string) error {
	t, err := m.resolve(ctx, root, rel, write, false)
	if err != nil {
		return err
	}
	defer t.close()
	if len(t.spec.Suffixes) > 0 {
		return ErrInvalidPath
	}
	if err := t.root.MkdirAll(t.rel, 0o700); err != nil {
		return mapFS(err)
	}
	return nil
}

// Remove deletes one file or one empty folder.
func (m *Manager) Remove(ctx context.Context, root, rel string) error {
	t, err := m.resolve(ctx, root, rel, write, false)
	if err != nil {
		return err
	}
	defer t.close()
	if err := t.root.Remove(t.rel); err != nil {
		return mapFS(err)
	}
	return nil
}

// RemoveTree deletes a file or a folder with everything below it. Symlinks
// inside are removed, never followed. The tree is deleted depth-first as it is
// walked, with no up-front count, so a big workspace is fine. One call deletes
// at most MaxRemoveEntries entries and descends at most MaxRemoveDepth
// folders; past either it stops with ErrTooMany, and cancellation stops it
// with the context's error. In both cases what was already deleted stays
// deleted and calling RemoveTree again continues where it stopped.
func (m *Manager) RemoveTree(ctx context.Context, root, rel string) error {
	t, err := m.resolve(ctx, root, rel, write, false)
	if err != nil {
		return err
	}
	defer t.close()
	rm := &remover{ctx: ctx, r: t.root, maxEntries: m.limits.MaxRemoveEntries, maxDepth: m.limits.MaxRemoveDepth}
	return rm.node(t.rel, true, 1)
}

// remover deletes a tree below one os.Root.
type remover struct {
	ctx        context.Context
	r          *os.Root
	n          int
	maxEntries int
	maxDepth   int
}

// spend counts one deletion against the budget. Only deletions count, never
// visits, so every call that stops on the budget has made progress and a
// retry gets further, however the tree is shaped.
func (rm *remover) spend() error {
	if err := rm.ctx.Err(); err != nil {
		return err
	}
	if rm.n >= rm.maxEntries {
		return ErrTooMany
	}
	rm.n++
	return nil
}

// node removes rel. Whether it is a folder is decided with Lstat, so a
// symlink (to a folder or not) is a plain entry that is unlinked.
func (rm *remover) node(rel string, top bool, depth int) error {
	if err := rm.ctx.Err(); err != nil {
		return err
	}
	fi, err := rm.r.Lstat(rel)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist) && !top:
		return nil // removed by someone else meanwhile
	default:
		return mapFS(err)
	}
	if !fi.IsDir() {
		if err := rm.spend(); err != nil {
			return err
		}
		if err := rm.r.Remove(rel); err != nil && !(errors.Is(err, fs.ErrNotExist) && !top) {
			return mapFS(err)
		}
		return nil
	}
	if depth > rm.maxDepth {
		return ErrTooMany
	}
	// Read one batch, close the folder, delete the batch, and read again from
	// the start: nothing is deleted while a listing is open, and only one
	// handle is ever held at a time per level.
	for {
		names, err := rm.batch(rel)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			break
		}
		for _, name := range names {
			if err := rm.node(filepath.Join(rel, name), false, depth+1); err != nil {
				return err
			}
		}
	}
	if err := rm.spend(); err != nil {
		return err
	}
	if err := rm.r.Remove(rel); err != nil {
		return mapFS(err)
	}
	return nil
}

// batch lists up to 256 names of the folder rel, opened without following a
// link and checked to be a folder on the handle.
func (rm *remover) batch(rel string) ([]string, error) {
	d, err := rm.r.OpenFile(rel, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, mapFS(err)
	}
	defer d.Close()
	if st, err := d.Stat(); err != nil {
		return nil, mapFS(err)
	} else if !st.IsDir() {
		return nil, ErrNotRegular
	}
	names, err := d.Readdirnames(256)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, mapFS(err)
	}
	return names, nil
}

// Rename moves a file or folder inside one root. The destination must not
// exist. On Linux that is enforced by the kernel (renameat2 with
// RENAME_NOREPLACE); on other platforms it is an Lstat check followed by the
// rename, so a destination created in between would be replaced.
func (m *Manager) Rename(ctx context.Context, root, from, to string) error {
	src, err := m.resolve(ctx, root, from, write, false)
	if err != nil {
		return err
	}
	defer src.close()
	dstRel, err := cleanRel(to, false)
	if err != nil {
		return err
	}
	if err := src.spec.allows(dstRel); err != nil {
		return err
	}
	if _, err := src.root.Lstat(dstRel); err == nil {
		return ErrExists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return mapFS(err)
	}
	if isInside(src.rel, dstRel) {
		return ErrInvalidPath
	}
	if err := renameNoReplace(src.root, src.rel, dstRel); err != nil {
		return mapFS(err)
	}
	return nil
}

// Copy copies a file or a folder tree inside one root. The destination must
// not exist. Symlinks and special files make the copy fail; a failed copy
// leaves no partial destination.
func (m *Manager) Copy(ctx context.Context, root, from, to string) error {
	src, err := m.resolve(ctx, root, from, write, false)
	if err != nil {
		return err
	}
	defer src.close()
	dstRel, err := cleanRel(to, false)
	if err != nil {
		return err
	}
	if err := src.spec.allows(dstRel); err != nil {
		return err
	}
	if isInside(src.rel, dstRel) {
		return ErrInvalidPath
	}
	return m.copyTree(ctx, src.root, src.rel, src.root, dstRel)
}
