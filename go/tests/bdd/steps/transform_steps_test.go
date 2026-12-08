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
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/crypto/cryptotest"
	"github.com/axonops/axonops-workbench/go/internal/services/transform"
)

// stuckReader stands in for a file read that does not come back, so a
// scenario can hold a worker open without sleeping. It reports each read it
// begins and then waits for release or for its context.
type stuckReader struct {
	started chan struct{}
	release chan struct{}
}

func (s *stuckReader) ReadGrantLimit(ctx context.Context, _ string, _ int64) ([]byte, error) {
	s.started <- struct{}{}
	select {
	case <-s.release:
		return []byte{0xab}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// transformState is the transform part of a scenario.
type transformState struct {
	limits transform.Limits
	stuck  *stuckReader
	mgr    *transform.Manager
	svc    *transform.Service

	cancelled bool

	diffs   []transform.Difference
	diffRaw []byte
	hex     string
	temp    transform.TempFile
	text    string

	first chan error // the first, stuck call
	reads int
}

// transformBuild (re)creates the Manager over what the scenario has so far:
// the files service if there is one, a fresh in-memory key store, the limits,
// and the stuck reader in place of file grants if the scenario asked for it.
func (w *world) transformBuild() {
	t := &w.tf
	if t.mgr != nil {
		t.mgr.Shutdown()
	}
	opts := []transform.Option{
		transform.WithLimits(t.limits),
		transform.WithSealer(crypto.NewManager(cryptotest.NewMemoryKeyStore(), nil, crypto.WithKeyBits(1024))),
	}
	if w.fl.mgr != nil {
		opts = append(opts, transform.WithGrants(w.fl.mgr), transform.WithFiles(w.fl.mgr))
	}
	if t.stuck != nil {
		opts = append(opts, transform.WithGrants(t.stuck))
	}
	t.mgr = transform.NewManager(opts...)
	t.svc = transform.NewService(t.mgr)
	mgr := t.mgr
	w.onCleanup(mgr.Shutdown) // idempotent; also ends workers still stuck
}

func (w *world) transformService() error {
	w.transformBuild()
	return nil
}

func (w *world) tfCtx() context.Context {
	if w.tf.cancelled {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	return context.Background()
}

// tfReady refuses to run a step before the scenario has a transform service.
func (w *world) tfReady() error {
	if w.tf.svc == nil {
		return errors.New("a transform service is needed first")
	}
	return nil
}

// unescape reads \n, \t and \uXXXX in a step argument, so a scenario can name
// line breaks and unusual white space.
func unescape(s string) (string, error) {
	return strconv.Unquote(`"` + s + `"`)
}

// ---- Given ----

func (w *world) transformTextLimit(n int) error {
	w.tf.limits.MaxTextBytes = n
	w.transformBuild()
	return nil
}

func (w *world) transformBlobLimit(n int) error {
	w.tf.limits.MaxBlobBytes = n
	w.transformBuild()
	return nil
}

func (w *world) transformPreviewFileLimit(n int) error {
	w.tf.limits.MaxPreviewFiles = n
	w.transformBuild()
	return nil
}

func (w *world) transformPreviewByteLimit(n int) error {
	w.tf.limits.MaxPreviewBytes = int64(n)
	w.transformBuild()
	return nil
}

func (w *world) transformSlots(n int) error {
	w.tf.limits.MaxConcurrent = n
	w.transformBuild()
	return nil
}

func (w *world) transformTimeLimit(ms int) error {
	w.tf.limits.Timeout = time.Duration(ms) * time.Millisecond
	w.transformBuild()
	return nil
}

func (w *world) aStuckFileRead() error {
	w.tf.stuck = &stuckReader{started: make(chan struct{}, 8), release: make(chan struct{})}
	w.transformBuild()
	return nil
}

func (w *world) internalDataHoldsBlob(name, content string) error {
	dir, ok := w.fl.dirs["internalData"]
	if !ok {
		return errors.New("a files service is needed first")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name+".blob"), []byte(content), 0o600)
}

func (w *world) theTransformCallIsCancelled() error {
	w.tf.cancelled = true
	return nil
}

// ---- When: text differences ----

func (w *world) iCompareTexts(oldText, newText string) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	o, err := unescape(oldText)
	if err != nil {
		return err
	}
	n, err := unescape(newText)
	if err != nil {
		return err
	}
	return w.compare(o, n)
}

func (w *world) iCompareTextsOfSizes(a, b int) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	return w.compare(strings.Repeat("a", a), strings.Repeat("b", b))
}

