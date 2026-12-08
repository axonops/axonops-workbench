//go:build bdd

package bdd_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// Step wiring for the files service. Behaviour is driven through files.Service,
// the type bound to the web view. files.Manager is only used to build the
// service. The on-disk checks (Then steps) read the scenario's temporary
// folders directly, so they do not depend on the service under test.

// fakeClock is the injected clock, so grant lifetimes never depend on wall time.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// filesState is the files part of a scenario. godog builds a new world per
// scenario, so nothing here is shared.
type filesState struct {
	mgr       *files.Manager // for steps of services that compose the files service
	svc       *files.Service
	limits    files.Limits
	clock     *fakeClock
	dlg       *fakeDialogs
	noDialogs bool
	dirs      map[string]string // root name -> folder, always below w.dir
	outside   string            // a folder that belongs to no root
	cancelled bool

	text   string
	data   []byte
	list   []files.Info
	info   files.Info
	exists bool
	roots  []files.RootInfo

	grants  []files.Grant // result of the last dialog call
	pending *pendingDialog
	wins    int
	refused int
	seq     int
}

const (
	holderRe = `(the "[^"]*" root|the outside folder)`
	rootRe   = `the "([^"]*)" root`
	// forgedToken is well formed (64 hex digits) but was never issued.
	forgedToken = "0000000000000000000000000000000000000000000000000000000000000000"
)

func (w *world) filesService() error {
	if w.dir == "" {
		if err := w.anEmptyWorkbenchFolder(); err != nil {
			return err
		}
	}
	f := &w.fl
	f.outside = filepath.Join(w.dir, "outside")
	if err := os.MkdirAll(f.outside, 0o700); err != nil {
		return err
	}
	f.clock = &fakeClock{t: defaultClock}
	f.dlg = &fakeDialogs{}
	return w.filesRebuild()
}

// filesRebuild builds the service over the layout the app uses (DefaultRoots)
// with every folder below the scenario's temporary folder. The guard makes
// sure no scenario can ever reach the real application data.
func (w *world) filesRebuild() error {
	f := &w.fl
	specs := files.DefaultRoots("linux", true, "", w.dir, w.logDir, filepath.Join(w.dir, "temp"))
	opts := []files.Option{files.WithLimits(f.limits), files.WithClock(f.clock.now)}
	if !f.noDialogs {
		opts = append(opts, files.WithDialogs(f.dlg))
	}
	m, err := files.NewManager(specs, opts...)
	if err != nil {
		return err
	}
	f.dirs = map[string]string{}
	for _, s := range specs {
		dir, ok := m.RootDir(s.Name)
		if !ok || !strings.HasPrefix(dir, w.dir+string(filepath.Separator)) {
			return fmt.Errorf("root %q is at %q, outside the scenario folder: refusing to run", s.Name, dir)
		}
		f.dirs[s.Name] = dir
	}
	f.mgr = m
	f.svc = files.NewService(m)
	return nil
}

func (w *world) filesLimit(set func(*files.Limits)) error {
	set(&w.fl.limits)
	return w.filesRebuild()
}

func (w *world) noNativeDialogs() error {
	w.fl.noDialogs = true
	return w.filesRebuild()
}

func (w *world) filesCtx() context.Context {
	if w.fl.cancelled {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	return context.Background()
}

// filesCall runs one service call with a deadline so a call that wrongly blocks
// (a named pipe, say) fails the scenario instead of hanging the suite.
func (w *world) filesCall(fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		return errors.New("the call did not return within 10 seconds")
	}
}

// ---- Given: limits, clock ----

func (w *world) timePasses(n int) error {
	w.fl.clock.advance(time.Duration(n) * time.Second)
	return nil
}

// ---- Given: on-disk state ----

func (w *world) holderDir(h string) (string, error) {
	if h == "the outside folder" {
		return w.fl.outside, nil
	}
	name := strings.TrimSuffix(strings.TrimPrefix(h, `the "`), `" root`)
	dir, ok := w.fl.dirs[name]
	if !ok {
		return "", fmt.Errorf("the scenario refers to a root %q the service does not have", name)
	}
	return dir, nil
}

