package crypto

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
)

// SealBlob wraps text the way the Electron background window did before it
// wrote a metadata blob: base64(gzip(base64(rsa(text)))). Persisting the
// result is left to the caller; this package does no file I/O.
func (m *Manager) SealBlob(ctx context.Context, text string) (string, error) {
	enc, err := m.Encrypt(ctx, text)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", m.fail(ctx, ErrInvalidCiphertext)
	}
	if _, err := zw.Write([]byte(enc)); err != nil {
		return "", m.fail(ctx, ErrInvalidCiphertext)
	}
	if err := zw.Close(); err != nil {
		return "", m.fail(ctx, ErrInvalidCiphertext)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// OpenBlob reverses SealBlob and the Electron writer. The Electron reader
// returned the inner text unchanged when decryption failed; here that is
// ErrInvalidCiphertext.
func (m *Manager) OpenBlob(ctx context.Context, blob string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(blob) > MaxCiphertextChars {
		return "", m.fail(ctx, ErrTooLarge)
	}
	raw, err := decodeBase64(blob)
	if err != nil {
		return "", m.fail(ctx, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", m.fail(ctx, ErrInvalidCiphertext)
	}
	defer zr.Close()
	inner, err := io.ReadAll(io.LimitReader(zr, MaxCiphertextChars+1))
	if err != nil || len(inner) > MaxCiphertextChars {
		return "", m.fail(ctx, ErrInvalidCiphertext)
	}
	return m.Decrypt(ctx, string(inner))
}