func (w *world) compare(o, n string) error {
	d, err := w.tf.svc.DetectDifferences(w.tfCtx(), o, n)
	w.tf.diffs = d
	if err == nil {
		// What the web view receives is the JSON of the result.
		w.tf.diffRaw, _ = json.Marshal(d)
	}
	return w.record(err)
}

// ---- When: blobs ----

func (w *world) iReadThePickedFileAsHex() error {
	if err := w.tfReady(); err != nil {
		return err
	}
	tok, err := w.grantToken()
	if err != nil {
		return err
	}
	return w.readHex(tok)
}

func (w *world) iReadTheGrantAsHex(tok string) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	return w.readHex(tok)
}

func (w *world) readHex(tok string) error {
	h, err := w.tf.svc.ReadBlobHex(w.tfCtx(), tok, 0)
	w.tf.hex = h
	return w.record(err)
}

func (w *world) iPreviewHexAs(h, typ string) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	f, err := w.tf.svc.WriteBlobPreview(w.tfCtx(), h, typ)
	w.tf.temp = f
	return w.record(err)
}

func (w *world) iPreviewHexOfSizeAs(n int, typ string) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	f, err := w.tf.svc.WriteBlobPreview(w.tfCtx(), strings.Repeat("ab", n), typ)
	w.tf.temp = f
	return w.record(err)
}

// ---- When: metadata ----

func (w *world) iSaveMetadata(name, text string) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	return w.record(w.tf.svc.SaveMetadata(w.tfCtx(), name, text))
}

func (w *world) iLoadMetadata(name string) error {
	if err := w.tfReady(); err != nil {
		return err
	}
	t, err := w.tf.svc.LoadMetadata(w.tfCtx(), name)
	w.tf.text = t
	return w.record(err)
}

// ---- When: slots, time limit, shutdown ----

func (w *world) iStartReadingABlob() error {
	if err := w.tfReady(); err != nil {
		return err
	}
	if w.tf.stuck == nil {
		return errors.New("a stuck file read is needed first")
	}
	w.tf.first = make(chan error, 1)
	svc := w.tf.svc
	go func() { _, err := svc.ReadBlobHex(context.Background(), "first", 0); w.tf.first <- err }()
	return w.awaitRead()
}

// awaitRead waits until the worker has really begun its read.
func (w *world) awaitRead() error {
	select {
	case <-w.tf.stuck.started:
		w.tf.reads++
		return nil
	case <-time.After(10 * time.Second):
		return errors.New("the read did not begin")
	}
}

