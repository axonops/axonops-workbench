package crypto

import "context"

// KeyStore is where the key pair lives. The OS keychain implementation
// arrives in a later slice; its shape (service, account, value) follows the
// keychain APIs. Implementations return ErrKeyNotFound for an absent entry and
// must not put secrets in any other error.
type KeyStore interface {
	Get(ctx context.Context, service, account string) (string, error)
	Set(ctx context.Context, service, account, value string) error
	Delete(ctx context.Context, service, account string) error
}
