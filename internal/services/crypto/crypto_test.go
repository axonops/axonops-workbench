package crypto

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestEncryptDecryptText_RoundTrip(t *testing.T) {
	k2048, k1024, _ := testPairs(t)
	ctx := context.Background()

	for _, kc := range []struct {
		name string
		keys testKeys
		bits int
	}{{"2048", k2048, 2048}, {"1024", k1024, 1024}} {
		maxMsg := kc.bits/8 - 42
		cases := []struct {
			name       string
			text       string
			wantBlocks int
		}{
			{"empty", "", 1},
			{"one byte", "a", 1},
			{"utf8", "pässwörd-€-日本語-🔑", 1},
			{"exactly max", strings.Repeat("x", maxMsg), 1},
			{"max plus one", strings.Repeat("y", maxMsg+1), 2},
			{"two full blocks", strings.Repeat("z", 2*maxMsg), 2},
			{"two blocks plus one", strings.Repeat("z", 2*maxMsg+1), 3},
			{"about 1k", strings.Repeat("k", 1000), (1000 + maxMsg - 1) / maxMsg},
			{"utf8 split across chunks", strings.Repeat("€", maxMsg), 3},
		}
		for _, tc := range cases {
			t.Run(kc.name+"/"+tc.name, func(t *testing.T) {
				for _, pub := range []string{kc.keys.pubPKCS1, kc.keys.pubSPKI} {
					ct, err := EncryptText(ctx, pub, tc.text)
					if err != nil {
						t.Fatal(err)
					}
					raw, err := base64.StdEncoding.DecodeString(ct)
					if err != nil {
						t.Fatalf("not standard base64: %v", err)
					}
					if got := len(raw) / (kc.bits / 8); got != tc.wantBlocks || len(raw)%(kc.bits/8) != 0 {
						t.Fatalf("blocks = %d (len %d), want %d", got, len(raw), tc.wantBlocks)
					}
					for _, priv := range []string{kc.keys.privPKCS1, kc.keys.privPKCS8} {
						got, err := DecryptText(ctx, priv, ct)
						if err != nil {
							t.Fatal(err)
						}
						if got != tc.text {
							t.Fatalf("round trip mismatch (len %d vs %d)", len(got), len(tc.text))
						}
					}
				}
			})
		}
	}
}

func TestEncryptText_NonDeterministic(t *testing.T) {
	k, _, _ := testPairs(t)
	a, _ := EncryptText(context.Background(), k.pubPKCS1, "same")
	b, _ := EncryptText(context.Background(), k.pubPKCS1, "same")
	if a == b {
		t.Fatal("OAEP output repeated; randomness missing")
	}
}

func TestEncryptText_Invalid(t *testing.T) {
	k, _, _ := testPairs(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		ctx  context.Context
		pub  string
		text string
		want error
	}{
		{"empty key", context.Background(), "", "x", ErrInvalidKey},
		{"garbage", context.Background(), "not a pem", "x", ErrInvalidKey},
		{"private key as public", context.Background(), k.privPKCS1, "x", ErrInvalidKey},
		{"wrong block type", context.Background(), strings.ReplaceAll(k.pubPKCS1, "RSA PUBLIC KEY", "CERTIFICATE"), "x", ErrInvalidKey},
		{"truncated body", context.Background(), k.pubPKCS1[:len(k.pubPKCS1)/2], "x", ErrInvalidKey},
		{"corrupt der", context.Background(), "-----BEGIN RSA PUBLIC KEY-----\nAAAA\n-----END RSA PUBLIC KEY-----\n", "x", ErrInvalidKey},
		{"key too small", context.Background(), tiny512PublicKey, "x", ErrInvalidKey},
		{"oversized plaintext", context.Background(), k.pubPKCS1, strings.Repeat("a", MaxPlaintextBytes+1), ErrTooLarge},
		{"cancelled", cancelled, k.pubPKCS1, "x", context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := EncryptText(tc.ctx, tc.pub, tc.text)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if out != "" {
				t.Fatal("a failed encryption must not return any text")
			}
		})
	}
}

