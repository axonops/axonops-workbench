//go:build bdd

package bdd_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// fakeDialogs stands in for the native dialogs the shell provides. It answers
// from a queue the scenario fills. If started/release are set, Choose reports
// that it was reached and then waits for release (or for its context), which
// lets a scenario hold a dialog open without sleeping.
type fakeDialogs struct {
	mu      sync.Mutex
	answers [][]string
	err     error
	started chan struct{}
	release chan struct{}
	reqs    []files.DialogRequest
}

func (f *fakeDialogs) Choose(ctx context.Context, req files.DialogRequest) ([]string, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	started, release := f.started, f.release
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if len(f.answers) == 0 {
		return nil, nil
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	return a, nil
}

func (f *fakeDialogs) queue(paths ...string) {
	f.mu.Lock()
	f.answers = append(f.answers, paths)
	f.mu.Unlock()
}

func (f *fakeDialogs) shown() []files.DialogRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]files.DialogRequest(nil), f.reqs...)
}

// pendingDialog is a dialog call still waiting for the user.
type pendingDialog struct {
	done    chan struct{}
	cancel  context.CancelFunc
	release func()
	grants  []files.Grant
	err     error
}

// ---- the user's side of the dialog ----

func (w *world) theUserWillPickOutsideFile(name string) error {
	w.fl.dlg.queue(filepath.Join(w.fl.outside, name))
	return nil
}

func (w *world) theUserWillPickOutsideFiles(a, b string) error {
	w.fl.dlg.queue(filepath.Join(w.fl.outside, a), filepath.Join(w.fl.outside, b))
	return nil
}

func (w *world) theUserWillPickNFiles(n int) error {
	paths := make([]string, 0, n)
	w.fl.seq++
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("bulk-%d-%03d", w.fl.seq, i)
		if err := w.holdsAFile("the outside folder", name, "x"); err != nil {
			return err
		}
		paths = append(paths, filepath.Join(w.fl.outside, name))
	}
	w.fl.dlg.queue(paths...)
	return nil
}

// theUserWillPickNFilesLastOneBad queues n-1 good files and a relative path.
func (w *world) theUserWillPickNFilesLastOneBad(n int) error {
	if err := w.theUserWillPickNFiles(n - 1); err != nil {
		return err
	}
	w.fl.dlg.mu.Lock()
	last := len(w.fl.dlg.answers) - 1
	w.fl.dlg.answers[last] = append(w.fl.dlg.answers[last], "relative.txt")
	w.fl.dlg.mu.Unlock()
	return nil
}

// theOutsideFileIsReplacedByALink swaps a picked file for a link after the
// pick, as a hostile program could between the dialog and the use.
func (w *world) theOutsideFileIsReplacedByALink(name, target string) error {
	p := filepath.Join(w.fl.outside, name)
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Symlink(filepath.Join(w.fl.outside, target), p)
}

func (w *world) theUserWillCancel() error {
	w.fl.dlg.queue()
	return nil
}

func (w *world) theDialogFails() error {
	w.fl.dlg.mu.Lock()
	w.fl.dlg.err = errors.New("the desktop portal is not running")
	w.fl.dlg.mu.Unlock()
	return nil
}

func (w *world) theDialogAnswersWithAPath(kind string) error {
	switch kind {
	case "relative":
		w.fl.dlg.queue("a.txt")
	case "missing":
		w.fl.dlg.queue(filepath.Join(w.fl.outside, "none"))
	case "folder":
		w.fl.dlg.queue(w.fl.outside)
	case "empty":
		w.fl.dlg.queue("")
	default:
		return fmt.Errorf("unknown kind of dialog answer %q", kind)
	}
	return nil
}

// ---- choosing ----

func (w *world) choose(call func(context.Context, files.ChooseOptions) ([]files.Grant, error), o files.ChooseOptions) error {
	w.fl.grants = nil
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.grants, err = call(w.filesCtx(), o)
		return err
	}))
}

