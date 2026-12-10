package crypto

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func TestLooksEncrypted(t *testing.T) {
	m := NewManager(newMemStore(), nil)
	ct, err := m.Encrypt(context.Background(), "a value")
	if err != nil {
		t.Fatal(err)
	}
	long, err := m.Encrypt(context.Background(), strings.Repeat("k", 1000))
	if err != nil {
		t.Fatal(err)
	}
	odd, err := NewManager(newMemStore(), nil, WithKeyBits(1536)).Encrypt(context.Background(), "a value")
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"one block": ct, "several blocks": long, "1536-bit key": odd} {
		if !LooksEncrypted(s) {
			t.Errorf("%s is not recognised", name)
		}
	}
	short := base64.StdEncoding.EncodeToString(make([]byte, 100))
	for name, s := range map[string]string{
		"empty": "", "text": "hunter2", "sentence": "correct horse battery staple",
		"short base64": short, "unpadded": strings.TrimRight(ct, "="),
		"line breaks": ct[:60] + "\n" + ct[60:], "padding junk": ct + "=",
		"too long": strings.Repeat("A", MaxCiphertextChars+4),
	} {
		if LooksEncrypted(s) {
			t.Errorf("%s is taken for a ciphertext", name)
		}
	}
}
