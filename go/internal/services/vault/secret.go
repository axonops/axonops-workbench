package vault

import (
	"fmt"
	"log/slog"
)

const redacted = "[redacted]"

// Secret is text that must not reach a log, an error or the page: a token or
// a password. It prints and encodes as a fixed text under every verb; Reveal
// returns the value where it has to be used.
type Secret string

func (Secret) String() string               { return redacted }
func (Secret) GoString() string             { return "vault.Secret(" + redacted + ")" }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }

// Format keeps a verb such as %x or %q from showing the bytes.
func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// Reveal is the value.
func (s Secret) Reveal() string { return string(s) }

// Credentials are the username and password read from the server.
type Credentials struct {
	Username string
	Password Secret
}

func (Credentials) String() string   { return "vault.Credentials{" + redacted + "}" }
func (Credentials) GoString() string { return "vault.Credentials{" + redacted + "}" }

// Format keeps a verb such as %+v from showing the username.
func (Credentials) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte("vault.Credentials{" + redacted + "}"))
}

func (Credentials) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }
func (Credentials) MarshalText() ([]byte, error) { return []byte(redacted), nil }
func (Credentials) LogValue() slog.Value         { return slog.StringValue(redacted) }