func (w *world) iStartAnotherReadAndCancelIt() error {
	if err := w.tfReady(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	svc := w.tf.svc
	go func() { _, err := svc.ReadBlobHex(ctx, "second", 0); res <- err }()
	cancel()
	select {
	case err := <-res:
		return w.record(err)
	case <-time.After(10 * time.Second):
		return errors.New("the cancelled call did not return")
	}
}

func (w *world) iReadABlobFromTheStuckFile() error {
	if err := w.tfReady(); err != nil {
		return err
	}
	_, err := w.tf.svc.ReadBlobHex(w.tfCtx(), "stuck", 0)
	return w.record(err)
}

func (w *world) theStuckReadIsReleased() error {
	close(w.tf.stuck.release)
	select {
	case err := <-w.tf.first:
		return w.record(err)
	case <-time.After(10 * time.Second):
		return errors.New("the first call did not finish")
	}
}

func (w *world) iShutTheTransformServiceDown() error {
	if err := w.tfReady(); err != nil {
		return err
	}
	w.tf.mgr.Shutdown()
	return nil
}

// ---- Then ----

func (w *world) theDifferencesAre(t *godog.Table) error {
	var want []transform.Difference
	for _, row := range t.Rows[1:] {
		n, err := strconv.Atoi(row.Cells[0].Value)
		if err != nil {
			return err
		}
		c, err := unescape(row.Cells[2].Value)
		if err != nil {
			return err
		}
		want = append(want, transform.Difference{Number: n, Type: row.Cells[1].Value, Content: c})
	}
	if !slices.Equal(w.tf.diffs, want) {
		return fmt.Errorf("differences are %+v, want %+v", w.tf.diffs, want)
	}
	return nil
}

func (w *world) thereAreNoDifferences() error {
	if len(w.tf.diffs) != 0 {
		return fmt.Errorf("differences are %+v", w.tf.diffs)
	}
	return nil
}

func (w *world) differencesGoToTheWebViewAsAnEmptyList() error {
	if string(w.tf.diffRaw) != "[]" {
		return fmt.Errorf("the web view receives %s", w.tf.diffRaw)
	}
	return nil
}

func (w *world) theHexIs(want string) error {
	if w.tf.hex != want {
		return fmt.Errorf("hex is %q, want %q", w.tf.hex, want)
	}
	return nil
}

var previewNameRe = regexp.MustCompile(`^preview_item_[0-9a-f]{16}\.([a-z0-9]+)$`)

func (w *world) thePreviewIsATempFileOfType(typ string) error {
	f := w.tf.temp
	m := previewNameRe.FindStringSubmatch(f.Name)
	if f.Root != "temp" || m == nil || m[1] != typ {
		return fmt.Errorf("the preview is %+v", f)
	}
	return nil
}

func (w *world) thePreviewHoldsBytes(want string) error {
	got, err := os.ReadFile(filepath.Join(w.fl.dirs["temp"], w.tf.temp.Name))
	if err != nil {
		return err
	}
	if hex.EncodeToString(got) != want {
		return fmt.Errorf("the preview holds %x, want %s", got, want)
	}
	return nil
}

func (w *world) theTempFolderHoldsNFiles(n int) error {
	es, err := os.ReadDir(w.fl.dirs["temp"])
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(es) != n {
		return fmt.Errorf("the temp folder holds %d entries, want %d", len(es), n)
	}
	return nil
}

func (w *world) theLoadedMetadataIs(want string) error {
	if w.tf.text != want {
		return fmt.Errorf("metadata is %q, want %q", w.tf.text, want)
	}
	return nil
}

func (w *world) theBlobFileDoesNotContain(name, secret string) error {
	b, err := os.ReadFile(filepath.Join(w.fl.dirs["internalData"], name+".blob"))
	if err != nil {
		return err
	}
	if len(b) == 0 || strings.Contains(string(b), secret) {
		return fmt.Errorf("the blob file is empty or readable (%d bytes)", len(b))
	}
	return nil
}

func (w *world) theInternalDataFolderHoldsNFiles(n int) error {
	es, err := os.ReadDir(w.fl.dirs["internalData"])
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(es) != n {
		return fmt.Errorf("internal data holds %d entries, want %d", len(es), n)
	}
	return nil
}

func (w *world) onlyNReadsBegan(n int) error {
	// Anything a second worker started would be waiting in the channel.
	if len(w.tf.stuck.started) != 0 || w.tf.reads != n {
		return fmt.Errorf("%d reads began, %d more are pending", w.tf.reads, len(w.tf.stuck.started))
	}
	return nil
}

// ---- bound surface ----

func (w *world) theTransformServiceIsCalledOnlyThrough(t *godog.Table) error {
	var want []string
	for _, row := range t.Rows {
		want = append(want, row.Cells[0].Value)
	}
	slices.Sort(want)
	typ := reflect.TypeOf(&transform.Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("bound methods are %v, want %v", got, want)
	}
	return nil
}

func (w *world) everyBoundTransformMethodShape() error {
	ctxT := reflect.TypeOf((*context.Context)(nil)).Elem()
	errT := reflect.TypeOf((*error)(nil)).Elem()
	typ := reflect.TypeOf(&transform.Service{})
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		if m.Type.NumIn() < 2 || m.Type.In(1) != ctxT {
			return fmt.Errorf("%s does not take a context first", m.Name)
		}
		if m.Type.Out(m.Type.NumOut()-1) != errT {
			return fmt.Errorf("%s does not return an error last", m.Name)
		}
	}
	return nil
}

func (w *world) theBoundTransformServiceEmbedsNothing() error {
	typ := reflect.TypeOf(transform.Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			return fmt.Errorf("the bound service embeds %s, which would expose its methods", typ.Field(i).Type)
		}
	}
	return nil
}