func (w *world) holderPath(h, rel string) (string, error) {
	dir, err := w.holderDir(h)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.FromSlash(rel)), nil
}

func (w *world) seedFile(h, rel, content string, mode os.FileMode) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Chmod(p, mode)
}

func (w *world) holdsAFile(h, rel, content string) error {
	return w.seedFile(h, rel, content, 0o600)
}

func (w *world) holdsAFileWithMode(h, rel, content, mode string) error {
	m, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		return err
	}
	return w.seedFile(h, rel, content, os.FileMode(m))
}

func (w *world) holdsAFileOfSize(h, rel string, n int) error {
	return w.seedFile(h, rel, strings.Repeat("x", n), 0o600)
}

func (w *world) holdsAFolder(h, rel string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	return os.MkdirAll(p, 0o700)
}

func (w *world) holdsAFolderWithFiles(h, rel string, n int) error {
	for i := 0; i < n; i++ {
		if err := w.seedFile(h, fmt.Sprintf("%s/f%02d", rel, i), "x", 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (w *world) holdsALink(h, rel, target string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	var dest string
	switch {
	case target == "the outside folder":
		dest = w.fl.outside
	case strings.HasPrefix(target, "the outside file "):
		dest = filepath.Join(w.fl.outside, strings.Trim(strings.TrimPrefix(target, "the outside file "), `"`))
	default: // its own file "name"
		own, derr := w.holderPath(h, strings.Trim(strings.TrimPrefix(target, "its own file "), `"`))
		if derr != nil {
			return derr
		}
		dest = own
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.Symlink(dest, p)
}

func (w *world) holdsANamedPipe(h, rel string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return mkfifo(p)
}

// aFolderIsReadOnly makes a folder refuse new entries. Permission bits mean
// nothing to the superuser, so the scenario is skipped there rather than
// passing for the wrong reason.
func (w *world) aFolderIsReadOnly(rel, h string) error {
	if os.Geteuid() == 0 {
		return godog.ErrSkip
	}
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	if err := os.Chmod(p, 0o500); err != nil {
		return err
	}
	w.onCleanup(func() { _ = os.Chmod(p, 0o700) })
	return nil
}

func (w *world) theConfigFolderHolds(name, content string) error {
	// <base>/data/workspaces -> <base>/config
	base := filepath.Dir(filepath.Dir(w.fl.dirs[files.RootWorkspaces]))
	p := filepath.Join(base, "config", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o600)
}

func (w *world) theConfigFolderStillHolds(name, content string) error {
	base := filepath.Dir(filepath.Dir(w.fl.dirs[files.RootWorkspaces]))
	b, err := os.ReadFile(filepath.Join(base, "config", name))
	if err != nil {
		return err
	}
	if string(b) != content {
		return fmt.Errorf("config file changed: got %q, want %q", b, content)
	}
	return nil
}

// ---- Path hazards ----

// pathHazard turns a consumer-language name into the awkward path it stands
// for. Gherkin cannot carry NUL bytes or 1 KiB strings readably.
func (w *world) pathHazard(name string) (string, error) {
	switch name {
	case "parent traversal":
		return "../outside/secret.txt", nil
	case "embedded parent traversal":
		return "a/../../outside/secret.txt", nil
	case "absolute path to the outside file":
		return filepath.Join(w.fl.outside, "secret.txt"), nil
	case "backslash separators":
		return `..\outside\secret.txt`, nil
	case "drive letter":
		return `C:\secret.txt`, nil
	case "control character":
		return "a\nb", nil
	case "NUL byte":
		return "a\x00b", nil
	case "delete character":
		return "a\x7fb", nil
	case "invalid UTF-8":
		return "\xff\xfe", nil
	case "doubled slash":
		return "a//b", nil
	case "trailing slash":
		return "a/", nil
	case "leading dot segment":
		return "./a", nil
	case "inner dot segment":
		return "a/./b", nil
	case "empty path":
		return "", nil
	case "name of 256 characters":
		return strings.Repeat("a", 256), nil
	case "name of 255 characters":
		return strings.Repeat("a", 255), nil
	case "path of 1029 bytes":
		return strings.Join([]string{strings.Repeat("a", 205), strings.Repeat("b", 205), strings.Repeat("c", 205), strings.Repeat("d", 205), strings.Repeat("e", 205)}, "/"), nil
	case "33 levels":
		return strings.TrimSuffix(strings.Repeat("d/", 33), "/"), nil
	case "32 levels":
		return strings.TrimSuffix(strings.Repeat("d/", 32), "/"), nil
	}
	return "", fmt.Errorf("unknown path hazard %q", name)
}

// ---- Operations ----

var (
	allFilesOps = []string{
		"read text", "read bytes", "write", "append", "make folder", "remove", "remove tree",
		"rename from", "rename to", "copy from", "copy to", "stat", "exists", "list",
		"import file", "import tree", "export file", "export tree",
	}
	changingFilesOps = []string{
		"write", "append", "make folder", "remove", "remove tree", "rename from", "rename to",
		"copy from", "copy to", "import file", "import tree",
	}
)

// filesOp performs one named operation. Two-path operations use a fixed,
// valid second path; grant operations use a well-formed token that was never
// issued, so any refusal before the token is looked at shows up as the error.
func (w *world) filesOp(op, root, p string) error {
	s, ctx := w.fl.svc, w.filesCtx()
	switch op {
	case "read text":
		_, err := s.ReadText(ctx, root, p)
		return err
	case "read bytes":
		_, err := s.ReadBytes(ctx, root, p)
		return err
	case "write":
		return s.WriteText(ctx, root, p, "x")
	case "append":
		return s.AppendText(ctx, root, p, "x")
	case "make folder":
		return s.Mkdir(ctx, root, p)
	case "remove":
		return s.Remove(ctx, root, p)
	case "remove tree":
		return s.RemoveTree(ctx, root, p)
	case "rename from":
		return s.Rename(ctx, root, p, "moved.txt")
	case "rename to":
		return s.Rename(ctx, root, "in.txt", p)
	case "copy from":
		return s.Copy(ctx, root, p, "copied.txt")
	case "copy to":
		return s.Copy(ctx, root, "in.txt", p)
	case "stat":
		_, err := s.Stat(ctx, root, p)
		return err
	case "exists":
		_, err := s.Exists(ctx, root, p)
		return err
	case "list":
		_, err := s.List(ctx, root, p)
		return err
	case "import file":
		return s.ImportFile(ctx, forgedToken, root, p)
	case "import tree":
		return s.ImportTree(ctx, forgedToken, root, p)
	case "export file":
		return s.ExportFile(ctx, root, p, forgedToken)
	case "export tree":
		return s.ExportTree(ctx, root, p, forgedToken, "n")
	}
	return fmt.Errorf("unknown operation %q", op)
}

func (w *world) attemptTo(op, p, root string) error {
	return w.record(w.filesCall(func() error { return w.filesOp(op, root, p) }))
}

func (w *world) attemptToOnHazard(op, hazard, root string) error {
	p, err := w.pathHazard(hazard)
	if err != nil {
		return err
	}
	return w.attemptTo(op, p, root)
}

// attemptEvery runs every operation and records one error: the shared one if
// all operations failed the same way, otherwise the first that differed, named,
// so a scenario fails loudly when a single operation behaves differently.
func (w *world) attemptEvery(ops []string, p, root string) error {
	var first error
	for i, op := range ops {
		err := w.filesCall(func() error { return w.filesOp(op, root, p) })
		if err == nil {
			return w.record(fmt.Errorf("operation %q unexpectedly succeeded", op))
		}
		if i == 0 {
			first = err
			continue
		}
		if !errors.Is(err, first) || !errors.Is(first, err) {
			return w.record(fmt.Errorf("operation %q failed with %v, but %q failed with %v", op, err, ops[0], first))
		}
	}
	return w.record(first)
}

func (w *world) attemptEveryOperation(changing, p, root string) error {
	ops := allFilesOps
	if changing != "" {
		ops = changingFilesOps
	}
	return w.attemptEvery(ops, p, root)
}

func (w *world) attemptEveryOperationOnHazard(changing, hazard, root string) error {
	p, err := w.pathHazard(hazard)
	if err != nil {
		return err
	}
	return w.attemptEveryOperation(changing, p, root)
}

func (w *world) iAskForTheRoots() error {
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.roots, err = w.fl.svc.Roots(w.filesCtx())
		return err
	}))
}

func (w *world) iReadText(p, root string) error {
	w.fl.text = ""
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.text, err = w.fl.svc.ReadText(w.filesCtx(), root, p)
		return err
	}))
}

