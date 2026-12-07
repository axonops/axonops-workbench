package crypto

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func newTestManager(t *testing.T, store KeyStore) (*Manager, *recLogger) {
	t.Helper()
	lg := &recLogger{}
	return NewManager(store, lg, WithKeyBits(1024)), lg
}

func TestManager_PublicKey_GeneratesOnceInStoreFormat(t *testing.T) {
	store := newMemStore()
	m, _ := newTestManager(t, store)
	ctx := context.Background()

	pub, err := m.PublicKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pub, "-----BEGIN RSA PUBLIC KEY-----\n") {
		t.Fatalf("public key is not PKCS#1 PEM: %.40q", pub)
	}
	priv, err := store.Get(ctx, PrivateKeyService, KeyAccount)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(priv, "-----BEGIN RSA PRIVATE KEY-----\n") {
		t.Fatal("private key is not PKCS#1 PEM")
	}
	if got, _ := store.Get(ctx, PublicKeyService, KeyAccount); got != pub {
		t.Fatal("public key not stored under the Electron keychain name")
	}
	again, err := m.PublicKey(ctx)
	if err != nil || again != pub {
		t.Fatalf("second call changed the key: %v", err)
	}
}

func TestManager_PublicKey_Concurrent(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	var wg sync.WaitGroup
	res := make([]string, 8)
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i], _ = m.PublicKey(context.Background())
		}()
	}
	wg.Wait()
	for _, r := range res {
		if r == "" || r != res[0] {
			t.Fatal("concurrent first calls produced different key pairs")
		}
	}
}

func TestManager_PublicKey_DerivedFromExistingPrivate(t *testing.T) {
	k, _, _ := testPairs(t)
	store := newMemStore()
	ctx := context.Background()
	_ = store.Set(ctx, PrivateKeyService, KeyAccount, k.privPKCS1)
	m, _ := newTestManager(t, store)

	pub, err := m.PublicKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pub != k.pubPKCS1 {
		t.Fatal("public key not derived from the stored private key")
	}
	if got, _ := store.Get(ctx, PrivateKeyService, KeyAccount); got != k.privPKCS1 {
		t.Fatal("existing private key was replaced")
	}
}

func TestManager_PublicKey_NeverOverwritesUnreadablePrivate(t *testing.T) {
	store := newMemStore()
	ctx := context.Background()
	_ = store.Set(ctx, PrivateKeyService, KeyAccount, "corrupt-but-precious")
	m, _ := newTestManager(t, store)

	if _, err := m.PublicKey(ctx); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("err = %v, want ErrInvalidKey", err)
	}
	if got, _ := store.Get(ctx, PrivateKeyService, KeyAccount); got != "corrupt-but-precious" {
		t.Fatal("unreadable private key was overwritten")
	}
	if _, err := store.Get(ctx, PublicKeyService, KeyAccount); !errors.Is(err, ErrKeyNotFound) {
		t.Fatal("a public key was created next to an unreadable private key")
	}
}

func TestManager_PublicKey_StoredPublicInvalid(t *testing.T) {
	store := newMemStore()
	_ = store.Set(context.Background(), PublicKeyService, KeyAccount, "junk")
	m, _ := newTestManager(t, store)
	if _, err := m.PublicKey(context.Background()); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("err = %v", err)
	}
}

