// Package cryptotest holds test doubles for the crypto package. It is for
// tests only: nothing here may back a service in a real build.
package cryptotest

import (
	"context"
	"sync"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
)

// MemoryKeyStore is an in-process crypto.KeyStore. Nothing survives the
// process.
type MemoryKeyStore struct {
	mu      sync.Mutex
	entries map[[2]string]string
}

var _ crypto.KeyStore = (*MemoryKeyStore)(nil)

// NewMemoryKeyStore returns an empty store.
func NewMemoryKeyStore() *MemoryKeyStore {
	return &MemoryKeyStore{entries: make(map[[2]string]string)}
}

// Get implements crypto.KeyStore.
func (m *MemoryKeyStore) Get(ctx context.Context, service, account string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.entries[[2]string{service, account}]
	if !ok {
		return "", crypto.ErrKeyNotFound
	}
	return v, nil
}

// Set implements crypto.KeyStore.
func (m *MemoryKeyStore) Set(ctx context.Context, service, account, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[[2]string{service, account}] = value
	return nil
}

// Delete implements crypto.KeyStore. Deleting an absent entry is not an error.
func (m *MemoryKeyStore) Delete(ctx context.Context, service, account string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, [2]string{service, account})
	return nil
}
