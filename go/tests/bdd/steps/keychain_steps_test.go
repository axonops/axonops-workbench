//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain/keychaintest"
)

// keychainServiceNames are every keychain service name the workbench uses:
// the five slots and the RSA key pair. None may appear in an error returned
// to the web view.
var keychainServiceNames = []string{
	"AxonOpsWorkbenchClustersSecrets",
	"AxonOpsWorkbenchVarsManifest",
	"AxonOpsWorkbenchVarsValues",
	"AxonOpsWorkbenchContentProtection",
	"AxonOpsWorkbenchAIAssistant",
	crypto.PublicKeyService,
	crypto.PrivateKeyService,
}

// sizeLimitedKeychain behaves like the keychain Store on a platform that can
// only hold limit bytes per value (Windows Credential Manager): a bigger
// value is crypto.ErrValueTooLarge and nothing is stored.
type sizeLimitedKeychain struct {
	*keychaintest.Store
	limit int
}

func (s sizeLimitedKeychain) Set(ctx context.Context, service, account, value string) error {
	if len(value) > s.limit {
		return crypto.ErrValueTooLarge
	}
	return s.Store.Set(ctx, service, account, value)
}

// keychainState is the keychain part of a scenario. Nothing here touches the
// real OS keychain.
type keychainState struct {
	fake      *keychaintest.Store
	store     crypto.KeyStore // fake, or fake behind a size limit
	svc       *keychain.Service
	cancelled bool
	baseline  int // number of fake calls before the current operation
	got       string

	mgr        *crypto.Manager
	ciphertext string
}

func (w *world) kch() *keychainState {
	k := &w.kc
	if k.fake == nil {
		k.fake = keychaintest.New()
		k.store = k.fake
		k.svc = keychain.NewService(k.store)
	}
	return k
}

