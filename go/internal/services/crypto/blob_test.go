package crypto

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestBlob_RoundTrip(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	ctx := context.Background()
	for name, text := range map[string]string{
		"empty":    "",
		"small":    `{"a":1}`,
		"metadata": `{"snippets":"` + strings.Repeat("x", 5000) + `"}`,
		"utf8":     "日本語-€",
	} {
		t.Run(name, func(t *testing.T) {
			blob, err := m.SealBlob(ctx, text)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := base64.StdEncoding.DecodeString(blob); err != nil {
				t.Fatal("blob is not base64")
			}
			got, err := m.OpenBlob(ctx, blob)
			if err != nil || got != text {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func gz(t *testing.T, data []byte) string {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write(data)
	_ = w.Close()
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestOpenBlob_Invalid(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	ctx := context.Background()
	good, err := m.SealBlob(ctx, "secret")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(good)

	cases := []struct {
		name string
		blob string
		want error
	}{
		{"empty", "", ErrInvalidCiphertext},
		{"not base64", "%%%", ErrInvalidCiphertext},
		{"not gzip", base64.StdEncoding.EncodeToString([]byte("hello")), ErrInvalidCiphertext},
		{"truncated gzip", base64.StdEncoding.EncodeToString(raw[:len(raw)/2]), ErrInvalidCiphertext},
		{"gzip of plaintext (legacy fallback)", gz(t, []byte("plain-secret")), ErrInvalidCiphertext},
		{"decompression bomb", gz(t, bytes.Repeat([]byte("A"), 8<<20)), ErrInvalidCiphertext},
		{"oversized input", strings.Repeat("A", MaxCiphertextChars+1), ErrTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := m.OpenBlob(ctx, tc.blob)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if out != "" {
				t.Fatal("failed open returned text")
			}
		})
	}
}

func TestBlob_Cancelled(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.SealBlob(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SealBlob: %v", err)
	}
	if _, err := m.OpenBlob(ctx, "AAAA"); !errors.Is(err, context.Canceled) {
		t.Fatalf("OpenBlob: %v", err)
	}
}
