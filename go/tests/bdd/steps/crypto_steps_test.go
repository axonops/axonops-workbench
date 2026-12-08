//go:build bdd

package bdd_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/crypto/cryptotest"
)

// keychainDetail stands in for whatever a real keychain puts in its errors:
// a path and a message that must never reach the web view or the log.
const keychainDetail = "cannot open /home/user/.local/share/keyring/login.keyring: keychain exploded"

// scenarioStore is the in-memory key store with switches for the failures a
// real keychain can show.
type scenarioStore struct {
	inner     *cryptotest.MemoryKeyStore
	down      bool // every call fails
	readsOnly bool // reads work, writes fail

	privateReads int // Get calls for the private key
}

func (s *scenarioStore) Get(ctx context.Context, service, account string) (string, error) {
	if service == crypto.PrivateKeyService {
		s.privateReads++
	}
	if s.down {
		return "", errors.New(keychainDetail)
	}
	return s.inner.Get(ctx, service, account)
}

func (s *scenarioStore) Set(ctx context.Context, service, account, value string) error {
	if s.down || s.readsOnly {
		return errors.New(keychainDetail)
	}
	return s.inner.Set(ctx, service, account, value)
}

func (s *scenarioStore) Delete(ctx context.Context, service, account string) error {
	if s.down || s.readsOnly {
		return errors.New(keychainDetail)
	}
	return s.inner.Delete(ctx, service, account)
}

// recordingLog keeps what the service reports to the encryption log.
type recordingLog struct {
	mu      sync.Mutex
	entries []string
}

func (l *recordingLog) AddLog(_ context.Context, logType, message string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, logType+": "+message)
	return nil
}

func (l *recordingLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.entries, "\n")
}

