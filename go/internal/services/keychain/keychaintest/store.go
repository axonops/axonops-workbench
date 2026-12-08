// Package keychaintest holds a test double for the keychain facade. It is for
// tests only: nothing here may back a service in a real build.
package keychaintest

import (
	"context"
	"sync"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
)

// Call is one operation seen by a Store.
type Call struct {
	Op, Service, Account string
}

// Store is an in-memory crypto.KeyStore that records every call and can be
// told to fail. No real keychain is touched.
type Store struct {
	mu      sync.Mutex
	entries map[[2]string]string
	calls   []Call
	err     error
}

var _ crypto.KeyStore = (*Store)(nil)

// New returns an empty Store.
func New() *Store { return &Store{entries: make(map[[2]string]string)} }

// FailWith makes every following operation return err (nil to stop).
func (s *Store) FailWith(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// Seed stores a value without recording a call.
func (s *Store) Seed(service, account, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[[2]string{service, account}] = value
}

// Calls returns the operations seen so far.
func (s *Store) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Store) begin(ctx context.Context, op, service, account string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.calls = append(s.calls, Call{op, service, account})
	return s.err
}

// Get implements crypto.KeyStore.
func (s *Store) Get(ctx context.Context, service, account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.begin(ctx, "get", service, account); err != nil {
		return "", err
	}
	v, ok := s.entries[[2]string{service, account}]
	if !ok {
		return "", crypto.ErrKeyNotFound
	}
	return v, nil
}

// Set implements crypto.KeyStore.
func (s *Store) Set(ctx context.Context, service, account, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.begin(ctx, "set", service, account); err != nil {
		return err
	}
	s.entries[[2]string{service, account}] = value
	return nil
}

// Delete implements crypto.KeyStore.
func (s *Store) Delete(ctx context.Context, service, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.begin(ctx, "delete", service, account); err != nil {
		return err
	}
	delete(s.entries, [2]string{service, account})
	return nil
}