func (k *keychainState) ctx() context.Context {
	if !k.cancelled {
		return context.Background()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// begin marks the start of the operation under test so that earlier set-up
// traffic is not counted as contact with the keychain.
func (k *keychainState) begin() { k.baseline = len(k.fake.Calls()) }

func (k *keychainState) callsSinceBegin() []keychaintest.Call {
	return k.fake.Calls()[k.baseline:]
}

// connectionIDs maps the consumer-language description of a connection ID to
// the ID itself.
func connectionID(kind string) (string, error) {
	switch kind {
	case "that is empty":
		return "", nil
	case "of exactly 128 characters":
		return strings.Repeat("a", 128), nil
	case "of 129 characters":
		return strings.Repeat("a", 129), nil
	case "containing a slash":
		return "team/one", nil
	case "containing a colon":
		return "team:one", nil
	case "containing a line break":
		return "team\none", nil
	case "containing a tab":
		return "team\tone", nil
	case "containing a NUL byte":
		return "team\x00one", nil
	case "containing a delete character":
		return "team\x7fone", nil
	case "that is not valid UTF-8":
		return "team\xffone", nil
	case "made of non-Latin letters":
		return "соединение-接続", nil
	}
	return "", fmt.Errorf("unknown connection id description %q", kind)
}

// ---- Given ----

func (w *world) anInMemoryKeychain() error {
	w.kch()
	return nil
}

func (w *world) thePlatformKeychainHoldsAtMost(n int) error {
	k := w.kch()
	k.store = sizeLimitedKeychain{Store: k.fake, limit: n}
	k.svc = keychain.NewService(k.store)
	return nil
}

func (w *world) theKeychainHolds(value, slot, id string) error {
	k := w.kch()
	if err := k.svc.Set(context.Background(), slot, id, value); err != nil {
		return fmt.Errorf("seeding %s: %w", slot, err)
	}
	return nil
}

func (w *world) theKeychainFailsWith(message string) error {
	w.kch().fake.FailWith(errors.New(message))
	return nil
}

func (w *world) theKeychainFailsWithItsOwnError() error {
	w.kch().fake.FailWith(fmt.Errorf("%w: dbus at /run/user/1000/bus refused AxonOpsWorkbenchVarsValues", crypto.ErrKeyStore))
	return nil
}

func (w *world) theKeychainRequestIsCancelled() error {
	w.kch().cancelled = true
	return nil
}

func (w *world) theWorkbenchKeepsItsEncryptionKeysInTheKeychain() error {
	k := w.kch()
	k.mgr = crypto.NewManager(k.store, nil, crypto.WithKeyBits(1024))
	return nil
}

func (w *world) theWorkbenchIsRestarted2() error {
	k := w.kch()
	k.mgr = crypto.NewManager(k.store, nil, crypto.WithKeyBits(1024))
	return nil
}

// ---- When ----

func (w *world) kcStore(value, slot, id string) error {
	k := w.kch()
	k.begin()
	return w.record(k.svc.Set(k.ctx(), slot, id, value))
}

func (w *world) kcStoreForKind(value, slot, kind string) error {
	id, err := connectionID(kind)
	if err != nil {
		return err
	}
	return w.kcStore(value, slot, id)
}

func (w *world) kcStoreSize(n int, slot, id string) error {
	return w.kcStore(strings.Repeat("x", n), slot, id)
}

func (w *world) kcStoreBadValue(kind, slot string) error {
	var v string
	switch kind {
	case "containing a NUL byte":
		v = "before\x00after"
	case "that is not valid UTF-8":
		v = "before\xffafter"
	default:
		return fmt.Errorf("unknown value description %q", kind)
	}
	return w.kcStore(v, slot, "")
}

func (w *world) kcRead(slot, id string) error {
	k := w.kch()
	k.begin()
	v, err := k.svc.Get(k.ctx(), slot, id)
	k.got = v
	return w.record(err)
}

func (w *world) kcReadForKind(slot, kind string) error {
	id, err := connectionID(kind)
	if err != nil {
		return err
	}
	return w.kcRead(slot, id)
}

func (w *world) kcDelete(slot, id string) error {
	k := w.kch()
	k.begin()
	return w.record(k.svc.Delete(k.ctx(), slot, id))
}

func (w *world) kcDeleteForKind(slot, kind string) error {
	id, err := connectionID(kind)
	if err != nil {
		return err
	}
	return w.kcDelete(slot, id)
}

func (w *world) iEncryptWithKeychainKeys(text string) error {
	k := w.kch()
	if k.mgr == nil {
		return errors.New("the workbench has no encryption keys in this scenario")
	}
	ct, err := k.mgr.Encrypt(context.Background(), text)
	k.ciphertext = ct
	return w.record(err)
}

func (w *world) iDecryptWithKeychainKeys() error {
	k := w.kch()
	if k.mgr == nil {
		return errors.New("the workbench has no encryption keys in this scenario")
	}
	out, err := k.mgr.Decrypt(context.Background(), k.ciphertext)
	k.got = out
	return w.record(err)
}

// ---- Then ----

func (w *world) theValueReadIs(want string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if got := w.kch().got; got != want {
		return fmt.Errorf("read %q, want %q", got, want)
	}
	return nil
}

func (w *world) theValueReadHasBytes(n int) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if got := len(w.kch().got); got != n {
		return fmt.Errorf("read %d bytes, want %d", got, n)
	}
	return nil
}

// slotHolds reads through the facade with a live context, so a scenario that
// cancelled its own request can still look at what was stored.
func (w *world) slotHolds(slot, id, want string) error {
	k := w.kch()
	got, err := k.svc.Get(context.Background(), slot, id)
	if err != nil {
		return fmt.Errorf("reading %s: %w", slot, err)
	}
	if got != want {
		return fmt.Errorf("%s holds %q, want %q", slot, got, want)
	}
	return nil
}

func (w *world) slotHoldsNothing(slot, id string) error {
	k := w.kch()
	got, err := k.svc.Get(context.Background(), slot, id)
	if !errors.Is(err, keychain.ErrNotFound) {
		return fmt.Errorf("reading %s: got %q, %v; want the not found error", slot, got, err)
	}
	return nil
}

func (w *world) theKeychainWasNotContacted() error {
	if calls := w.kch().callsSinceBegin(); len(calls) != 0 {
		return fmt.Errorf("the keychain was contacted %d times, want 0: %v", len(calls), calls)
	}
	return nil
}

func (w *world) theErrorNamesNoService() error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	for _, name := range keychainServiceNames {
		if strings.Contains(w.err.Error(), name) {
			return fmt.Errorf("error message %q names the keychain service %q", w.err, name)
		}
	}
	return nil
}

func (w *world) theErrorIsBare() error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	if inner := errors.Unwrap(w.err); inner != nil {
		return fmt.Errorf("error %q wraps another error: %v", w.err, inner)
	}
	return nil
}

func (w *world) theFacadeOffersOnly() error {
	k := w.kch()
	typ := reflect.TypeOf(k.svc)
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"Delete", "Get", "Set"}; !slices.Equal(got, want) {
		return fmt.Errorf("the renderer-facing keychain API offers %v, want %v", got, want)
	}
	st := typ.Elem()
	for i := 0; i < st.NumField(); i++ {
		if f := st.Field(i); f.IsExported() || f.Anonymous {
			return fmt.Errorf("field %s widens the renderer-facing API", f.Name)
		}
	}
	return nil
}

func (w *world) theKeychainWasAskedToStoreExactly(tbl *godog.Table) error {
	var want []string
	for _, row := range tbl.Rows[1:] {
		want = append(want, row.Cells[0].Value+"/"+row.Cells[1].Value)
	}
	var got []string
	for _, c := range w.kch().fake.Calls() {
		if c.Op == "set" {
			got = append(got, c.Service+"/"+c.Account)
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("entries stored = %v, want %v", got, want)
	}
	return nil
}

func (w *world) theKeychainHoldsAKeyPair() error {
	k := w.kch()
	for _, svc := range []string{crypto.PublicKeyService, crypto.PrivateKeyService} {
		if v, err := k.store.Get(context.Background(), svc, crypto.KeyAccount); err != nil || v == "" {
			return fmt.Errorf("no value under %s/%s: %v", svc, crypto.KeyAccount, err)
		}
	}
	return nil
}

func (w *world) thatCiphertextStillDecryptsTo(want string) error {
	if err := w.iDecryptWithKeychainKeys(); err != nil {
		return err
	}
	return w.theDecryptedKeychainTextIs(want)
}

func (w *world) theDecryptedKeychainTextIs(want string) error {
	if err := w.theOperationSucceeds(); err != nil {
		return err
	}
	if got := w.kch().got; got != want {
		return fmt.Errorf("decrypted %q, want %q", got, want)
	}
	return nil
}

// ---- startup housekeeping ----

func (w *world) anOldEntryInTheConfigFolder(kind, name string) error {
	path := filepath.Join(filepath.Dir(w.cfgPath), name)
	if kind == "folder" {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return err
		}
	} else if err := writeFile(path, []byte("keep me")); err != nil {
		return err
	}
	old := time.Now().Add(-time.Hour)
	return os.Chtimes(path, old, old)
}

