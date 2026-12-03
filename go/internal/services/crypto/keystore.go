package crypto

import "context"

// KeyStore is where the key pair lives. The OS keychain implementation is
// keychain.Store; its shape (service, account, value) follows the keychain
// APIs. Implementations return ErrKeyNotFound for an absent entry,
// ErrValueTooLarge for a value the platform cannot hold, and must not put
// secrets in any other error. Delete of an absent entry is not an error.
type KeyStore interface {
	Get(ctx context.Context, service, account string) (string, error)
	Set(ctx context.Context, service, account, value string) error
	Delete(ctx context.Context, service, account string) error
}