func TestManager_PublicKey_PrivateWrittenBeforePublic(t *testing.T) {
	mem := newMemStore()
	store := &failingStore{KeyStore: mem, failSet: map[string]bool{PublicKeyService: true}}
	m, _ := newTestManager(t, store)
	ctx := context.Background()

	if _, err := m.PublicKey(ctx); !errors.Is(err, ErrKeyStore) {
		t.Fatalf("err = %v, want ErrKeyStore", err)
	}
	if _, err := mem.Get(ctx, PrivateKeyService, KeyAccount); err != nil {
		t.Fatal("private key must be stored first")
	}
	// A retry reuses that private key instead of replacing it.
	first, _ := mem.Get(ctx, PrivateKeyService, KeyAccount)
	store.failSet = nil
	if _, err := m.PublicKey(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := mem.Get(ctx, PrivateKeyService, KeyAccount); got != first {
		t.Fatal("retry replaced the private key")
	}
}

func TestManager_StoreFailures_NoDetailLeaks(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		mk   func() *failingStore
		op   func(*Manager) error
	}{
		{"get public", func() *failingStore {
			return &failingStore{KeyStore: newMemStore(), failGet: map[string]bool{PublicKeyService: true}}
		}, func(m *Manager) error { _, err := m.PublicKey(ctx); return err }},
		{"get private while deriving", func() *failingStore {
			return &failingStore{KeyStore: newMemStore(), failGet: map[string]bool{PrivateKeyService: true}}
		}, func(m *Manager) error { _, err := m.PublicKey(ctx); return err }},
		{"set private", func() *failingStore {
			return &failingStore{KeyStore: newMemStore(), failSet: map[string]bool{PrivateKeyService: true}}
		}, func(m *Manager) error { _, err := m.Encrypt(ctx, "x"); return err }},
		{"get private for decrypt", func() *failingStore {
			s := &failingStore{KeyStore: newMemStore(), failGet: map[string]bool{PrivateKeyService: true}}
			return s
		}, func(m *Manager) error { _, err := m.Decrypt(ctx, "AAAA"); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, lg := newTestManager(t, tc.mk())
			err := tc.op(m)
			if !errors.Is(err, ErrKeyStore) {
				t.Fatalf("err = %v, want ErrKeyStore", err)
			}
			if strings.Contains(err.Error(), "secret-detail") || strings.Contains(lg.all(), "secret-detail") {
				t.Fatal("key store detail leaked into error or log")
			}
		})
	}
}

func TestManager_EncryptDecrypt_Stored(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	ctx := context.Background()
	for _, text := range []string{"", "root", "pässwörd €", strings.Repeat("long", 100)} {
		ct, err := m.Encrypt(ctx, text)
		if err != nil {
			t.Fatal(err)
		}
		got, err := m.Decrypt(ctx, ct)
		if err != nil || got != text {
			t.Fatalf("got %q, %v", got, err)
		}
	}
}

func TestManager_Decrypt_NoKeyDoesNotCreateOne(t *testing.T) {
	store := newMemStore()
	m, _ := newTestManager(t, store)
	ctx := context.Background()
	if _, err := m.Decrypt(ctx, "AAAA"); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("err = %v, want ErrKeyNotFound", err)
	}
	if _, err := store.Get(ctx, PublicKeyService, KeyAccount); !errors.Is(err, ErrKeyNotFound) {
		t.Fatal("Decrypt created keys")
	}
	if got, err := m.Decrypt(ctx, ""); err != nil || got != "" {
		t.Fatalf("empty input: %q, %v", got, err)
	}
}

func TestManager_Decrypt_WrongStoredKey(t *testing.T) {
	m1, _ := newTestManager(t, newMemStore())
	m2, _ := newTestManager(t, newMemStore())
	ct, err := m1.Encrypt(context.Background(), "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m2.PublicKey(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Decrypt(context.Background(), ct); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("err = %v, want ErrInvalidCiphertext", err)
	}
}

func TestManager_BadKeyBits(t *testing.T) {
	for _, bits := range []int{0, -1, 512, 1023, 1031, 16384} {
		m := NewManager(newMemStore(), nil, WithKeyBits(bits))
		if _, err := m.PublicKey(context.Background()); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("bits=%d: err = %v, want ErrInvalidKey", bits, err)
		}
	}
}

func TestManager_Cancelled(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.PublicKey(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("PublicKey: %v", err)
	}
	if _, err := m.Encrypt(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Encrypt: %v", err)
	}
	if _, err := m.Decrypt(ctx, "AAAA"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Decrypt: %v", err)
	}
}