func (w *world) iChooseToOpenAFile() error {
	return w.choose(w.fl.svc.ChooseOpenFile, files.ChooseOptions{Title: "Select a file"})
}

func (w *world) iChooseToOpenSeveralFiles() error {
	return w.choose(w.fl.svc.ChooseOpenFile, files.ChooseOptions{Title: "Select files", Multiple: true})
}

func (w *world) iChooseWhereToSave() error {
	return w.choose(w.fl.svc.ChooseSaveFile, files.ChooseOptions{Title: "Save as"})
}

func (w *world) iChooseAFolder() error {
	return w.choose(w.fl.svc.ChooseFolder, files.ChooseOptions{Title: "Select a folder"})
}

func (w *world) iChooseToOpenAFileTitled(title, name, ext1, ext2 string) error {
	return w.choose(w.fl.svc.ChooseOpenFile, files.ChooseOptions{
		Title:   title,
		Filters: []files.Filter{{Name: name, Extensions: []string{ext1, ext2}}},
	})
}

// iAskForADialogWithOption covers the options the web view controls. Each
// named case is one way of getting them wrong.
func (w *world) iAskForADialogWithOption(option string) error {
	long := strings.Repeat("t", 129)
	svc := w.fl.svc
	open, save := svc.ChooseOpenFile, svc.ChooseSaveFile
	cases := map[string]struct {
		call func(context.Context, files.ChooseOptions) ([]files.Grant, error)
		opts files.ChooseOptions
	}{
		"a title of 129 bytes":            {open, files.ChooseOptions{Title: long}},
		"a title with a line feed":        {open, files.ChooseOptions{Title: "a\nb"}},
		"a wildcard extension":            {open, files.ChooseOptions{Filters: []files.Filter{{Name: "x", Extensions: []string{"*.txt"}}}}},
		"an extension with a semicolon":   {open, files.ChooseOptions{Filters: []files.Filter{{Name: "x", Extensions: []string{"a;b"}}}}},
		"a filter without extensions":     {open, files.ChooseOptions{Filters: []files.Filter{{Name: "x"}}}},
		"a filter name with a semicolon":  {open, files.ChooseOptions{Filters: []files.Filter{{Name: "x;y", Extensions: []string{"txt"}}}}},
		"nine filters":                    {open, files.ChooseOptions{Filters: make([]files.Filter, 9)}},
		"a default name in an open":       {open, files.ChooseOptions{DefaultName: "x"}},
		"a default name leaving a folder": {save, files.ChooseOptions{DefaultName: "../x"}},
		"several files in a save":         {save, files.ChooseOptions{Multiple: true}},
	}
	c, ok := cases[option]
	if !ok {
		return fmt.Errorf("unknown invalid option %q", option)
	}
	return w.choose(c.call, c.opts)
}

// ---- a dialog that is still open ----

func (w *world) aDialogIsOpenAndWaiting() error {
	f := &w.fl
	f.dlg.mu.Lock()
	f.dlg.started = make(chan struct{}, 1)
	f.dlg.release = make(chan struct{})
	started, release := f.dlg.started, f.dlg.release
	f.dlg.mu.Unlock()

	var once sync.Once
	ctx, cancel := context.WithCancel(context.Background())
	p := &pendingDialog{done: make(chan struct{}), cancel: cancel, release: func() { once.Do(func() { close(release) }) }}
	f.pending = p
	// Registered before the goroutine starts, so a failing scenario still
	// lets the dialog and its goroutine finish.
	w.onCleanup(func() {
		cancel()
		p.release()
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
		}
	})
	go func() {
		defer close(p.done)
		p.grants, p.err = f.svc.ChooseOpenFile(ctx, files.ChooseOptions{Title: "first"})
	}()
	select {
	case <-started:
		return nil
	case <-time.After(10 * time.Second):
		return errors.New("the dialog was never shown")
	}
}

