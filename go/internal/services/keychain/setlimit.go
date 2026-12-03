package keychain

import (
	"encoding/base64"
	"strings"
)

// This file is untagged so the length arithmetic is testable on every OS. Only
// the macOS backend uses it.
//
// go-keyring v0.2.8 starts a `security -i` child before it checks the length
// of the command it will write, and returns ErrSetDataTooBig without closing
// stdin or waiting, which leaks the child. The macOS backend therefore refuses
// an oversized value itself, before calling go-keyring.

const (
	// keyringMaxCommand is go-keyring's cap on the command line it writes.
	keyringMaxCommand = 4096
	// keyringMargin is kept free below the cap so a small difference in
	// go-keyring's formula never lets an oversized command through.
	keyringMargin = 16
	// keyringBase64Prefix is the prefix go-keyring puts before the base64 value.
	keyringBase64Prefix = "go-keyring-base64:"
)

// shellQuotedLen is the length of go-keyring's shellescape.Quote(s): an empty
// string becomes ”, a string with any byte outside [A-Za-z0-9_@%+=:,./-] is
// wrapped in single quotes with each ' written as '"'"'.
func shellQuotedLen(s string) int {
	if s == "" {
		return 2
	}
	quote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_@%+=:,./-", c) >= 0) {
			quote = true
			break
		}
	}
	if !quote {
		return len(s)
	}
	return len(s) + 2 + 4*strings.Count(s, "'")
}

// keyringSetCommandLen is the length of the command go-keyring v0.2.8 builds
// for Set:
//
//	add-generic-password -U -s <service> -a <account> -w <password>\n
//
// where password is "go-keyring-base64:" plus the standard base64 of value.
// That text only holds characters that need no quoting.
func keyringSetCommandLen(service, account, value string) int {
	pw := len(keyringBase64Prefix) + base64.StdEncoding.EncodedLen(len(value))
	return len("add-generic-password -U -s ") + shellQuotedLen(service) +
		len(" -a ") + shellQuotedLen(account) +
		len(" -w ") + pw + len("\n")
}

// keyringSetTooBig reports whether go-keyring would refuse the value, with a
// safety margin.
func keyringSetTooBig(service, account, value string) bool {
	return keyringSetCommandLen(service, account, value) > keyringMaxCommand-keyringMargin
}