func (w *world) iReadBytes(p, root string) error {
	w.fl.data = nil
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.data, err = w.fl.svc.ReadBytes(w.filesCtx(), root, p)
		return err
	}))
}

func (w *world) iWrite(text, p, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.WriteText(w.filesCtx(), root, p, text) }))
}

func (w *world) iWriteSize(n int, p, root string) error {
	return w.iWrite(strings.Repeat("x", n), p, root)
}

func parseBytes(s string) ([]byte, error) {
	var out []byte
	for _, f := range strings.Fields(s) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || n > 255 {
			return nil, fmt.Errorf("%q is not a byte value", f)
		}
		out = append(out, byte(n))
	}
	return out, nil
}

func (w *world) iWriteBytes(list, p, root string) error {
	data, err := parseBytes(list)
	if err != nil {
		return err
	}
	return w.record(w.filesCall(func() error { return w.fl.svc.WriteBytes(w.filesCtx(), root, p, data) }))
}

func (w *world) theBytesReadAre(list string) error {
	want, err := parseBytes(list)
	if err != nil {
		return err
	}
	if !bytes.Equal(w.fl.data, want) {
		return fmt.Errorf("read bytes %v, want %v", w.fl.data, want)
	}
	return nil
}

func (w *world) iAppend(text, p, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.AppendText(w.filesCtx(), root, p, text) }))
}

