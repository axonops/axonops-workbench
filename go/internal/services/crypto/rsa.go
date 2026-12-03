package crypto

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SHA-1 is the OAEP hash of the existing data; changing it breaks every stored secret
	"encoding/base64"
	"strings"
)

// oaepOverhead is 2*hLen+2 for SHA-1.
const oaepOverhead = 2*sha1.Size + 2

// EncryptText encrypts text for the holder of publicPEM. Unlike the Electron
// encryptText, a failure is an error and never hands the plaintext back.
func EncryptText(ctx context.Context, publicPEM, text string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(text) > MaxPlaintextBytes {
		return "", ErrTooLarge
	}
	pub, err := ParsePublicKey(publicPEM)
	if err != nil {
		return "", err
	}
	data := []byte(text)
	k := pub.Size()
	maxMsg := k - oaepOverhead

	// Same split as node-rsa, so output has the same shape as the old app's.
	count := (len(data) + maxMsg - 1) / maxMsg
	if count == 0 {
		count = 1
	}
	size := (len(data) + count - 1) / count

	out := make([]byte, 0, count*k)
	for i := 0; i < count; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		chunk := data
		if count > 1 {
			chunk = data[i*size : min((i+1)*size, len(data))]
		}
		block, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, pub, chunk, nil) //nolint:gosec // see import
		if err != nil {
			return "", ErrInvalidKey
		}
		out = append(out, block...)
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// DecryptText reverses EncryptText and the Electron encryptText. An empty
// input returns an empty string, as the Electron code does. Invalid UTF-8 in
// the plaintext is replaced with U+FFFD, like Buffer.toString('utf8') (the
// exact replacement count per bad run can differ).
func DecryptText(ctx context.Context, privatePEM, ciphertext string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ciphertext == "" {
		return "", nil
	}
	if len(ciphertext) > MaxCiphertextChars {
		return "", ErrTooLarge
	}
	priv, err := ParsePrivateKey(privatePEM)
	if err != nil {
		return "", err
	}
	raw, err := decodeBase64(ciphertext)
	if err != nil {
		return "", err
	}
	k := priv.Size()
	if len(raw) == 0 || len(raw)%k != 0 {
		return "", ErrInvalidCiphertext
	}
	plain := make([]byte, 0, len(raw))
	for off := 0; off < len(raw); off += k {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		part, err := rsa.DecryptOAEP(sha1.New(), nil, priv, raw[off:off+k], nil) //nolint:gosec // see import
		if err != nil {
			return "", ErrInvalidCiphertext
		}
		plain = append(plain, part...)
	}
	return strings.ToValidUTF8(string(plain), "�"), nil
}

// decodeBase64 accepts what Buffer.from(s, 'base64') produces in practice:
// padded or unpadded standard base64, with optional line breaks.
func decodeBase64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', ' ', '\t':
			return -1
		}
		return r
	}, s)
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(s)
		if err != nil {
			return nil, ErrInvalidCiphertext
		}
	}
	return raw, nil
}