func TestManager_LogsContainNoSecrets(t *testing.T) {
	store := newMemStore()
	m, lg := newTestManager(t, store)
	ctx := context.Background()
	const secret = "PLAINTEXT-SECRET-42"
	ct, err := m.Encrypt(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = m.Decrypt(ctx, ct)
	_, _ = m.Decrypt(ctx, "garbage!")
	priv, _ := store.Get(ctx, PrivateKeyService, KeyAccount)
	pub, _ := store.Get(ctx, PublicKeyService, KeyAccount)

	logs := lg.all()
	if !strings.Contains(logs, "encrypt a text") || !strings.Contains(logs, "decrypt a text") {
		t.Fatalf("expected process logs, got %q", logs)
	}
	body := func(pem string) string { return strings.Split(pem, "\n")[1] }
	for _, bad := range []string{secret, ct, "BEGIN", body(priv), body(pub), "garbage!"} {
		if strings.Contains(logs, bad) {
			t.Fatalf("log leaks %.20q", bad)
		}
	}
	if !strings.Contains(logs, ErrInvalidCiphertext.Error()) {
		t.Fatal("decryption failure not logged")
	}
}

func TestManager_NilLogger(t *testing.T) {
	m := NewManager(newMemStore(), nil, WithKeyBits(1024))
	if _, err := m.Encrypt(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
}

// wrappingStore returns ErrKeyNotFound wrapped with detail, as a careless
// keychain adapter might.
type wrappingStore struct{ KeyStore }

func (wrappingStore) Get(context.Context, string, string) (string, error) {
	return "", fmt.Errorf("%w: secret-detail at /home/u/.keys", ErrKeyNotFound)
}

func TestManager_WrappedNotFound_ReturnedBare(t *testing.T) {
	m, lg := newTestManager(t, wrappingStore{newMemStore()})
	_, err := m.Decrypt(context.Background(), "AAAA")
	if err != ErrKeyNotFound { //nolint:errorlint // the bare sentinel is the point
		t.Fatalf("err = %#v, want the bare sentinel", err)
	}
	if strings.Contains(lg.all(), "secret-detail") {
		t.Fatal("store detail leaked into the log")
	}
}

func seedPair(t *testing.T, store KeyStore, pub, priv string) {
	t.Helper()
	ctx := context.Background()
	if pub != "" {
		if err := store.Set(ctx, PublicKeyService, KeyAccount, pub); err != nil {
			t.Fatal(err)
		}
	}
	if priv != "" {
		if err := store.Set(ctx, PrivateKeyService, KeyAccount, priv); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManager_PublicPresent_PrivateMissing_FailsWithoutRegenerating(t *testing.T) {
	k, _, _ := testPairs(t)
	store := newMemStore()
	seedPair(t, store, k.pubPKCS1, "")
	m, _ := newTestManager(t, store)
	ctx := context.Background()

	if _, err := m.PublicKey(ctx); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("PublicKey err = %v, want ErrKeyNotFound", err)
	}
	if ct, err := m.Encrypt(ctx, "x"); !errors.Is(err, ErrKeyNotFound) || ct != "" {
		t.Fatalf("Encrypt = %q, %v; want ErrKeyNotFound", ct, err)
	}
	if _, err := store.Get(ctx, PrivateKeyService, KeyAccount); !errors.Is(err, ErrKeyNotFound) {
		t.Fatal("a private key was generated over the orphaned public key")
	}
	if got, _ := store.Get(ctx, PublicKeyService, KeyAccount); got != k.pubPKCS1 {
		t.Fatal("the stored public key was replaced")
	}
}

func TestManager_MismatchedPair_FailsClosedAndChangesNothing(t *testing.T) {
	k, _, alt := testPairs(t)
	store := newMemStore()
	seedPair(t, store, k.pubPKCS1, alt.privPKCS1)
	m, _ := newTestManager(t, store)
	ctx := context.Background()

	if _, err := m.PublicKey(ctx); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("PublicKey err = %v, want ErrInvalidKey", err)
	}
	if ct, err := m.Encrypt(ctx, "x"); !errors.Is(err, ErrInvalidKey) || ct != "" {
		t.Fatalf("Encrypt = %q, %v; want ErrInvalidKey", ct, err)
	}
	pub, _ := store.Get(ctx, PublicKeyService, KeyAccount)
	priv, _ := store.Get(ctx, PrivateKeyService, KeyAccount)
	if pub != k.pubPKCS1 || priv != alt.privPKCS1 {
		t.Fatal("a mismatched pair was rewritten")
	}
}

func TestManager_PublicPresent_PrivateCorrupt_FailsClosedAndKeepsPrivate(t *testing.T) {
	k, _, _ := testPairs(t)
	store := newMemStore()
	seedPair(t, store, k.pubPKCS1, "not a key")
	m, _ := newTestManager(t, store)
	ctx := context.Background()

	if _, err := m.Encrypt(ctx, "x"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("Encrypt err = %v, want ErrInvalidKey", err)
	}
	if got, _ := store.Get(ctx, PrivateKeyService, KeyAccount); got != "not a key" {
		t.Fatal("the unreadable private key was overwritten")
	}
}

func TestManager_PublicPresent_PrivateStoreDown_ReportsKeyStore(t *testing.T) {
	k, _, _ := testPairs(t)
	mem := newMemStore()
	seedPair(t, mem, k.pubPKCS1, k.privPKCS1)
	store := &failingStore{KeyStore: mem, failGet: map[string]bool{PrivateKeyService: true}}
	m, lg := newTestManager(t, store)
	_, err := m.Encrypt(context.Background(), "x")
	if !errors.Is(err, ErrKeyStore) {
		t.Fatalf("err = %v, want ErrKeyStore", err)
	}
	if strings.Contains(lg.all(), "secret-detail") {
		t.Fatal("store detail leaked into the log")
	}
	// A transient failure is not remembered as verified.
	store.failGet = nil
	if _, err := m.Encrypt(context.Background(), "x"); err != nil {
		t.Fatalf("after recovery: %v", err)
	}
}

func TestManager_CorruptPublic_RepairedFromPrivate(t *testing.T) {
	k, _, _ := testPairs(t)
	for name, bad := range map[string]string{"junk": "junk", "empty": "", "wrong type": k.privPKCS1} {
		t.Run(name, func(t *testing.T) {
			store := newMemStore()
			seedPair(t, store, "x", k.privPKCS1)
			if bad != "x" {
				_ = store.Set(context.Background(), PublicKeyService, KeyAccount, bad)
			}
			m, _ := newTestManager(t, store)
			ctx := context.Background()

			pub, err := m.PublicKey(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if pub != k.pubPKCS1 {
				t.Fatal("repaired public key is not the one derived from the private key")
			}
			if got, _ := store.Get(ctx, PublicKeyService, KeyAccount); got != k.pubPKCS1 {
				t.Fatal("repaired public key not stored")
			}
			if got, _ := store.Get(ctx, PrivateKeyService, KeyAccount); got != k.privPKCS1 {
				t.Fatal("repair touched the private key")
			}
			ct, err := m.Encrypt(ctx, "after repair")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := m.Decrypt(ctx, ct); err != nil || got != "after repair" {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestManager_CorruptPublic_PrivateCorrupt_NothingWritten(t *testing.T) {
	store := newCountingStore(newMemStore())
	seedPair(t, store, "junk", "also junk")
	sets := store.sets[PublicKeyService] + store.sets[PrivateKeyService]
	m, _ := newTestManager(t, store)
	if _, err := m.PublicKey(context.Background()); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("err = %v, want ErrInvalidKey", err)
	}
	if got := store.sets[PublicKeyService] + store.sets[PrivateKeyService]; got != sets {
		t.Fatal("something was written")
	}
}

func TestManager_Verification_HappensOncePerManager(t *testing.T) {
	store := newCountingStore(newMemStore())
	m, _ := newTestManager(t, store)
	ctx := context.Background()

	// First run generates; that pair counts as verified.
	for i := 0; i < 3; i++ {
		if _, err := m.Encrypt(ctx, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if g := store.count(store.gets, PrivateKeyService); g != 1 {
		t.Fatalf("private reads after generation = %d, want 1 (the existence probe)", g)
	}

	// A fresh Manager over the existing pair reads the private entry once.
	before := store.count(store.gets, PrivateKeyService)
	m2 := NewManager(store, nil, WithKeyBits(1024))
	for i := 0; i < 5; i++ {
		if _, err := m2.Encrypt(ctx, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if g := store.count(store.gets, PrivateKeyService) - before; g != 1 {
		t.Fatalf("private reads for 5 encrypts = %d, want 1", g)
	}
	if s := store.count(store.sets, PrivateKeyService); s != 1 {
		t.Fatalf("private writes = %d, want 1", s)
	}
}

func TestManager_NoRegeneration_AnyPartialState(t *testing.T) {
	k, _, alt := testPairs(t)
	cases := []struct{ name, pub, priv string }{
		{"public only", k.pubPKCS1, ""},
		{"mismatch", k.pubPKCS1, alt.privPKCS1},
		{"private corrupt", k.pubPKCS1, "junk"},
		{"public corrupt, private corrupt", "junk", "junk"},
		{"public corrupt only", "junk", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newCountingStore(newMemStore())
			seedPair(t, store, tc.pub, tc.priv)
			wantPriv := store.sets[PrivateKeyService]
			wantPub := store.sets[PublicKeyService]
			m, _ := newTestManager(t, store)
			if _, err := m.Encrypt(context.Background(), "x"); err == nil {
				t.Fatal("expected an error")
			}
			if store.sets[PrivateKeyService] != wantPriv || store.sets[PublicKeyService] != wantPub {
				t.Fatal("the store was written to")
			}
		})
	}
}
