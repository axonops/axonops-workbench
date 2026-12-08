package keychain

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
)

const (
	// maxNameBytes bounds a service or account name.
	maxNameBytes = 256
	// maxWindowsBlob is CRED_MAX_CREDENTIAL_BLOB_SIZE. go-keyring uses the
	// same limit. Values are stored as UTF-8, so it is a byte count.
	maxWindowsBlob = 2560
)

// backend is one platform keychain. Implementations map "no such entry" to
// errAbsent and "too big for this platform" to errTooBig and may return any
// other error, which Store hides. get returns the raw stored value; delete of
// an absent entry returns nil.
type backend interface {
	get(service, account string) (string, error)
	set(service, account, value string) error
	delete(service, account string) error
}

var (
	errAbsent = errors.New("keychain: entry absent")
	errTooBig = errors.New("keychain: value too big")
	// ErrInvalidName is returned for an empty, oversized or NUL-containing
	// service or account name, and for a value containing NUL.
	ErrInvalidName = errors.New("keychain: invalid name or value")
)

// Store is the OS keychain as a crypto.KeyStore. It is for Go code and must
// not be registered as a webview service: it reads any service. Use Service.
type Store struct {
	b       backend
	timeout time.Duration
	// sem serialises backend calls: one slot, held by the goroutine that runs
	// the call until it returns, even if its caller gave up.
	sem chan struct{}
	// abandoned counts calls whose caller gave up while the backend was still
	// blocked. While it is non-zero, calls fail fast instead of starting more
	// goroutines behind a stuck one.
	abandoned atomic.Int32
}

// callTimeout bounds one backend call. A Secret Service prompt can wait for
// the user indefinitely, and the upstream libraries take no context.
const callTimeout = 60 * time.Second

var _ crypto.KeyStore = (*Store)(nil)

// NewStore returns a Store over the keychain of the running OS.
func NewStore() *Store { return newStore(platformBackend()) }

func newStore(b backend) *Store {
	return &Store{b: b, timeout: callTimeout, sem: make(chan struct{}, 1)}
}

// Call states: the backend goroutine and its caller race to settle a call.
const (
	callRunning int32 = iota
	callDone
	callAbandoned
)

type callResult struct {
	val string
	err error
}

// run executes fn on its own goroutine so that a backend that never returns
// cannot hold the caller. The caller waits for the result, ctx or the timeout.
// Backend calls are serialised. If one is abandoned while still blocked, later
// calls return crypto.ErrKeyStore at once until it finishes, so at most one
// goroutine is ever stuck. Backend errors are mapped with storeErr; a ctx error is returned as is.
func (s *Store) run(ctx context.Context, fn func() (string, error)) (string, error) {
	if s.abandoned.Load() > 0 {
		return "", crypto.ErrKeyStore
	}
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()

	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		return "", crypto.ErrKeyStore
	}

	var state atomic.Int32
	done := make(chan callResult, 1)
	go func() {
		v, err := fn()
		err = storeErr(err)
		if state.CompareAndSwap(callRunning, callDone) {
			done <- callResult{v, err}
		} else {
			s.abandoned.Add(-1) // the caller left; the backend is free again
		}
		<-s.sem
	}()

	abandon := func() bool {
		if state.CompareAndSwap(callRunning, callAbandoned) {
			s.abandoned.Add(1)
			return true
		}
		return false
	}
	select {
	case r := <-done:
		return r.val, r.err
	case <-ctx.Done():
		if abandon() {
			return "", ctx.Err()
		}
	case <-timer.C:
		if abandon() {
			return "", crypto.ErrKeyStore
		}
	}
	r := <-done // finished at the same moment: use its result
	return r.val, r.err
}

func validName(s string) bool {
	return s != "" && len(s) <= maxNameBytes && !strings.ContainsRune(s, 0) && utf8.ValidString(s)
}

func check(ctx context.Context, service, account string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validName(service) || !validName(account) {
		return ErrInvalidName
	}
	return nil
}

// storeErr turns a backend error into a crypto sentinel. The backend error
// text can name paths, bus addresses or the entry, so it is dropped.
func storeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errAbsent):
		return crypto.ErrKeyNotFound
	case errors.Is(err, errTooBig):
		return crypto.ErrValueTooLarge
	default:
		return crypto.ErrKeyStore
	}
}

