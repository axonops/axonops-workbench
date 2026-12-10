package ipc

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ErrCredentialsInvalid means the typed credentials of a request are
// malformed. It wraps ErrBadPayload and carries no content.
var ErrCredentialsInvalid = fmt.Errorf("%w: invalid credentials", ErrBadPayload)

// maxTypedSecret is the longest accepted typed value, in bytes.
const maxTypedSecret = 2048

// typedCredentials are the secrets a person types in the prompt shown when a
// connection that was saved without its credentials is tested or connected
// (the card has data-credentials-auth or data-credentials-ssh). They travel in
// the payload of that one call, stand in for the stored secrets, and are
// forgotten with the call: nothing here stores, logs or answers with them. A
// value is used only when it is not empty, so a prompt for one section leaves
// the other section to the stored secrets.
//
// The type prints as a fixed text under every fmt verb and encodes as one, so
// a stray log line or an error built from a payload cannot carry a secret.
type typedCredentials struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	SSHUsername   string `json:"sshUsername"`
	SSHPassword   string `json:"sshPassword"`
	SSHPassphrase string `json:"sshPassphrase"`
	// VaultToken is the Vault or OpenBao token of a connection whose
	// credentials come from there.
	VaultToken string `json:"vaultToken"`
}

const redactedCredentials = "typedCredentials{redacted}"

func (typedCredentials) String() string               { return redactedCredentials }
func (typedCredentials) GoString() string             { return redactedCredentials }
func (typedCredentials) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }
func (typedCredentials) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

// check is nil for an absent set and for one whose values are text of
// reasonable size without control characters.
func (c *typedCredentials) check() error {
	if c == nil {
		return nil
	}
	for _, v := range []string{c.Username, c.Password, c.SSHUsername, c.SSHPassword, c.SSHPassphrase, c.VaultToken} {
		if len(v) > maxTypedSecret || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return ErrCredentialsInvalid
		}
	}
	return nil
}

// db returns the database username and password to use: the typed ones where
// given, the stored ones otherwise.
func (c *typedCredentials) db(user, pass string) (string, string) {
	if c == nil {
		return user, pass
	}
	return orStored(c.Username, user), orStored(c.Password, pass)
}

// vaultToken returns the Vault token to use: the typed one where given, the
// stored one otherwise.
func (c *typedCredentials) vaultToken(stored string) string {
	if c == nil {
		return stored
	}
	return orStored(c.VaultToken, stored)
}

// ssh returns the tunnel's username, password and key passphrase to use.
func (c *typedCredentials) ssh(user, pass, passphrase string) (string, string, string) {
	if c == nil {
		return user, pass, passphrase
	}
	return orStored(c.SSHUsername, user), orStored(c.SSHPassword, pass), orStored(c.SSHPassphrase, passphrase)
}

func orStored(typed, stored string) string {
	if typed != "" {
		return typed
	}
	return stored
}