func (w *world) theEntryInTheConfigFolderStillExists(name string) error {
	if _, err := os.Lstat(filepath.Join(filepath.Dir(w.cfgPath), name)); err != nil {
		return fmt.Errorf("%s was removed by start up: %w", name, err)
	}
	return nil
}

func registerKeychain(sc *godog.ScenarioContext, w *world) {
	const slot = `"([^"]*)" slot`
	const forConn = `(?: for connection "([^"]*)")?`

	sc.Step(`^an in-memory keychain$`, w.anInMemoryKeychain)
	sc.Step(`^the platform keychain holds at most (\d+) bytes per value$`, w.thePlatformKeychainHoldsAtMost)
	sc.Step(`^the `+slot+forConn+` holds "([^"]*)" in the keychain$`, func(s, id, v string) error { return w.theKeychainHolds(v, s, id) })
	sc.Step(`^the keychain fails with "([^"]*)"$`, w.theKeychainFailsWith)
	sc.Step(`^the keychain fails with its own error$`, w.theKeychainFailsWithItsOwnError)
	sc.Step(`^the keychain request is cancelled before it starts$`, w.theKeychainRequestIsCancelled)
	sc.Step(`^the workbench keeps its encryption keys in the keychain$`, w.theWorkbenchKeepsItsEncryptionKeysInTheKeychain)
	sc.Step(`^the workbench is restarted over the same keychain$`, w.theWorkbenchIsRestarted2)

	sc.Step(`^I store "([^"]*)" in the `+slot+forConn+`$`, w.kcStore)
	sc.Step(`^I store "([^"]*)" in the `+slot+` for a connection id (.+)$`, w.kcStoreForKind)
	sc.Step(`^I store a value of (\d+) bytes in the `+slot+forConn+`$`, w.kcStoreSize)
	sc.Step(`^I store a value (containing a NUL byte|that is not valid UTF-8) in the `+slot+`$`, w.kcStoreBadValue)
	sc.Step(`^I read the `+slot+forConn+`$`, w.kcRead)
	sc.Step(`^I read the `+slot+` for a connection id (.+)$`, w.kcReadForKind)
	sc.Step(`^I delete the `+slot+forConn+`$`, w.kcDelete)
	sc.Step(`^I delete the `+slot+` for a connection id (.+)$`, w.kcDeleteForKind)
	sc.Step(`^I encrypt "([^"]*)" with keys kept in the keychain$`, w.iEncryptWithKeychainKeys)
	sc.Step(`^I decrypt that ciphertext with keys kept in the keychain$`, w.iDecryptWithKeychainKeys)

	sc.Step(`^the value read is "([^"]*)"$`, w.theValueReadIs)
	sc.Step(`^the value read is (\d+) bytes long$`, w.theValueReadHasBytes)
	sc.Step(`^the `+slot+forConn+` holds "([^"]*)"$`, func(s, id, v string) error { return w.slotHolds(s, id, v) })
	sc.Step(`^the `+slot+forConn+` holds nothing$`, w.slotHoldsNothing)
	sc.Step(`^the keychain was not contacted$`, w.theKeychainWasNotContacted)
	sc.Step(`^the error message names no keychain service$`, w.theErrorNamesNoService)
	sc.Step(`^the error is a bare sentinel$`, w.theErrorIsBare)
	sc.Step(`^the renderer is limited to reading, storing and deleting a slot$`, w.theFacadeOffersOnly)
	sc.Step(`^the keychain was asked to store exactly these entries:$`, w.theKeychainWasAskedToStoreExactly)
	sc.Step(`^the keychain now holds an encryption key pair$`, w.theKeychainHoldsAKeyPair)
	sc.Step(`^that ciphertext still decrypts to "([^"]*)" with keys kept in the keychain$`, w.thatCiphertextStillDecryptsTo)
	sc.Step(`^the decrypted text from the keychain keys is "([^"]*)"$`, w.theDecryptedKeychainTextIs)

	sc.Step(`^an old (file|folder) named "([^"]*)" is in the config folder$`, w.anOldEntryInTheConfigFolder)
	sc.Step(`^"([^"]*)" is still in the config folder$`, w.theEntryInTheConfigFolderStillExists)
}
