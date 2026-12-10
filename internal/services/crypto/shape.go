package crypto

import "encoding/base64"

// minCiphertextBytes is the size of one block under the smallest key this
// package accepts (1024 bits).
const minCiphertextBytes = minKeyBits / 8

// LooksEncrypted reports whether s has the shape of what Encrypt returns, or
// what the Electron app stored: canonical padded base64 of at least one RSA
// block. It never uses a key, so it gives the same answer whichever key pair
// the app has at the moment, and whatever its size, and it cannot tell a
// ciphertext from an unrelated value of the same shape. A caller uses it to
// tell a value that was already encrypted from one that was stored as typed.
func LooksEncrypted(s string) bool {
	if s == "" || len(s) > MaxCiphertextChars {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) < minCiphertextBytes {
		return false
	}
	return base64.StdEncoding.EncodeToString(raw) == s
}