func (w *world) iAppendSize(n int, p, root string) error {
	return w.iAppend(strings.Repeat("x", n), p, root)
}

func (w *world) iList(p, root string) error {
	w.fl.list = nil
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.list, err = w.fl.svc.List(w.filesCtx(), root, p)
		return err
	}))
}

func (w *world) iStat(p, root string) error {
	w.fl.info = files.Info{}
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.info, err = w.fl.svc.Stat(w.filesCtx(), root, p)
		return err
	}))
}

func (w *world) iAskWhetherItExists(p, root string) error {
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.exists, err = w.fl.svc.Exists(w.filesCtx(), root, p)
		return err
	}))
}

func (w *world) iMakeFolder(p, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.Mkdir(w.filesCtx(), root, p) }))
}

func (w *world) iRemove(p, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.Remove(w.filesCtx(), root, p) }))
}

func (w *world) iRemoveTree(p, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.RemoveTree(w.filesCtx(), root, p) }))
}

func (w *world) iRename(from, to, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.Rename(w.filesCtx(), root, from, to) }))
}

func (w *world) iCopy(from, to, root string) error {
	return w.record(w.filesCall(func() error { return w.fl.svc.Copy(w.filesCtx(), root, from, to) }))
}

func (w *world) theCallersRequestIsCancelled() error {
	w.fl.cancelled = true
	return nil
}

func (w *world) theCallersRequestIsLive() error {
	w.fl.cancelled = false
	return nil
}

// ---- Then ----

func (w *world) theTextReadIs(want string) error {
	if w.fl.text != want {
		return fmt.Errorf("read %q, want %q", w.fl.text, want)
	}
	return nil
}

func (w *world) noContentIsReturned() error {
	if w.fl.text != "" || len(w.fl.data) != 0 {
		return fmt.Errorf("content was returned: text %q, %d bytes", w.fl.text, len(w.fl.data))
	}
	return nil
}

func (w *world) theListingIsExactly(want string) error {
	var names []string
	for _, i := range w.fl.list {
		names = append(names, i.Name)
	}
	if got := strings.Join(names, ", "); got != want {
		return fmt.Errorf("listing is %q, want %q", got, want)
	}
	return nil
}