func (w *world) awaitPending() error {
	select {
	case <-w.fl.pending.done:
		return nil
	case <-time.After(10 * time.Second):
		return errors.New("the dialog call did not return")
	}
}

func (w *world) theUserAnswersTheOpenDialog() error {
	if w.fl.pending == nil {
		return errors.New("no dialog is open")
	}
	w.fl.pending.release()
	if err := w.awaitPending(); err != nil {
		return err
	}
	w.fl.grants = w.fl.pending.grants
	return w.record(w.fl.pending.err)
}

func (w *world) theCallerCancelsTheOpenDialog() error {
	if w.fl.pending == nil {
		return errors.New("no dialog is open")
	}
	w.fl.pending.cancel()
	if err := w.awaitPending(); err != nil {
		return err
	}
	w.fl.grants = w.fl.pending.grants
	return w.record(w.fl.pending.err)
}

func (w *world) theUserAnswersLate() error {
	w.fl.pending.release()
	return nil
}

// iChooseOnceTheCancelledDialogHasFinished retries while the first dialog's
// slot is still being released by the service. Only ErrBusy is retried, and
// only until a deadline, so the outcome (not the timing) is what is asserted.
func (w *world) iChooseOnceTheCancelledDialogHasFinished() error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := w.iChooseToOpenAFile()
		if !errors.Is(w.err, files.ErrBusy) || time.Now().After(deadline) {
			return err
		}
		runtime.Gosched()
	}
}

// ---- dialog results ----

func (w *world) iReceiveGrants(n int) error {
	if got := len(w.fl.grants); got != n {
		return fmt.Errorf("received %d grants, want %d", got, n)
	}
	return nil
}

func (w *world) iReceiveNoGrants() error { return w.iReceiveGrants(0) }

func (w *world) theGrantIsNamed(kind, name string) error {
	if len(w.fl.grants) == 0 {
		return errors.New("no grant was received")
	}
	g := w.fl.grants[0]
	if g.Kind != kind || g.Name != name {
		return fmt.Errorf("grant is a %q named %q, want a %q named %q", g.Kind, g.Name, kind, name)
	}
	return nil
}