func (l *recordingLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// cryptoState is the crypto part of a scenario.
type cryptoState struct {
	mem   *cryptotest.MemoryKeyStore
	store *scenarioStore
	log   *recordingLog
	mgr   *crypto.Manager
	svc   *crypto.Service

	other *crypto.Manager // another workbench with its own keys

	cancelled bool
	pubs      []string // answers to "ask for the public key", in order
	pubBefore string
	privSnap  string
	pubSnap   string

	text        string // the original text
	ciphertext  string
	ciphertexts []string
	blob        string
	result      string // what the last operation returned
	sample      string // original text of a previous-app sample
}

func (w *world) cry() *cryptoState {
	c := &w.cr
	if c.mgr == nil {
		c.mem = cryptotest.NewMemoryKeyStore()
		c.store = &scenarioStore{inner: c.mem}
		c.log = &recordingLog{}
		c.mgr = crypto.NewManager(c.store, c.log, crypto.WithKeyBits(1024))
		c.svc = crypto.NewService(c.mgr)
	}
	return c
}

func (c *cryptoState) ctx() context.Context {
	if !c.cancelled {
		return context.Background()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// ---- Given ----

func (w *world) aWorkbenchWithNoKeys() error {
	w.cry()
	return nil
}

func (w *world) aWorkbenchWithKeys() error {
	c := w.cry()
	pub, err := c.mgr.PublicKey(c.ctx())
	if err != nil {
		return fmt.Errorf("creating the keys: %w", err)
	}
	c.pubBefore = pub
	return nil
}

func (w *world) thePublicKeyIsMissingFromTheStore() error {
	c := w.cry()
	return c.mem.Delete(context.Background(), crypto.PublicKeyService, crypto.KeyAccount)
}

func (w *world) theStoredPrivateKeyCannotBeRead() error {
	c := w.cry()
	c.privSnap = "this is not a key"
	return c.mem.Set(context.Background(), crypto.PrivateKeyService, crypto.KeyAccount, c.privSnap)
}

func (w *world) thePrivateKeyIsMissingFromTheStore() error {
	c := w.cry()
	pub, err := c.mem.Get(context.Background(), crypto.PublicKeyService, crypto.KeyAccount)
	if err != nil {
		return err
	}
	c.pubSnap = pub
	return c.mem.Delete(context.Background(), crypto.PrivateKeyService, crypto.KeyAccount)
}

func (w *world) thePrivateKeyBelongsToAnotherPair() error {
	c := w.cry()
	ctx := context.Background()
	pub, err := c.mem.Get(ctx, crypto.PublicKeyService, crypto.KeyAccount)
	if err != nil {
		return err
	}
	foreign := cryptotest.NewMemoryKeyStore()
	if _, err := crypto.NewManager(foreign, nil, crypto.WithKeyBits(1024)).PublicKey(ctx); err != nil {
		return err
	}
	priv, err := foreign.Get(ctx, crypto.PrivateKeyService, crypto.KeyAccount)
	if err != nil {
		return err
	}
	c.pubSnap, c.privSnap = pub, priv
	return c.mem.Set(ctx, crypto.PrivateKeyService, crypto.KeyAccount, priv)
}

func (w *world) thePublicKeyIsDamaged() error {
	return w.cry().mem.Set(context.Background(), crypto.PublicKeyService, crypto.KeyAccount, "damaged, not a key")
}

func (w *world) theWorkbenchIsRestarted() error {
	c := w.cry()
	c.mgr = crypto.NewManager(c.store, c.log, crypto.WithKeyBits(1024))
	c.svc = crypto.NewService(c.mgr)
	c.store.privateReads = 0
	return nil
}

func (w *world) theKeyStoreIsUnavailable() error {
	w.cry().store.down = true
	return nil
}

func (w *world) theKeyStoreRefusesWrites() error {
	w.cry().store.readsOnly = true
	return nil
}

func (w *world) theRequestIsCancelled() error {
	w.cry().cancelled = true
	return nil
}

func (w *world) theKeysAreReplaced() error {
	c := w.cry()
	ctx := context.Background()
	for _, svc := range []string{crypto.PublicKeyService, crypto.PrivateKeyService} {
		if err := c.mem.Delete(ctx, svc, crypto.KeyAccount); err != nil {
			return err
		}
	}
	pub, err := c.mgr.PublicKey(ctx)
	if err != nil {
		return err
	}
	if pub == c.pubBefore {
		return errors.New("replacing the keys produced the same public key")
	}
	return nil
}

func (w *world) anotherWorkbench() error {
	w.cry().other = crypto.NewManager(cryptotest.NewMemoryKeyStore(), nil, crypto.WithKeyBits(1024))
	return nil
}

func (w *world) anotherWorkbenchEncrypted(text string) error {
	c := w.cry()
	if c.other == nil {
		return errors.New("there is no other workbench in this scenario")
	}
	ct, err := c.other.Encrypt(context.Background(), text)
	if err != nil {
		return err
	}
	c.ciphertext = ct
	return nil
}

func (w *world) anotherWorkbenchSealed(text string) error {
	c := w.cry()
	if c.other == nil {
		return errors.New("there is no other workbench in this scenario")
	}
	b, err := c.other.SealBlob(context.Background(), text)
	if err != nil {
		return err
	}
	c.blob = b
	return nil
}

func (w *world) aTextEncryptedByThisWorkbench(text string) error {
	c := w.cry()
	ct, err := c.svc.Encrypt(context.Background(), text)
	if err != nil {
		return err
	}
	c.text, c.ciphertext = text, ct
	return nil
}

func (w *world) aTextSealedByThisWorkbench(text string) error {
	c := w.cry()
	b, err := c.mgr.SealBlob(context.Background(), text)
	if err != nil {
		return err
	}
	c.text, c.blob = text, b
	return nil
}

func (w *world) theCiphertextIsCutShort(n int) error {
	c := w.cry()
	raw, err := base64.StdEncoding.DecodeString(c.ciphertext)
	if err != nil {
		return err
	}
	if n >= len(raw) {
		return fmt.Errorf("cannot cut %d bytes from %d", n, len(raw))
	}
	c.ciphertext = base64.StdEncoding.EncodeToString(raw[:len(raw)-n])
	return nil
}

func (w *world) oneByteOfTheCiphertextIsAltered() error {
	c := w.cry()
	raw, err := base64.StdEncoding.DecodeString(c.ciphertext)
	if err != nil {
		return err
	}
	raw[len(raw)/2] ^= 0xff
	c.ciphertext = base64.StdEncoding.EncodeToString(raw)
	return nil
}

func gzipBase64(data []byte) (string, error) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write(data); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b.Bytes()), nil
}

func (w *world) theBlobIsNotCompressed() error {
	w.cry().blob = base64.StdEncoding.EncodeToString([]byte("hello, this was never compressed"))
	return nil
}

func (w *world) theBlobIsCutInHalf() error {
	c := w.cry()
	raw, err := base64.StdEncoding.DecodeString(c.blob)
	if err != nil {
		return err
	}
	c.blob = base64.StdEncoding.EncodeToString(raw[:len(raw)/2])
	return nil
}

func (w *world) theBlobIsCompressedButNotEncrypted() error {
	b, err := gzipBase64([]byte("plain-secret"))
	if err != nil {
		return err
	}
	w.cry().blob = b
	return nil
}

func (w *world) theBlobExpandsTo(mib int) error {
	b, err := gzipBase64(bytes.Repeat([]byte("A"), mib<<20))
	if err != nil {
		return err
	}
	w.cry().blob = b
	return nil
}

// ---- When ----

func (w *world) iAskForThePublicKey() error {
	c := w.cry()
	pub, err := c.mgr.PublicKey(c.ctx())
	if err == nil {
		c.pubs = append(c.pubs, pub)
	}
	return w.record(err)
}

func (w *world) iEncrypt(text string) error {
	c := w.cry()
	out, err := c.svc.Encrypt(c.ctx(), text)
	c.text, c.result = text, ""
	if err == nil {
		c.ciphertext = out
		c.ciphertexts = append(c.ciphertexts, out)
	}
	return w.record(err)
}

func (w *world) iEncryptTimes(text string, n int) error {
	for i := 0; i < n; i++ {
		if err := w.iEncrypt(text); err != nil {
			return err
		}
		if w.err != nil {
			return nil
		}
	}
	return nil
}

func (w *world) iEncryptSize(n int) error { return w.iEncrypt(strings.Repeat("x", n)) }

func (w *world) iEncryptMax() error { return w.iEncryptSize(crypto.MaxPlaintextBytes) }

func (w *world) iEncryptOverMax() error { return w.iEncryptSize(crypto.MaxPlaintextBytes + 1) }

func (w *world) iDecryptTheCiphertext() error { return w.decrypt(w.cry().ciphertext) }

func (w *world) iDecryptLiteral(value string) error { return w.decrypt(value) }

func (w *world) iDecryptOverMax() error {
	return w.decrypt(strings.Repeat("A", crypto.MaxCiphertextChars+1))
}

func (w *world) decrypt(value string) error {
	c := w.cry()
	out, err := c.svc.Decrypt(c.ctx(), value)
	c.result = out
	return w.record(err)
}

func (w *world) iSealText(text string) error {
	c := w.cry()
	b, err := c.mgr.SealBlob(c.ctx(), text)
	c.text, c.blob, c.result = text, b, ""
	return w.record(err)
}

func (w *world) iSealSize(n int) error { return w.iSealText(strings.Repeat("y", n)) }

func (w *world) iOpenTheBlob() error { return w.open(w.cry().blob) }

func (w *world) iOpenLiteral(value string) error { return w.open(value) }

func (w *world) iOpenOverMax() error {
	return w.open(strings.Repeat("A", crypto.MaxCiphertextChars+1))
}

func (w *world) open(blob string) error {
	c := w.cry()
	out, err := c.mgr.OpenBlob(c.ctx(), blob)
	c.result = out
	return w.record(err)
}

// ---- previous-app samples ----

type interopCase struct {
	Name       string `json:"name"`
	PrivateKey string `json:"privateKey"`
	Plaintext  string `json:"plaintext"`
	Ciphertext string `json:"ciphertext"`
	Envelope   string `json:"envelope"`
}

type interopFile struct {
	Cases  []interopCase `json:"cases"`
	Legacy struct {
		PrivateKey string `json:"privateKey"`
		Input      string `json:"input"`
		Result     string `json:"jsEncryptTextResult"`
	} `json:"legacyPlaintextFallback"`
}

const interopPath = "../../../internal/services/crypto/testdata/interop.json"

func loadInterop() (*interopFile, error) {
	raw, err := os.ReadFile(interopPath)
	if err != nil {
		return nil, fmt.Errorf("reading the previous-app samples: %w", err)
	}
	var f interopFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parsing the previous-app samples: %w", err)
	}
	return &f, nil
}