func TestDecryptText_Invalid(t *testing.T) {
	k, k1024, alt := testPairs(t)
	ctx := context.Background()
	ct, err := EncryptText(ctx, k.pubPKCS1, "secret")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(ct)
	flipped := append([]byte(nil), raw...)
	flipped[len(flipped)/2] ^= 0x01
	allFF := strings.Repeat("\xff", len(raw)) // value above the modulus
	ct1024, _ := EncryptText(ctx, k1024.pubPKCS1, "secret")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	cases := []struct {
		name string
		priv string
		ct   string
		want error
	}{
		{"wrong key", alt.privPKCS1, ct, ErrInvalidCiphertext},
		{"key of other size", k.privPKCS1, ct1024, ErrInvalidCiphertext},
		{"truncated", k.privPKCS1, base64.StdEncoding.EncodeToString(raw[:len(raw)-1]), ErrInvalidCiphertext},
		{"truncated to half block", k.privPKCS1, base64.StdEncoding.EncodeToString(raw[:128]), ErrInvalidCiphertext},
		{"extra byte", k.privPKCS1, base64.StdEncoding.EncodeToString(append(append([]byte(nil), raw...), 0)), ErrInvalidCiphertext},
		{"bit flipped", k.privPKCS1, base64.StdEncoding.EncodeToString(flipped), ErrInvalidCiphertext},
		{"above modulus", k.privPKCS1, base64.StdEncoding.EncodeToString([]byte(allFF)), ErrInvalidCiphertext},
		{"not base64", k.privPKCS1, "!!!not-base64!!!", ErrInvalidCiphertext},
		{"plaintext passed as ciphertext", k.privPKCS1, "hunter2", ErrInvalidCiphertext},
		{"base64 of nothing", k.privPKCS1, "====", ErrInvalidCiphertext},
		{"bad private key", "garbage", ct, ErrInvalidKey},
		{"public key as private", k.pubPKCS1, ct, ErrInvalidKey},
		{"empty private key", "", ct, ErrInvalidKey},
		{"oversized ciphertext", k.privPKCS1, strings.Repeat("A", MaxCiphertextChars+1), ErrTooLarge},
		{"cancelled", k.privPKCS1, ct, context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := ctx
			if tc.name == "cancelled" {
				c = cancelled
			}
			out, err := DecryptText(c, tc.priv, tc.ct)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if out != "" {
				t.Fatal("a failed decryption must not return any text")
			}
		})
	}
}

func TestDecryptText_Empty(t *testing.T) {
	// The Electron decryptText returns an empty input untouched, before it
	// looks at the key.
	got, err := DecryptText(context.Background(), "garbage", "")
	if err != nil || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestDecryptText_LenientBase64(t *testing.T) {
	k, _, _ := testPairs(t)
	ctx := context.Background()
	ct, _ := EncryptText(ctx, k.pubPKCS1, "hello")
	wrapped := ct[:60] + "\r\n" + ct[60:]
	for name, in := range map[string]string{
		"unpadded":      strings.TrimRight(ct, "="),
		"line breaks":   wrapped,
		"trailing line": ct + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := DecryptText(ctx, k.privPKCS1, in)
			if err != nil || got != "hello" {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestDecryptText_InvalidUTF8Replaced(t *testing.T) {
	k, _, _ := testPairs(t)
	ctx := context.Background()
	ct, err := EncryptText(ctx, k.pubPKCS1, "a\xffb")
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecryptText(ctx, k.privPKCS1, ct)
	if err != nil || got != "a�b" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestParseKeys_NULBytesStripped(t *testing.T) {
	k, _, _ := testPairs(t)
	dirty := strings.ReplaceAll(k.privPKCS1, "\n", "\n\x00")
	if _, err := ParsePrivateKey(dirty + "\x00\x00"); err != nil {
		t.Fatalf("NULs from the keychain must be tolerated: %v", err)
	}
	if _, err := ParsePublicKey("\x00" + k.pubPKCS1 + "\x00"); err != nil {
		t.Fatal(err)
	}
}

func TestParseKeys_CRLF(t *testing.T) {
	k, _, _ := testPairs(t)
	if _, err := ParsePrivateKey(strings.ReplaceAll(k.privPKCS1, "\n", "\r\n")); err != nil {
		t.Fatal(err)
	}
}

func TestErrors_DoNotLeak(t *testing.T) {
	k, _, alt := testPairs(t)
	ctx := context.Background()
	const secret = "TOP-SECRET-PLAINTEXT"
	ct, _ := EncryptText(ctx, k.pubPKCS1, secret)
	_, e1 := DecryptText(ctx, alt.privPKCS1, ct)
	_, e2 := DecryptText(ctx, k.privPKCS1[:len(k.privPKCS1)/2], ct)
	_, e3 := EncryptText(ctx, "-----BEGIN RSA PUBLIC KEY-----\n"+secret+"\n", secret)
	for _, err := range []error{e1, e2, e3} {
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, bad := range []string{secret, "BEGIN", ct[:20]} {
			if strings.Contains(err.Error(), bad) {
				t.Fatalf("error %q leaks %q", err, bad)
			}
		}
	}
}

// A throwaway 512-bit public key; Go refuses to generate such keys.
const tiny512PublicKey = `-----BEGIN RSA PUBLIC KEY-----
MEgCQQDEdq+T8mBVV34zYgOf5zg7RkcDicLtN/izI9OWqZvRSK2VsvrTN35ZeSgO
zjc/AhSxalGowSpLq9AiI64E8T+3AgMBAAE=
-----END RSA PUBLIC KEY-----
`
