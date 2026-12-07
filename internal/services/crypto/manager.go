package crypto

import (
	"context"
	"crypto/rsa"
	"errors"
	"sync"
)

// Manager does the key handling and encryption for Go code. It must not be
// registered as a webview service: it hands out keys. Use Service for that.
type Manager struct {
	store KeyStore
	log   Logger
	bits  int

	// mu serialises key creation so two first calls cannot generate two pairs.
	mu sync.Mutex
	// verified is set, under mu, once the stored private key was seen to match
	// the stored public key.
	verified bool
}

// Option configures a Manager.
type Option func(*Manager)

// WithKeyBits sets the size of newly generated keys (default 2048). The
// Electron app generated 1024-bit keys on Windows and honoured RSA_KEY_LENGTH;
// neither is carried over. Keys already in the store are used at any size from
// 1024 bits. Generation accepts 1024 to 8192 bits in steps of 8; anything else
// makes PublicKey fail with ErrInvalidKey.
func WithKeyBits(bits int) Option { return func(m *Manager) { m.bits = bits } }

// NewManager returns a Manager over store. log may be nil.
func NewManager(store KeyStore, log Logger, opts ...Option) *Manager {
	m := &Manager{store: store, log: log, bits: defaultKeyBits}
	for _, o := range opts {
		o(m)
	}
	return m
}

func (m *Manager) logf(ctx context.Context, typ, msg string) {
	if m.log != nil {
		_ = m.log.AddLog(ctx, typ, msg) // logging must never fail a crypto operation
	}
}

// fail logs the sentinel (nothing else) and returns err.
func (m *Manager) fail(ctx context.Context, err error) error {
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		m.logf(ctx, "error", "Error in the RSA cryptosystem. Details: "+err.Error())
	}
	return err
}

// storeErr maps a key store error: absence and cancellation pass through,
// anything else becomes ErrKeyStore so no store detail escapes.
func storeErr(err error) error {
	switch {
	case errors.Is(err, ErrKeyNotFound):
		return ErrKeyNotFound
	case errors.Is(err, ErrValueTooLarge):
		return ErrValueTooLarge
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return ErrKeyStore
	}
}

// PublicKey returns the stored public key, creating the pair on first use as
// the Electron 'public-key:get' handler did. Unlike Electron it never replaces
// a private key that exists and never regenerates over a half-present pair.
//
//   - Both entries present: the first call per Manager reads the private entry
//     and checks that it belongs to the stored public key; later calls skip the
//     check. A missing private entry is ErrKeyNotFound, a private entry that
//     cannot be read or whose modulus or exponent differ is ErrInvalidKey. In
//     those cases the caller must not encrypt: the ciphertext could never be
//     decrypted. An unverifiable pair fails closed, nothing is rewritten.
//   - Public entry missing or unparseable, private present: the public key is
//     derived from the private key and stored again. The private entry is
//     never written.
//   - Public entry unparseable and no private entry: ErrInvalidKey.
//   - Neither present: a new pair is generated. The private key is written
//     before the public one, so a failure part-way cannot leave a public key
//     that nothing can decrypt for.
//
// The verified state is per Manager; keys replaced behind its back by another
// process are not noticed until the next start.
func (m *Manager) PublicKey(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var pubErr error // why a stored public entry cannot be used
	pub, err := m.store.Get(ctx, PublicKeyService, KeyAccount)
	if err == nil {
		pk, perr := ParsePublicKey(pub)
		if perr == nil {
			if !m.verified {
				if verr := m.verifyPair(ctx, pk); verr != nil {
					return "", m.fail(ctx, verr)
				}
				m.verified = true
			}
			return pub, nil
		}
		pubErr = perr
	} else if err = storeErr(err); !errors.Is(err, ErrKeyNotFound) {
		return "", m.fail(ctx, err)
	}

	privPEM, err := m.store.Get(ctx, PrivateKeyService, KeyAccount)
	switch {
	case err == nil:
		priv, perr := ParsePrivateKey(privPEM)
		if perr != nil {
			return "", m.fail(ctx, perr) // never overwrite a key we cannot read
		}
		pub = marshalPublic(&priv.PublicKey)
	default:
		if err = storeErr(err); !errors.Is(err, ErrKeyNotFound) {
			return "", m.fail(ctx, err)
		}
		if pubErr != nil {
			return "", m.fail(ctx, pubErr) // corrupt public entry, nothing to repair it from
		}
		var gerr error
		pub, privPEM, gerr = generatePair(m.bits)
		if gerr != nil {
			return "", m.fail(ctx, gerr)
		}
		if err := m.store.Set(ctx, PrivateKeyService, KeyAccount, privPEM); err != nil {
			return "", m.fail(ctx, storeErr(err))
		}
	}
	if err := m.store.Set(ctx, PublicKeyService, KeyAccount, pub); err != nil {
		return "", m.fail(ctx, storeErr(err))
	}
	m.verified = true // the pair was just derived or generated here
	return pub, nil
}

// verifyPair checks the stored private key against pk. It never writes.
func (m *Manager) verifyPair(ctx context.Context, pk *rsa.PublicKey) error {
	privPEM, err := m.store.Get(ctx, PrivateKeyService, KeyAccount)
	if err != nil {
		return storeErr(err)
	}
	priv, err := ParsePrivateKey(privPEM)
	if err != nil {
		return err
	}
	if priv.N.Cmp(pk.N) != 0 || priv.E != pk.E {
		return ErrInvalidKey
	}
	return nil
}

// Encrypt encrypts text with the stored public key.
func (m *Manager) Encrypt(ctx context.Context, text string) (string, error) {
	m.logf(ctx, "process", "Use the RSA cryptosystem to encrypt a text")
	pub, err := m.PublicKey(ctx)
	if err != nil {
		return "", err
	}
	out, err := EncryptText(ctx, pub, text)
	if err != nil {
		return "", m.fail(ctx, err)
	}
	return out, nil
}

// Decrypt decrypts ciphertext with the stored private key. It never creates
// keys: a missing private key is ErrKeyNotFound. An empty ciphertext returns
// an empty string.
func (m *Manager) Decrypt(ctx context.Context, ciphertext string) (string, error) {
	m.logf(ctx, "process", "Use the RSA cryptosystem to decrypt a text")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ciphertext == "" {
		return "", nil
	}
	priv, err := m.store.Get(ctx, PrivateKeyService, KeyAccount)
	if err != nil {
		return "", m.fail(ctx, storeErr(err))
	}
	out, err := DecryptText(ctx, priv, ciphertext)
	if err != nil {
		return "", m.fail(ctx, err)
	}
	return out, nil
}