// Get implements crypto.KeyStore. An absent entry is crypto.ErrKeyNotFound.
func (s *Store) Get(ctx context.Context, service, account string) (string, error) {
	if err := check(ctx, service, account); err != nil {
		return "", err
	}
	raw, err := s.run(ctx, func() (string, error) { return s.b.get(service, account) })
	if err != nil {
		return "", err
	}
	return cleanValue(raw), nil
}

// Set implements crypto.KeyStore. A value the platform cannot hold is
// crypto.ErrValueTooLarge and nothing is stored.
func (s *Store) Set(ctx context.Context, service, account, value string) error {
	if err := check(ctx, service, account); err != nil {
		return err
	}
	if strings.ContainsRune(value, 0) {
		return ErrInvalidName // would not survive the NUL clean-up on read
	}
	_, err := s.run(ctx, func() (string, error) { return "", s.b.set(service, account, value) })
	return err
}

// Delete implements crypto.KeyStore. Deleting an absent entry is not an error.
func (s *Store) Delete(ctx context.Context, service, account string) error {
	if err := check(ctx, service, account); err != nil {
		return err
	}
	_, err := s.run(ctx, func() (string, error) { return "", s.b.delete(service, account) })
	return err
}

// isKeyPairService reports whether service holds the RSA key pair, which the
// generator module wrote with its own entry layout.
func isKeyPairService(service string) bool {
	return service == crypto.PublicKeyService || service == crypto.PrivateKeyService
}

// winTarget is the Credential Manager target name of an entry.
func winTarget(service, account string) string {
	if isKeyPairService(service) {
		return service
	}
	return service + "/" + account
}

// ssAttributes are the Secret Service attributes that identify an entry.
func ssAttributes(service, account string) map[string]string {
	if isKeyPairService(service) {
		return map[string]string{"service": service, "username": account}
	}
	return map[string]string{"service": service, "account": account}
}

// ssLabel is the display label of a Secret Service item.
func ssLabel(service, account string) string {
	if isKeyPairService(service) {
		return "Password for '" + account + "' on '" + service + "'"
	}
	return service + "/" + account
}

// exceedsWindowsBlob reports whether value cannot be stored in a Windows
// credential. Nothing is truncated: the caller must refuse the write.
func exceedsWindowsBlob(value string) bool { return len(value) > maxWindowsBlob }

// cleanValue undoes the encodings seen in values read back from Windows: a
// UTF-16LE blob is decoded and stray NUL bytes are dropped.
func cleanValue(raw string) string {
	if isUTF16LE(raw) {
		u := make([]uint16, len(raw)/2)
		for i := range u {
			u[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
		}
		raw = string(utf16.Decode(u))
	}
	return strings.ReplaceAll(raw, "\x00", "")
}

// isUTF16LE detects UTF-16LE text in the ASCII range: an even number of
// bytes, every second byte NUL and at least one other byte set.
func isUTF16LE(s string) bool {
	if len(s) < 2 || len(s)%2 != 0 {
		return false
	}
	nonzero := false
	for i := 0; i < len(s); i += 2 {
		if s[i+1] != 0 {
			return false
		}
		if s[i] != 0 {
			nonzero = true
		}
	}
	return nonzero
}

// decodeSecurityHex undoes the hex form in which macOS `security -w` prints a
// value that is multi-line or not plain ASCII. Only a string that is valid hex
// of valid UTF-8 containing a control character or a non-ASCII rune is
// decoded; anything else, including a value that merely looks like hex, is
// returned as is.
func decodeSecurityHex(s string) string {
	if len(s) < 2 || len(s)%2 != 0 {
		return s
	}
	b := make([]byte, len(s)/2)
	for i := range b {
		hi, ok1 := hexVal(s[2*i])
		lo, ok2 := hexVal(s[2*i+1])
		if !ok1 || !ok2 {
			return s
		}
		b[i] = hi<<4 | lo
	}
	if !utf8.Valid(b) {
		return s
	}
	for _, r := range string(b) {
		if r < 0x20 || r >= 0x80 {
			return string(b)
		}
	}
	return s
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