func (w *world) usePreviousAppSample(name string, useEnvelope bool) error {
	c := w.cry()
	f, err := loadInterop()
	if err != nil {
		return err
	}
	for _, s := range f.Cases {
		if s.Name != name {
			continue
		}
		if err := c.mem.Set(context.Background(), crypto.PrivateKeyService, crypto.KeyAccount, s.PrivateKey); err != nil {
			return err
		}
		c.sample = s.Plaintext
		if useEnvelope {
			c.blob = s.Envelope
		} else {
			c.ciphertext = s.Ciphertext
		}
		return nil
	}
	return fmt.Errorf("no previous-app sample named %q", name)
}

func (w *world) thePreviousAppEncrypted(sample string, bits int, engine string) error {
	return w.usePreviousAppSample(fmt.Sprintf("%d/spki/%s/%s", bits, engine, sample), false)
}

func (w *world) thePreviousAppSealed(bits int, engine string) error {
	return w.usePreviousAppSample(fmt.Sprintf("%d/envelope/%s", bits, engine), true)
}

func (w *world) thePreviousAppStoredPlainText() error {
	c := w.cry()
	f, err := loadInterop()
	if err != nil {
		return err
	}
	if f.Legacy.Result != f.Legacy.Input {
		return errors.New("the sample no longer shows the plain text fallback")
	}
	if err := c.mem.Set(context.Background(), crypto.PrivateKeyService, crypto.KeyAccount, f.Legacy.PrivateKey); err != nil {
		return err
	}
	c.ciphertext = f.Legacy.Result
	return nil
}