// checkInfo compares an entry's kind and, for a file, its size. The size of a
// folder depends on the host file system, so it is never compared.
func checkInfo(i files.Info, word, size string) error {
	kind := map[string]string{"file": files.KindFile, "folder": files.KindDir, "link": files.KindSymlink, "special file": files.KindOther}[word]
	if i.Kind != kind {
		return fmt.Errorf("%q is a %s, want a %s (%s)", i.Name, i.Kind, word, kind)
	}
	if size != "" {
		if want, _ := strconv.ParseInt(size, 10, 64); i.Size != want {
			return fmt.Errorf("%q is %d bytes, want %d", i.Name, i.Size, want)
		}
	}
	return nil
}

func (w *world) theListingShows(name, kind, size string) error {
	for _, i := range w.fl.list {
		if i.Name == name {
			return checkInfo(i, kind, size)
		}
	}
	return fmt.Errorf("%q is not in the listing %v", name, w.fl.list)
}

func (w *world) thePathIsDescribedAs(kind, name, size string) error {
	if w.fl.info.Name != name {
		return fmt.Errorf("described as %q, want %q", w.fl.info.Name, name)
	}
	return checkInfo(w.fl.info, kind, size)
}

func (w *world) thePathExistsOrNot(state string) error {
	if got := w.fl.exists; got != (state == "exists") {
		return fmt.Errorf("the service says exists=%v, want the path %s", got, state)
	}
	return nil
}

func (w *world) theRootsAreExactly(t *godog.Table) error {
	var want []string
	for _, row := range t.Rows[1:] {
		want = append(want, row.Cells[0].Value+":"+row.Cells[1].Value)
	}
	var got []string
	for _, r := range w.fl.roots {
		got = append(got, r.Name+":"+map[bool]string{true: "read only", false: "read write"}[r.ReadOnly])
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("roots are %v, want %v", got, want)
	}
	return nil
}

func (w *world) holderHasFile(h, rel, content string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if string(b) != content {
		return fmt.Errorf("%s holds %q, want %q", rel, b, content)
	}
	return nil
}

func (w *world) holderHasFileOfSize(h, rel string, n int) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Size() != int64(n) {
		return fmt.Errorf("%s is %d bytes, want %d", rel, fi.Size(), n)
	}
	return nil
}

func (w *world) holderHasAnEntry(h, rel string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(p); err != nil {
		return fmt.Errorf("%s does not exist: %v", rel, err)
	}
	return nil
}

func (w *world) holderHasNoEntry(h, rel string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s exists (lstat error: %v)", rel, err)
	}
	return nil
}

func (w *world) holderHasEntryWithMode(h, rel, mode string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	want, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		return err
	}
	if got := fi.Mode().Perm(); got != os.FileMode(want) {
		return fmt.Errorf("%s has mode %04o, want %s", rel, got, mode)
	}
	return nil
}

func (w *world) holderHasLink(h, rel string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("%s is no longer a link", rel)
	}
	return nil
}

func (w *world) folderHoldsExactly(rel, h, want string) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, ", "); got != want {
		return fmt.Errorf("folder %q holds %q, want %q", rel, got, want)
	}
	return nil
}

func (w *world) folderHoldsEntries(rel, h string, n int) error {
	p, err := w.holderPath(h, rel)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return err
	}
	if len(entries) != n {
		return fmt.Errorf("folder %q holds %d entries, want %d", rel, len(entries), n)
	}
	return nil
}

// theWebViewCanCallExactly checks the bound surface: the exported method set
// of files.Service is the security boundary.
func (w *world) theWebViewCanCallExactly(t *godog.Table) error {
	var want []string
	for _, row := range t.Rows {
		want = append(want, row.Cells[0].Value)
	}
	slices.Sort(want)
	typ := reflect.TypeOf(&files.Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	if len(got) != 27 {
		return fmt.Errorf("%d bound methods, want 27", len(got))
	}
	return nil
}

func (w *world) theBoundServiceHasNoWayToAddRootsOrExposePaths() error {
	typ := reflect.TypeOf(files.Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", typ.Field(i).Type)
		}
	}
	for _, v := range []reflect.Type{reflect.TypeOf(files.Info{}), reflect.TypeOf(files.Grant{}), reflect.TypeOf(files.RootInfo{})} {
		for i := 0; i < v.NumField(); i++ {
			if n := strings.ToLower(v.Field(i).Name); strings.Contains(n, "path") || strings.Contains(n, "dir") {
				return fmt.Errorf("%s.%s looks like a path", v.Name(), v.Field(i).Name)
			}
		}
	}
	return nil
}

