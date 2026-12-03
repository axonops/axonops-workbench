package crypto

import (
	"context"
	"errors"
)

// Service is the part of the crypto manager the webview may use. It is the
// only type of this package registered with Wails. Its exported method set is
// part of the security boundary (see TestService_BoundSurface): do not add
// methods that return keys, take PEM or paths, or create/clear keys, and do
// not embed Manager.
//
// Decrypt returns plaintext secrets to the renderer because the Electron
// renderer does the same today; the intended end state is that Go uses the
// secrets itself and the renderer never sees them.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// public keeps only sentinels and context errors, so nothing else reaches the
// renderer.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, ErrInvalidKey):
		return ErrInvalidKey
	case errors.Is(err, ErrKeyNotFound):
		return ErrKeyNotFound
	case errors.Is(err, ErrTooLarge):
		return ErrTooLarge
	case errors.Is(err, ErrValueTooLarge):
		return ErrValueTooLarge
	case errors.Is(err, ErrInvalidCiphertext):
		return ErrInvalidCiphertext
	default:
		return ErrKeyStore
	}
}

// Encrypt returns the base64 RSA-OAEP encryption of text under the app's key.
func (s *Service) Encrypt(ctx context.Context, text string) (string, error) {
	out, err := s.m.Encrypt(ctx, text)
	return out, public(err)
}

// Decrypt returns the plaintext of a ciphertext made by Encrypt or by the
// Electron app. An empty ciphertext returns an empty string.
func (s *Service) Decrypt(ctx context.Context, ciphertext string) (string, error) {
	out, err := s.m.Decrypt(ctx, ciphertext)
	return out, public(err)
}