// theGrantRevealsOnlyItsName checks what the web view can see of a pick: a
// base name and an opaque token, never a folder.
func (w *world) theGrantRevealsOnlyItsName() error {
	if len(w.fl.grants) == 0 {
		return errors.New("no grant was received")
	}
	for _, g := range w.fl.grants {
		raw, err := json.Marshal(g)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), w.dir) || strings.ContainsAny(g.Name, `/\`) {
			return fmt.Errorf("grant %s reveals a folder", raw)
		}
		if b, err := hex.DecodeString(g.Token); err != nil || len(b) != 32 {
			return fmt.Errorf("token %q is not 32 random bytes in hex", g.Token)
		}
		if strings.Contains(strings.ToLower(g.Token), strings.ToLower(g.Name)) {
			return fmt.Errorf("token %q contains the file name", g.Token)
		}
	}
	return nil
}

func (w *world) theGrantDisplayIs(want string) error {
	if len(w.fl.grants) != 1 {
		return fmt.Errorf("%d grants were received", len(w.fl.grants))
	}
	if got := w.fl.grants[0].Display; got != want {
		return fmt.Errorf("display text is %q, want %q", got, want)
	}
	return nil
}

func (w *world) theGrantsHaveDifferentTokens() error {
	seen := map[string]bool{}
	for _, g := range w.fl.grants {
		if seen[g.Token] {
			return fmt.Errorf("token %q was issued twice", g.Token)
		}
		seen[g.Token] = true
	}
	return nil
}

func (w *world) noDialogWasShown() error {
	if n := len(w.fl.dlg.shown()); n != 0 {
		return fmt.Errorf("%d dialogs were shown, want none", n)
	}
	return nil
}

func (w *world) theDialogShownWas(kind, title, filter string) error {
	reqs := w.fl.dlg.shown()
	if len(reqs) != 1 {
		return fmt.Errorf("%d dialogs were shown, want 1", len(reqs))
	}
	r := reqs[0]
	wantKind := map[string]files.DialogKind{"open": files.DialogOpenFile, "save": files.DialogSaveFile, "folder": files.DialogFolder}[kind]
	if r.Kind != wantKind || r.Title != title || len(r.Filters) != 1 || r.Filters[0].Name != filter {
		return fmt.Errorf("dialog request was %+v", r)
	}
	return nil
}

// ---- using a grant ----

func (w *world) grantToken() (string, error) {
	if len(w.fl.grants) == 0 {
		return "", errors.New("the scenario holds no grant")
	}
	return w.fl.grants[0].Token, nil
}

func (w *world) iReadTheGrantedFile() error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	w.fl.text = ""
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.text, err = w.fl.svc.ReadGrantText(w.filesCtx(), tok)
		return err
	}))
}

func (w *world) iReadTheGrantedFileAsBytes() error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	w.fl.data = nil
	return w.record(w.filesCall(func() error {
		var err error
		w.fl.data, err = w.fl.svc.ReadGrantBytes(w.filesCtx(), tok)
		return err
	}))
}

func (w *world) iWriteToTheGrantedFile(text string) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	return w.record(w.filesCall(func() error { return w.fl.svc.WriteGrantText(w.filesCtx(), tok, text) }))
}

func (w *world) iWriteSizeToTheGrantedFile(n int) error {
	return w.iWriteToTheGrantedFile(strings.Repeat("x", n))
}

func (w *world) iImportTheGrantedFile(rel, root string) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	return w.record(w.filesCall(func() error { return w.fl.svc.ImportFile(w.filesCtx(), tok, root, rel) }))
}

func (w *world) iExportToTheGrantedFile(rel, root string) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	return w.record(w.filesCall(func() error { return w.fl.svc.ExportFile(w.filesCtx(), root, rel, tok) }))
}

func (w *world) iImportTheGrantedFolder(rel, root string) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	return w.record(w.filesCall(func() error { return w.fl.svc.ImportTree(w.filesCtx(), tok, root, rel) }))
}

func (w *world) iExportIntoTheGrantedFolder(rel, root, name string) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	return w.record(w.filesCall(func() error { return w.fl.svc.ExportTree(w.filesCtx(), root, rel, tok, name) }))
}

// iUseTheTokenWrongly presents the granted token for a purpose its kind does
// not allow.
func (w *world) iUseTheTokenWrongly(use string) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	s, ctx := w.fl.svc, w.filesCtx()
	return w.record(w.filesCall(func() error {
		switch use {
		case "read it":
			_, err := s.ReadGrantText(ctx, tok)
			return err
		case "write to it":
			return s.WriteGrantText(ctx, tok, "overwritten")
		case "import it as a file":
			return s.ImportFile(ctx, tok, files.RootWorkspaces, "imported.txt")
		case "import it as a folder":
			return s.ImportTree(ctx, tok, files.RootWorkspaces, "imported")
		case "export a file to it":
			return s.ExportFile(ctx, files.RootWorkspaces, "seed.txt", tok)
		case "export a tree into it":
			return s.ExportTree(ctx, files.RootWorkspaces, "seed.txt", tok, "exported")
		}
		return fmt.Errorf("unknown use %q", use)
	}))
}

// iUseTheTokenAsIntended uses the token for the one purpose its kind allows.
func (w *world) iUseTheTokenAsIntended() error {
	switch kind := w.fl.grants[0].Kind; kind {
	case "openFile":
		return w.iReadTheGrantedFile()
	case "saveFile":
		return w.iWriteToTheGrantedFile("again")
	case "folder":
		return w.iImportTheGrantedFolder("again", files.RootWorkspaces)
	default:
		return fmt.Errorf("unknown grant kind %q", kind)
	}
}

// forgedTokens: each name is one way of making up a token. Derived ones start
// from the real token the web view holds.
func (w *world) forged(kind string) (string, error) {
	real, err := w.grantToken()
	if err != nil {
		return "", err
	}
	switch kind {
	case "an empty string":
		return "", nil
	case "a short string":
		return "x", nil
	case "the path of the picked file":
		return filepath.Join(w.fl.outside, "key.pem"), nil
	case "64 zeros":
		return forgedToken, nil
	case "a real token with its last digit cut":
		return real[:63], nil
	case "a real token with a digit added":
		return real + "0", nil
	case "a real token in capitals":
		return strings.ToUpper(real), nil
	case "a real token with a leading space":
		return " " + real[1:], nil
	}
	return "", fmt.Errorf("unknown forged token %q", kind)
}

func (w *world) iPresentAForgedToken(kind string) error {
	tok, err := w.forged(kind)
	if err != nil {
		return err
	}
	s, ctx := w.fl.svc, w.filesCtx()
	ops := []struct {
		name string
		do   func() error
	}{
		{"read text", func() error { _, err := s.ReadGrantText(ctx, tok); return err }},
		{"read bytes", func() error { _, err := s.ReadGrantBytes(ctx, tok); return err }},
		{"write text", func() error { return s.WriteGrantText(ctx, tok, "x") }},
		{"write bytes", func() error { return s.WriteGrantBytes(ctx, tok, []byte("x")) }},
		{"import file", func() error { return s.ImportFile(ctx, tok, files.RootWorkspaces, "x") }},
		{"export file", func() error { return s.ExportFile(ctx, files.RootWorkspaces, "seed.txt", tok) }},
		{"import tree", func() error { return s.ImportTree(ctx, tok, files.RootWorkspaces, "x") }},
		{"export tree", func() error { return s.ExportTree(ctx, files.RootWorkspaces, "seed.txt", tok, "n") }},
	}
	for _, op := range ops {
		err := w.filesCall(op.do)
		if !errors.Is(err, files.ErrGrant) {
			return w.record(fmt.Errorf("%s with a forged token returned %v, not an invalid grant", op.name, err))
		}
	}
	return w.record(files.ErrGrant)
}

// manyCallersRead has n callers present the same token at the same moment.
func (w *world) manyCallersRead(n int) error {
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	w.fl.wins, w.fl.refused = 0, 0
	var other []error
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := w.fl.svc.ReadGrantText(context.Background(), tok)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				w.fl.wins++
			case errors.Is(err, files.ErrGrant):
				w.fl.refused++
			default:
				other = append(other, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if len(other) > 0 {
		return fmt.Errorf("unexpected errors: %v", other)
	}
	return nil
}

func (w *world) exactlyOneCallerWon(refused int) error {
	if w.fl.wins != 1 || w.fl.refused != refused {
		return fmt.Errorf("%d callers read the file and %d were refused, want 1 and %d", w.fl.wins, w.fl.refused, refused)
	}
	return nil
}

func registerFilesGrants(sc *godog.ScenarioContext, w *world) {
	r := rootRe
	sc.Step(`^the user will pick the outside (?:file|folder) "([^"]*)"$`, w.theUserWillPickOutsideFile)
	sc.Step(`^the user will pick the outside files "([^"]*)" and "([^"]*)"$`, w.theUserWillPickOutsideFiles)
	sc.Step(`^the user will pick (\d+) files from the outside folder$`, w.theUserWillPickNFiles)
	sc.Step(`^the user will pick (\d+) files from the outside folder, the last one not a usable path$`, w.theUserWillPickNFilesLastOneBad)
	sc.Step(`^the outside file "([^"]*)" is replaced by a link to the outside file "([^"]*)"$`, w.theOutsideFileIsReplacedByALink)
	sc.Step(`^the user will cancel the dialog$`, w.theUserWillCancel)
	sc.Step(`^the dialog cannot be shown$`, w.theDialogFails)
	sc.Step(`^the dialog answers with a "([^"]*)" path$`, w.theDialogAnswersWithAPath)

	sc.Step(`^I choose to open a file$`, w.iChooseToOpenAFile)
	sc.Step(`^I choose to open several files$`, w.iChooseToOpenSeveralFiles)
	sc.Step(`^I choose where to save a file$`, w.iChooseWhereToSave)
	sc.Step(`^I choose a folder$`, w.iChooseAFolder)
	sc.Step(`^I choose to open a file titled "([^"]*)" with the filter "([^"]*)" for "([^"]*)" and "([^"]*)"$`, w.iChooseToOpenAFileTitled)
	sc.Step(`^I ask for a dialog with the invalid option "([^"]*)"$`, w.iAskForADialogWithOption)
	sc.Step(`^I choose to open a file once the cancelled dialog has finished$`, w.iChooseOnceTheCancelledDialogHasFinished)

	sc.Step(`^a dialog is open and waiting for the user$`, w.aDialogIsOpenAndWaiting)
	sc.Step(`^the user answers the open dialog$`, w.theUserAnswersTheOpenDialog)
	sc.Step(`^the caller cancels the open dialog$`, w.theCallerCancelsTheOpenDialog)
	sc.Step(`^the user answers after the cancellation$`, w.theUserAnswersLate)

	sc.Step(`^I receive (\d+) grants?$`, w.iReceiveGrants)
	sc.Step(`^I receive no grants$`, w.iReceiveNoGrants)
	sc.Step(`^the grant is an? (openFile|saveFile|folder) grant named "([^"]*)"$`, w.theGrantIsNamed)
	sc.Step(`^the grants reveal only a base name and an opaque token$`, w.theGrantRevealsOnlyItsName)
	sc.Step(`^the grant shows the display text "([^"]*)"$`, w.theGrantDisplayIs)
	sc.Step(`^the grants have different tokens$`, w.theGrantsHaveDifferentTokens)
	sc.Step(`^no dialog was shown$`, w.noDialogWasShown)
	sc.Step(`^the dialog shown was an? (open|save|folder) dialog titled "([^"]*)" with the filter "([^"]*)"$`, w.theDialogShownWas)

	sc.Step(`^I read the granted file as text$`, w.iReadTheGrantedFile)
	sc.Step(`^I read the granted file as bytes$`, w.iReadTheGrantedFileAsBytes)
	sc.Step(`^I write "([^"]*)" to the granted file$`, w.iWriteToTheGrantedFile)
	sc.Step(`^I write a text of (\d+) bytes to the granted file$`, w.iWriteSizeToTheGrantedFile)
	sc.Step(`^I import the granted file into "([^"]*)" in `+r+`$`, w.iImportTheGrantedFile)
	sc.Step(`^I export "([^"]*)" from `+r+` to the granted file$`, w.iExportToTheGrantedFile)
	sc.Step(`^I import the granted folder into "([^"]*)" in `+r+`$`, w.iImportTheGrantedFolder)
	sc.Step(`^I export "([^"]*)" from `+r+` into the granted folder as "([^"]*)"$`, w.iExportIntoTheGrantedFolder)
	sc.Step(`^I use the granted token to "([^"]*)"$`, w.iUseTheTokenWrongly)
	sc.Step(`^I use the granted token for its own purpose$`, w.iUseTheTokenAsIntended)
	sc.Step(`^I present a forged token that is (.+) to every grant operation$`, w.iPresentAForgedToken)
	sc.Step(`^(\d+) callers read the granted file at the same moment$`, w.manyCallersRead)
	sc.Step(`^exactly one caller got the content and (\d+) were refused as invalid grants$`, w.exactlyOneCallerWon)
}
