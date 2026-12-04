//go:build probe

package main

import (
	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain/keychaintest"
)

// newKeyStore is an in-memory store: the probe runs on a display with no
// secret service, and must not touch a real keychain. Only a -tags probe
// binary has this.
func newKeyStore() crypto.KeyStore { return keychaintest.New() }
