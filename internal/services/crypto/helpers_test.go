package crypto

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"sync"
	"testing"
)

type testKeys struct {
	pubPKCS1, pubSPKI, privPKCS1, privPKCS8 string
}

var (
	keysOnce sync.Once
	keys2048 testKeys
	keys1024 testKeys
	keysAlt  testKeys // a second 2048-bit pair, for wrong-key tests
)

func makeKeys(t testing.TB, bits int) testKeys {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	p8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return testKeys{
		pubPKCS1:  marshalPublic(&priv.PublicKey),
		pubSPKI:   string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spki})),
		privPKCS1: marshalPrivate(priv),
		privPKCS8: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8})),
	}
}

func testPairs(t testing.TB) (k2048, k1024, alt testKeys) {
	t.Helper()
	keysOnce.Do(func() {
		keys2048 = makeKeys(t, 2048)
		keys1024 = makeKeys(t, 1024)
		keysAlt = makeKeys(t, 2048)
	})
	return keys2048, keys1024, keysAlt
}

// recLogger records every message.
type recLogger struct {
	mu   sync.Mutex
	msgs []string
}

func (l *recLogger) AddLog(_ context.Context, typ, msg string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, typ+": "+msg)
	return nil
}

func (l *recLogger) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.msgs, "\n")
}

// failingStore wraps a store and fails selected operations with a message that
// must never surface.
type failingStore struct {
	KeyStore
	failGet, failSet map[string]bool // keyed by service
}

const leakyDetail = "keychain exploded: secret-detail-123"

func (f *failingStore) Get(ctx context.Context, service, account string) (string, error) {
	if f.failGet[service] {
		return "", errString(leakyDetail)
	}
	return f.KeyStore.Get(ctx, service, account)
}

func (f *failingStore) Set(ctx context.Context, service, account, value string) error {
	if f.failSet[service] {
		return errString(leakyDetail)
	}
	return f.KeyStore.Set(ctx, service, account, value)
}

type errString string

func (e errString) Error() string { return string(e) }

// memStore is the in-memory store for unit tests inside package crypto. It
// cannot come from cryptotest, which imports this package. The BDD suite uses
// cryptotest.MemoryKeyStore.
type memStore struct {
	mu      sync.Mutex
	entries map[[2]string]string
}

func newMemStore() *memStore { return &memStore{entries: make(map[[2]string]string)} }

func (s *memStore) Get(ctx context.Context, service, account string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.entries[[2]string{service, account}]
	if !ok {
		return "", ErrKeyNotFound
	}
	return v, nil
}

func (s *memStore) Set(ctx context.Context, service, account, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[[2]string{service, account}] = value
	return nil
}

func (s *memStore) Delete(ctx context.Context, service, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, [2]string{service, account})
	return nil
}

// countingStore counts calls per operation and service.
type countingStore struct {
	KeyStore
	mu   sync.Mutex
	gets map[string]int
	sets map[string]int
}

func newCountingStore(inner KeyStore) *countingStore {
	return &countingStore{KeyStore: inner, gets: map[string]int{}, sets: map[string]int{}}
}

func (c *countingStore) Get(ctx context.Context, service, account string) (string, error) {
	c.mu.Lock()
	c.gets[service]++
	c.mu.Unlock()
	return c.KeyStore.Get(ctx, service, account)
}

func (c *countingStore) Set(ctx context.Context, service, account, value string) error {
	c.mu.Lock()
	c.sets[service]++
	c.mu.Unlock()
	return c.KeyStore.Set(ctx, service, account, value)
}

func (c *countingStore) count(m map[string]int, service string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return m[service]
}
