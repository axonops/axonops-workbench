package transform

import (
	"context"
	"errors"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// Errors returned by Service. None carries content, a path or a token.
var (
	// ErrInvalidInput means an argument is malformed: bad hex, a bad file
	// type or metadata name, or an empty value.
	ErrInvalidInput = errors.New("transform: invalid input")
	// ErrTooLarge means an input or a result is over its cap. Nothing is
	// truncated.
	ErrTooLarge = errors.New("transform: input too large")
	// ErrNotFound means the grant's file or the metadata blob does not exist.
	ErrNotFound = errors.New("transform: not found")
	// ErrGrant means a file grant is unknown, used, expired or of the wrong kind.
	ErrGrant = errors.New("transform: invalid grant")
	// ErrCrypto means the metadata could not be encrypted or decrypted.
	ErrCrypto = errors.New("transform: cryptography failed")
	// ErrIO means the file could not be read or written.
	ErrIO = errors.New("transform: i/o error")
	// ErrUnavailable means a dependency of the call was not given to the Manager.
	ErrUnavailable = errors.New("transform: unavailable")
	// ErrTimeout means the call ran past its time limit.
	ErrTimeout = errors.New("transform: timed out")
	// ErrClosed means the Manager is shut down.
	ErrClosed = errors.New("transform: closed")
)

var sentinels = []error{
	ErrInvalidInput, ErrTooLarge, ErrNotFound, ErrGrant, ErrCrypto,
	ErrIO, ErrUnavailable, ErrTimeout, ErrClosed,
}

// public keeps this package's sentinels and the context errors, and maps what
// the files and crypto packages report onto them.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return s
		}
	}
	switch {
	case errors.Is(err, files.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, files.ErrGrant):
		return ErrGrant
	case errors.Is(err, files.ErrTooLarge), errors.Is(err, crypto.ErrTooLarge):
		return ErrTooLarge
	case errors.Is(err, files.ErrInvalidPath):
		return ErrInvalidInput
	case errors.Is(err, crypto.ErrInvalidCiphertext), errors.Is(err, crypto.ErrInvalidKey),
		errors.Is(err, crypto.ErrKeyNotFound), errors.Is(err, crypto.ErrKeyStore),
		errors.Is(err, crypto.ErrValueTooLarge):
		return ErrCrypto
	}
	return ErrIO
}