func registerFiles(sc *godog.ScenarioContext, w *world) {
	h, r := holderRe, rootRe
	// setup
	sc.Step(`^a files service over the standard roots$`, w.filesService)
	sc.Step(`^the files service has no native dialogs$`, w.noNativeDialogs)
	sc.Step(`^files are limited to (\d+) bytes$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxFileBytes = int64(n) })
	})
	sc.Step(`^copies are limited to (\d+) bytes$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxCopyBytes = int64(n) })
	})
	sc.Step(`^copies are limited to (\d+) entries$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxEntries = n })
	})
	sc.Step(`^tree removals delete at most (\d+) entries per call$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxRemoveEntries = n })
	})
	sc.Step(`^tree removals may nest at most (\d+) levels$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxRemoveDepth = n })
	})
	sc.Step(`^listings are limited to (\d+) entries$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxListEntries = n })
	})
	sc.Step(`^folder nesting is limited to (\d+) levels$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxDepth = n })
	})
	sc.Step(`^at most (\d+) grants may be outstanding$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxGrants = n })
	})
	sc.Step(`^a dialog may return at most (\d+) files$`, func(n int) error {
		return w.filesLimit(func(l *files.Limits) { l.MaxDialogFiles = n })
	})
	sc.Step(`^a grant lives for (\S+)$`, func(s string) error {
		d, err := time.ParseDuration(s)
		if err != nil {
			return err
		}
		return w.filesLimit(func(l *files.Limits) { l.GrantTTL = d })
	})
	sc.Step(`^(\d+) seconds? pass(?:es)?$`, w.timePasses)
	sc.Step(`^the caller's request is cancelled$`, w.theCallersRequestIsCancelled)
	sc.Step(`^the caller's request is live again$`, w.theCallersRequestIsLive)

	// on-disk state
	sc.Step(`^`+h+` holds a file "([^"]*)" containing "([^"]*)"$`, w.holdsAFile)
	sc.Step(`^`+h+` gains a file "([^"]*)" containing "([^"]*)" after the pick$`, w.holdsAFile)
	sc.Step(`^`+h+` holds a file "([^"]*)" containing "([^"]*)" with mode (\d{4})$`, w.holdsAFileWithMode)
	sc.Step(`^`+h+` holds a file "([^"]*)" of (\d+) bytes$`, w.holdsAFileOfSize)
	sc.Step(`^`+h+` holds a folder "([^"]*)"$`, w.holdsAFolder)
	sc.Step(`^`+h+` holds a folder "([^"]*)" with (\d+) files$`, w.holdsAFolderWithFiles)
	sc.Step(`^`+h+` holds a link "([^"]*)" pointing at (the outside folder|the outside file "[^"]*"|its own file "[^"]*")$`, w.holdsALink)
	sc.Step(`^`+h+` holds a named pipe "([^"]*)"$`, w.holdsANamedPipe)
	sc.Step(`^the folder "([^"]*)" of `+h+` is read only$`, w.aFolderIsReadOnly)
	sc.Step(`^the config folder holds a file "([^"]*)" containing "([^"]*)"$`, w.theConfigFolderHolds)

	// operations
	sc.Step(`^I ask for the roots$`, w.iAskForTheRoots)
	sc.Step(`^I read "([^"]*)" from `+r+`$`, w.iReadText)
	sc.Step(`^I read the bytes of "([^"]*)" from `+r+`$`, w.iReadBytes)
	sc.Step(`^I write "([^"]*)" to "([^"]*)" in `+r+`$`, w.iWrite)
	sc.Step(`^I write a text of (\d+) bytes to "([^"]*)" in `+r+`$`, w.iWriteSize)
	sc.Step(`^I write the bytes ([0-9 ]+) to "([^"]*)" in `+r+`$`, w.iWriteBytes)
	sc.Step(`^I append "([^"]*)" to "([^"]*)" in `+r+`$`, w.iAppend)
	sc.Step(`^I append a text of (\d+) bytes to "([^"]*)" in `+r+`$`, w.iAppendSize)
	sc.Step(`^I list "([^"]*)" in `+r+`$`, w.iList)
	sc.Step(`^I stat "([^"]*)" in `+r+`$`, w.iStat)
	sc.Step(`^I ask whether "([^"]*)" exists in `+r+`$`, w.iAskWhetherItExists)
	sc.Step(`^I make the folder "([^"]*)" in `+r+`$`, w.iMakeFolder)
	sc.Step(`^I remove "([^"]*)" from `+r+`$`, w.iRemove)
	sc.Step(`^I remove the tree "([^"]*)" from `+r+`$`, w.iRemoveTree)
	sc.Step(`^I rename "([^"]*)" to "([^"]*)" in `+r+`$`, w.iRename)
	sc.Step(`^I copy "([^"]*)" to "([^"]*)" in `+r+`$`, w.iCopy)
	sc.Step(`^I attempt to "([^"]*)" "([^"]*)" in `+r+`$`, w.attemptTo)
	sc.Step(`^I attempt to "([^"]*)" the path hazard "([^"]*)" in `+r+`$`, w.attemptToOnHazard)
	sc.Step(`^I attempt every (changing )?operation on "([^"]*)" in `+r+`$`, w.attemptEveryOperation)
	sc.Step(`^I attempt every (changing )?operation on the path hazard "([^"]*)" in `+r+`$`, w.attemptEveryOperationOnHazard)

	// outcomes
	sc.Step(`^the text read is "([^"]*)"$`, w.theTextReadIs)
	sc.Step(`^the bytes read are ([0-9 ]+)$`, w.theBytesReadAre)
	sc.Step(`^no content is returned$`, w.noContentIsReturned)
	sc.Step(`^the listing is exactly "([^"]*)"$`, w.theListingIsExactly)
	sc.Step(`^the listing shows "([^"]*)" as a (file|folder|link|special file)(?: of (\d+) bytes)?$`, w.theListingShows)
	sc.Step(`^the path is described as a (file|folder|link|special file) named "([^"]*)"(?: of (\d+) bytes)?$`, w.thePathIsDescribedAs)
	sc.Step(`^the path (exists|does not exist)$`, w.thePathExistsOrNot)
	sc.Step(`^the roots are exactly:$`, w.theRootsAreExactly)
	sc.Step(`^the config folder still holds a file "([^"]*)" containing "([^"]*)"$`, w.theConfigFolderStillHolds)
	sc.Step(`^`+h+` has a file "([^"]*)" containing "([^"]*)"$`, w.holderHasFile)
	sc.Step(`^`+h+` has a file "([^"]*)" of (\d+) bytes$`, w.holderHasFileOfSize)
	sc.Step(`^`+h+` has an entry "([^"]*)"$`, w.holderHasAnEntry)
	sc.Step(`^`+h+` has no entry "([^"]*)"$`, w.holderHasNoEntry)
	sc.Step(`^`+h+` has an entry "([^"]*)" with mode (\d{4})$`, w.holderHasEntryWithMode)
	sc.Step(`^`+h+` has a link "([^"]*)"$`, w.holderHasLink)
	sc.Step(`^the folder "([^"]*)" of `+h+` holds exactly "([^"]*)"$`, w.folderHoldsExactly)
	sc.Step(`^the folder "([^"]*)" of `+h+` holds (\d+) entries$`, w.folderHoldsEntries)
	sc.Step(`^the web view can call exactly these methods:$`, w.theWebViewCanCallExactly)
	sc.Step(`^the bound service embeds nothing and has no path fields$`, w.theBoundServiceHasNoWayToAddRootsOrExposePaths)

	registerFilesGrants(sc, w)
}
