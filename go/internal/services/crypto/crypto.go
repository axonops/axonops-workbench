// Package crypto holds the credential encryption of the workbench: RSA-OAEP
// text encryption, the key pair kept in the OS keychain, and the envelope the
// Electron background window wrote for metadata blobs.
//
// Wire format (must stay compatible with node-rsa 1.1.1 as used by
// renderer/js/background_processes.js):
//
//   - RSAES-OAEP, SHA-1, MGF1-SHA-1, empty label, key pair PKCS#1 PEM.
//   - Plaintext longer than k-42 bytes is split into n=ceil(len/(k-42)) equal
//     chunks of ceil(len/n) bytes; each chunk becomes one k-byte block and the
//     blocks are concatenated. The whole is standard padded base64.
//   - A blob is base64(gzip(base64(blocks))).
//
// Manager is for Go code. Service is the narrow facade bound to the webview:
// it exposes Encrypt and Decrypt only, never keys, PEM parameters or paths.
package crypto

import (
	"context"
	"errors"
)

// Sentinel errors. They never carry key material, plaintext, ciphertext or
// the text of the underlying library error.
var (
	// ErrInvalidKey means a key is not a usable RSA key (bad PEM, wrong type,
	// size outside the supported range).
	ErrInvalidKey = errors.New("crypto: invalid key")
	// ErrKeyNotFound means the key store holds no key for the operation.
	ErrKeyNotFound = errors.New("crypto: key not found")
	// ErrKeyStore means the key store failed for a reason other than absence.
	ErrKeyStore = errors.New("crypto: key store unavailable")
	// ErrValueTooLarge means the key store refused a value because it exceeds
	// what the platform keychain can hold (about 2.5 KB on Windows). Nothing
	// was stored or truncated.
	ErrValueTooLarge = errors.New("crypto: value too large for the key store")
	// ErrTooLarge means the input exceeds MaxPlaintextBytes or MaxCiphertextChars.
	ErrTooLarge = errors.New("crypto: input too large")
	// ErrInvalidCiphertext covers every decryption failure (bad encoding,
	// wrong length, wrong key, corrupt padding) so the cause cannot be probed.
	ErrInvalidCiphertext = errors.New("crypto: invalid ciphertext")
)

const (
	// MaxPlaintextBytes bounds one Encrypt call. The Electron code had no
	// bound; every block costs one RSA operation.
	MaxPlaintextBytes = 256 << 10
	// MaxCiphertextChars bounds one Decrypt call, and the decompressed size of
	// a blob. It leaves room for MaxPlaintextBytes under a 1024-bit key.
	MaxCiphertextChars = 1 << 20

	minKeyBits     = 1024
	maxKeyBits     = 8192
	defaultKeyBits = 2048

	// Names of the keychain entries written by
	// @mhmdkrmabd/rsa-keys-generator-node: <service>PublicKey and
	// <service>PrivateKey under account "key". The Go and Electron apps share
	// one key pair, so these must not change.
	PublicKeyService  = "AxonOpsWorkbenchPublicKey"
	PrivateKeyService = "AxonOpsWorkbenchPrivateKey"
	KeyAccount        = "key"
)

// Logger receives the process/error messages the Electron implementation
// wrote through addLog. It is optional. Messages are fixed strings.
type Logger interface {
	AddLog(ctx context.Context, logType, message string) error
}