// ---- Then ----

func (w *world) thePublicKeyIsValid() error {
	c := w.cry()
	if len(c.pubs) == 0 {
		return errors.New("no public key was returned")
	}
	if _, err := crypto.ParsePublicKey(c.pubs[len(c.pubs)-1]); err != nil {
		return fmt.Errorf("the public key is not a valid RSA public key: %w", err)
	}
	return nil
}

func (w *world) theKeyStoreHoldsAPair() error {
	c := w.cry()
	for _, svc := range []string{crypto.PublicKeyService, crypto.PrivateKeyService} {
		if v, err := c.mem.Get(context.Background(), svc, crypto.KeyAccount); err != nil || v == "" {
			return fmt.Errorf("key store entry %s: value present=%t, err=%v", svc, v != "", err)
		}
	}
	return nil
}

func (w *world) theKeyStoreHoldsNo(which string, services ...string) error {
	c := w.cry()
	for _, svc := range services {
		if _, err := c.mem.Get(context.Background(), svc, crypto.KeyAccount); !errors.Is(err, crypto.ErrKeyNotFound) {
			return fmt.Errorf("expected no %s in the key store, got err=%v", which, err)
		}
	}
	return nil
}

func (w *world) theKeyStoreHoldsNoKeys() error {
	return w.theKeyStoreHoldsNo("keys", crypto.PublicKeyService, crypto.PrivateKeyService)
}

func (w *world) theKeyStoreHoldsNoPublicKey() error {
	return w.theKeyStoreHoldsNo("public key", crypto.PublicKeyService)
}

func (w *world) theKeyStoreHoldsNoPrivateKey() error {
	return w.theKeyStoreHoldsNo("private key", crypto.PrivateKeyService)
}

func (w *world) theStoredPublicKeyIsUnchanged() error {
	c := w.cry()
	got, err := c.mem.Get(context.Background(), crypto.PublicKeyService, crypto.KeyAccount)
	if err != nil {
		return err
	}
	if got != c.pubSnap {
		return errors.New("the stored public key was modified")
	}
	return nil
}

func (w *world) theStoredPublicKeyIsTheOldOne() error {
	c := w.cry()
	got, err := c.mem.Get(context.Background(), crypto.PublicKeyService, crypto.KeyAccount)
	if err != nil {
		return err
	}
	if got != c.pubBefore {
		return errors.New("the stored public key is not the one derived from the private key")
	}
	return nil
}

