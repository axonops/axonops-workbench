package crypto

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
)

// cleanPEM drops NUL bytes. Keychain reads on Windows sometimes return them
// and the Electron code strips them before use.
func cleanPEM(s string) []byte {
	return bytes.ReplaceAll([]byte(s), []byte{0}, nil)
}

func checkSize(bits int) bool { return bits >= minKeyBits && bits <= maxKeyBits }

// ParsePublicKey reads a public key from PEM. PKCS#1 ("RSA PUBLIC KEY", what
// the key generator stores) and PKIX ("PUBLIC KEY", what node-rsa's 'public'
// format imports) are accepted.
func ParsePublicKey(pemText string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(cleanPEM(pemText))
	if block == nil {
		return nil, ErrInvalidKey
	}
	var pub *rsa.PublicKey
	switch block.Type {
	case "RSA PUBLIC KEY":
		k, err := x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return nil, ErrInvalidKey
		}
		pub = k
	case "PUBLIC KEY":
		k, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, ErrInvalidKey
		}
		rk, ok := k.(*rsa.PublicKey)
		if !ok {
			return nil, ErrInvalidKey
		}
		pub = rk
	default:
		return nil, ErrInvalidKey
	}
	if !checkSize(pub.N.BitLen()) {
		return nil, ErrInvalidKey
	}
	return pub, nil
}

// ParsePrivateKey reads a private key from PEM, PKCS#1 ("RSA PRIVATE KEY",
// what the key generator stores) or PKCS#8 ("PRIVATE KEY").
func ParsePrivateKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(cleanPEM(pemText))
	if block == nil {
		return nil, ErrInvalidKey
	}
	var priv *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, ErrInvalidKey
		}
		priv = k
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, ErrInvalidKey
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, ErrInvalidKey
		}
		priv = rk
	default:
		return nil, ErrInvalidKey
	}
	if !checkSize(priv.N.BitLen()) || priv.Validate() != nil {
		return nil, ErrInvalidKey
	}
	return priv, nil
}

func marshalPublic(pub *rsa.PublicKey) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(pub)}))
}

func marshalPrivate(priv *rsa.PrivateKey) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
}

// generatePair makes a key pair in the format the key generator stores: both
// keys as PKCS#1 PEM.
func generatePair(bits int) (pubPEM, privPEM string, err error) {
	if !checkSize(bits) || bits%8 != 0 {
		return "", "", ErrInvalidKey
	}
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return "", "", ErrInvalidKey
	}
	return marshalPublic(&priv.PublicKey), marshalPrivate(priv), nil
}
