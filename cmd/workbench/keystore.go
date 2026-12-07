//go:build !probe

package main

import (
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
)

// newKeyStore is the OS keychain.
func newKeyStore() crypto.KeyStore { return keychain.NewStore() }