func (w *world) thePrivateKeyWasReadTimes(n int) error {
	if got := w.cry().store.privateReads; got != n {
		return fmt.Errorf("the private key was read %d times, want %d", got, n)
	}
	return nil
}

func (w *world) bothAnswersAreTheSame() error {
	c := w.cry()
	if len(c.pubs) != 2 {
		return fmt.Errorf("expected 2 answers, have %d", len(c.pubs))
	}
	if c.pubs[0] != c.pubs[1] {
		return errors.New("the two answers differ")
	}
	return nil
}

func (w *world) thePublicKeyIsTheOldOne() error {
	c := w.cry()
	if len(c.pubs) == 0 || c.pubs[len(c.pubs)-1] != c.pubBefore {
		return errors.New("the public key is not the one derived from the existing private key")
	}
	return nil
}

func (w *world) thePrivateKeyIsUnchanged() error {
	c := w.cry()
	got, err := c.mem.Get(context.Background(), crypto.PrivateKeyService, crypto.KeyAccount)
	if err != nil {
		return err
	}
	if got != c.privSnap {
		return errors.New("the stored private key was modified")
	}
	return nil
}

func (w *world) theDecryptedTextIs(want string) error {
	if got := w.cry().result; got != want {
		return fmt.Errorf("decrypted text is %q, want %q", got, want)
	}
	return nil
}

func (w *world) theDecryptedTextEqualsOriginal() error {
	c := w.cry()
	if c.result != c.text {
		return fmt.Errorf("round trip changed the text: got %d bytes, want %d bytes", len(c.result), len(c.text))
	}
	return nil
}

func (w *world) theTextIsTheSamplesOriginal() error {
	c := w.cry()
	if c.result != c.sample {
		return fmt.Errorf("got %d bytes, want the sample's %d bytes", len(c.result), len(c.sample))
	}
	return nil
}

func (w *world) theCiphertextDiffersFromTheText() error {
	c := w.cry()
	if c.ciphertext == "" || c.ciphertext == c.text {
		return fmt.Errorf("ciphertext %q is empty or equal to the text", c.ciphertext)
	}
	return nil
}

func (w *world) iEncryptAgain(text string) error { return w.iEncrypt(text) }

func (w *world) theTwoCiphertextsDiffer() error {
	c := w.cry()
	if len(c.ciphertexts) != 2 || c.ciphertexts[0] == c.ciphertexts[1] {
		return errors.New("expected two different ciphertexts")
	}
	return nil
}

func (w *world) bothCiphertextsDecryptTo(want string) error {
	c := w.cry()
	for i, ct := range c.ciphertexts {
		got, err := c.svc.Decrypt(context.Background(), ct)
		if err != nil || got != want {
			return fmt.Errorf("ciphertext %d decrypts to %q (err %v), want %q", i+1, got, err, want)
		}
	}
	return nil
}

func (w *world) noTextIsReturned() error {
	if got := w.cry().result; got != "" {
		return fmt.Errorf("a failed operation returned %d bytes of text", len(got))
	}
	return nil
}

func (w *world) theRendererIsLimitedToCrypto() error {
	c := w.cry()
	typ := reflect.TypeOf(c.svc)
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"Decrypt", "Encrypt"}; !slices.Equal(got, want) {
		return fmt.Errorf("the renderer-facing crypto API offers %v, want %v", got, want)
	}
	st := typ.Elem()
	for i := 0; i < st.NumField(); i++ {
		if f := st.Field(i); f.IsExported() || f.Anonymous {
			return fmt.Errorf("field %s widens the renderer-facing API", f.Name)
		}
	}
	return nil
}

// secrets lists what must never appear in an error or the log.
func (c *cryptoState) secrets() []string {
	var out []string
	ctx := context.Background()
	for _, svc := range []string{crypto.PrivateKeyService, crypto.PublicKeyService} {
		if v, err := c.mem.Get(ctx, svc, crypto.KeyAccount); err == nil && v != "" {
			out = append(out, v)
			// the base64 body on its own, in case only part of the PEM leaks
			if lines := strings.Split(strings.TrimSpace(v), "\n"); len(lines) > 2 {
				out = append(out, lines[1])
			}
		}
	}
	out = append(out, "-----BEGIN", c.ciphertext, c.text, c.blob)
	return slices.DeleteFunc(out, func(s string) bool { return len(s) < 4 })
}