func registerTransform(sc *godog.ScenarioContext, w *world) {
	// set-up
	sc.Step(`^a transform service$`, w.transformService)
	sc.Step(`^the transform service gets new keys$`, w.transformService)
	sc.Step(`^transform texts are limited to (\d+) bytes$`, w.transformTextLimit)
	sc.Step(`^transform blobs are limited to (\d+) bytes$`, w.transformBlobLimit)
	sc.Step(`^transform previews are limited to (\d+) files$`, w.transformPreviewFileLimit)
	sc.Step(`^transform previews are limited to (\d+) bytes in total$`, w.transformPreviewByteLimit)
	sc.Step(`^the transform service runs (\d+) calls? at a time$`, w.transformSlots)
	sc.Step(`^a transform call may run for (\d+) milliseconds?$`, w.transformTimeLimit)
	sc.Step(`^a file read that stays stuck$`, w.aStuckFileRead)
	sc.Step(`^the internal data folder holds the blob "([^"]*)" containing "([^"]*)"$`, w.internalDataHoldsBlob)
	sc.Step(`^the transform call is cancelled before it starts$`, w.theTransformCallIsCancelled)

	// differences
	sc.Step(`^I compare the old text "([^"]*)" with the new text "([^"]*)"$`, w.iCompareTexts)
	sc.Step(`^I compare an old text of (\d+) bytes with a new text of (\d+) bytes$`, w.iCompareTextsOfSizes)
	sc.Step(`^the differences are:$`, w.theDifferencesAre)
	sc.Step(`^there are no differences$`, w.thereAreNoDifferences)
	sc.Step(`^the differences are sent to the web view as an empty list$`, w.differencesGoToTheWebViewAsAnEmptyList)

	// blobs
	sc.Step(`^I read the picked file as hex$`, w.iReadThePickedFileAsHex)
	sc.Step(`^I read the grant "([^"]*)" as hex$`, w.iReadTheGrantAsHex)
	sc.Step(`^the hex is "([^"]*)"$`, w.theHexIs)
	sc.Step(`^I preview the hex "([^"]*)" as a "([^"]*)" file$`, w.iPreviewHexAs)
	sc.Step(`^I preview (\d+) bytes of hex as a "([^"]*)" file$`, w.iPreviewHexOfSizeAs)
	sc.Step(`^the preview is a "([^"]*)" file in the temp folder with a random name$`, w.thePreviewIsATempFileOfType)
	sc.Step(`^the preview file holds the bytes "([0-9a-f]*)"$`, w.thePreviewHoldsBytes)
	sc.Step(`^the temp folder holds (\d+) files?$`, w.theTempFolderHoldsNFiles)

	// metadata
	sc.Step(`^I save the metadata "([^"]*)" under the name "([^"]*)"$`, func(text, name string) error { return w.iSaveMetadata(name, text) })
	sc.Step(`^I load the metadata named "([^"]*)"$`, w.iLoadMetadata)
	sc.Step(`^the loaded metadata is "([^"]*)"$`, w.theLoadedMetadataIs)
	sc.Step(`^the blob file "([^"]*)" does not contain "([^"]*)"$`, w.theBlobFileDoesNotContain)
	sc.Step(`^the internal data folder holds (\d+) files?$`, w.theInternalDataFolderHoldsNFiles)

	// slots, time limit, shutdown
	sc.Step(`^I start reading a blob$`, w.iStartReadingABlob)
	sc.Step(`^I start another read and cancel it$`, w.iStartAnotherReadAndCancelIt)
	sc.Step(`^I read a blob from the stuck file$`, w.iReadABlobFromTheStuckFile)
	sc.Step(`^the stuck read is released$`, w.theStuckReadIsReleased)
	sc.Step(`^only (\d+) reads? began$`, w.onlyNReadsBegan)
	sc.Step(`^I shut the transform service down$`, w.iShutTheTransformServiceDown)

	// bound surface
	sc.Step(`^the web view can call exactly these transform methods:$`, w.theTransformServiceIsCalledOnlyThrough)
	sc.Step(`^every bound transform method takes a context first and returns an error last$`, w.everyBoundTransformMethodShape)
	sc.Step(`^the bound transform service embeds nothing$`, w.theBoundTransformServiceEmbedsNothing)
}