func containsAny(haystack string, needles []string) (string, bool) {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return n, true
		}
	}
	return "", false
}

func (w *world) theErrorRevealsNothing() error {
	if w.err == nil {
		return errors.New("there was no error")
	}
	if n, bad := containsAny(w.err.Error(), w.cry().secrets()); bad {
		return fmt.Errorf("error message %q reveals %.12q...", w.err, n)
	}
	return nil
}

func (w *world) theLogHasEntries() error {
	if w.cry().log.count() == 0 {
		return errors.New("nothing was reported to the encryption log")
	}
	return nil
}

func (w *world) theLogDoesNotContain(text string) error {
	if strings.Contains(w.cry().log.text(), text) {
		return fmt.Errorf("the encryption log contains %q", text)
	}
	return nil
}

func (w *world) theLogRevealsNothing() error {
	c := w.cry()
	if n, bad := containsAny(c.log.text(), c.secrets()); bad {
		return fmt.Errorf("the encryption log reveals %.12q...", n)
	}
	return nil
}

func registerCrypto(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a workbench with no encryption keys yet$`, w.aWorkbenchWithNoKeys)
	sc.Step(`^a workbench that already has encryption keys$`, w.aWorkbenchWithKeys)
	sc.Step(`^the public key is missing from the key store$`, w.thePublicKeyIsMissingFromTheStore)
	sc.Step(`^a workbench whose stored private key cannot be read as a key$`, w.theStoredPrivateKeyCannotBeRead)
	sc.Step(`^the private key is missing from the key store$`, w.thePrivateKeyIsMissingFromTheStore)
	sc.Step(`^the stored private key belongs to a different key pair$`, w.thePrivateKeyBelongsToAnotherPair)
	sc.Step(`^the stored public key is damaged$`, w.thePublicKeyIsDamaged)
	sc.Step(`^the workbench is restarted$`, w.theWorkbenchIsRestarted)
	sc.Step(`^the key store is unavailable$`, w.theKeyStoreIsUnavailable)
	sc.Step(`^the key store refuses to save anything$`, w.theKeyStoreRefusesWrites)
	sc.Step(`^the request is cancelled before it starts$`, w.theRequestIsCancelled)
	sc.Step(`^the workbench's encryption keys are replaced with new ones$`, w.theKeysAreReplaced)
	sc.Step(`^another workbench with its own encryption keys$`, w.anotherWorkbench)
	sc.Step(`^another workbench encrypted "([^"]*)"$`, w.anotherWorkbenchEncrypted)
	sc.Step(`^another workbench sealed "([^"]*)" as a blob$`, w.anotherWorkbenchSealed)
	sc.Step(`^a text "([^"]*)" encrypted by this workbench$`, w.aTextEncryptedByThisWorkbench)
	sc.Step(`^a text "([^"]*)" sealed as a blob by this workbench$`, w.aTextSealedByThisWorkbench)
	sc.Step(`^the ciphertext is cut short by (\d+) bytes$`, w.theCiphertextIsCutShort)
	sc.Step(`^one byte of the ciphertext is altered$`, w.oneByteOfTheCiphertextIsAltered)
	sc.Step(`^the blob is replaced by data that is not compressed$`, w.theBlobIsNotCompressed)
	sc.Step(`^the blob is cut in half$`, w.theBlobIsCutInHalf)
	sc.Step(`^the blob is replaced by data that was compressed but never encrypted$`, w.theBlobIsCompressedButNotEncrypted)
	sc.Step(`^the blob is replaced by compressed data that expands to (\d+) MiB$`, w.theBlobExpandsTo)

	sc.Step(`^I ask for the public key( again)?$`, func(string) error { return w.iAskForThePublicKey() })
	sc.Step(`^I encrypt "([^"]*)"$`, w.iEncrypt)
	sc.Step(`^I encrypt "([^"]*)" again$`, w.iEncryptAgain)
	sc.Step(`^I encrypt "([^"]*)" (\d+) times$`, w.iEncryptTimes)
	sc.Step(`^I encrypt a text of (\d+) bytes$`, w.iEncryptSize)
	sc.Step(`^I encrypt a text of exactly the maximum size$`, w.iEncryptMax)
	sc.Step(`^I encrypt a text one byte over the maximum size$`, w.iEncryptOverMax)
	sc.Step(`^I decrypt the ciphertext$`, w.iDecryptTheCiphertext)
	sc.Step(`^I decrypt "([^"]*)"$`, w.iDecryptLiteral)
	sc.Step(`^I decrypt a ciphertext one character over the maximum size$`, w.iDecryptOverMax)
	sc.Step(`^I seal "([^"]*)" as a metadata blob$`, w.iSealText)
	sc.Step(`^I seal a text of (\d+) bytes as a metadata blob$`, w.iSealSize)
	sc.Step(`^I open the metadata blob$`, w.iOpenTheBlob)
	sc.Step(`^I open "([^"]*)"$`, w.iOpenLiteral)
	sc.Step(`^I open a blob one character over the maximum size$`, w.iOpenOverMax)

	sc.Step(`^the previous app encrypted its "([^"]*)" sample with a (\d+)-bit key using its (browser|node) engine$`, w.thePreviousAppEncrypted)
	sc.Step(`^the previous app sealed a metadata blob with a (\d+)-bit key using its (browser|node) engine$`, w.thePreviousAppSealed)
	sc.Step(`^the previous app stored a secret as plain text because it could not encrypt it$`, w.thePreviousAppStoredPlainText)

	sc.Step(`^the public key is a valid RSA public key$`, w.thePublicKeyIsValid)
	sc.Step(`^the key store now holds a key pair$`, w.theKeyStoreHoldsAPair)
	sc.Step(`^the key store holds no keys$`, w.theKeyStoreHoldsNoKeys)
	sc.Step(`^the key store holds no public key$`, w.theKeyStoreHoldsNoPublicKey)
	sc.Step(`^the key store holds no private key$`, w.theKeyStoreHoldsNoPrivateKey)
	sc.Step(`^the stored public key is unchanged$`, w.theStoredPublicKeyIsUnchanged)
	sc.Step(`^the stored public key is the one the workbench had before$`, w.theStoredPublicKeyIsTheOldOne)
	sc.Step(`^the private key was read from the key store (\d+) times?$`, w.thePrivateKeyWasReadTimes)
	sc.Step(`^both answers are the same public key$`, w.bothAnswersAreTheSame)
	sc.Step(`^the public key is the one the workbench had before$`, w.thePublicKeyIsTheOldOne)
	sc.Step(`^the stored private key is unchanged$`, w.thePrivateKeyIsUnchanged)
	sc.Step(`^the decrypted text is "([^"]*)"$`, w.theDecryptedTextIs)
	sc.Step(`^the (?:decrypted|opened) text equals the original$`, w.theDecryptedTextEqualsOriginal)
	sc.Step(`^the (?:decrypted|opened) text is the sample's original text$`, w.theTextIsTheSamplesOriginal)
	sc.Step(`^the ciphertext differs from the text$`, w.theCiphertextDiffersFromTheText)
	sc.Step(`^the two ciphertexts differ$`, w.theTwoCiphertextsDiffer)
	sc.Step(`^both ciphertexts decrypt to "([^"]*)"$`, w.bothCiphertextsDecryptTo)
	sc.Step(`^no text is returned$`, w.noTextIsReturned)
	sc.Step(`^the renderer is limited to encrypting and decrypting text$`, w.theRendererIsLimitedToCrypto)
	sc.Step(`^the error message reveals no key material, text or ciphertext$`, w.theErrorRevealsNothing)
	sc.Step(`^the encryption log has entries$`, w.theLogHasEntries)
	sc.Step(`^the encryption log does not contain "([^"]*)"$`, w.theLogDoesNotContain)
	sc.Step(`^the encryption log reveals no key material, text or ciphertext$`, w.theLogRevealsNothing)
}
