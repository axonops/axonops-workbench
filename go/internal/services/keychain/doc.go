// Package keychain is the OS keychain behind the crypto key store and the
// secrets the renderer keeps in it.
//
// Store implements crypto.KeyStore. Service is the narrow facade bound to the
// webview: it only reaches a closed list of slots (see Slot names) and never
// the RSA key pair, never lists entries, and never takes a service name.
//
// # Compatibility with the Electron app
//
// The Electron app reaches the keychain through two native modules that do
// not name entries alike, so the layout of an entry depends on its service:
//
//   - Entries written by keytar 7.9 (connection secrets, variables, flags):
//     macOS generic password (service, account); Windows credential with
//     target "service/account", UserName account, raw UTF-8 blob, persist
//     enterprise; Linux Secret Service item with attributes service and
//     account, label "service/account".
//   - The RSA key pair (written by @mhmdkrmabd/rsa-keys-generator-node 1.1.0,
//     services crypto.PublicKeyService and crypto.PrivateKeyService, account
//     "key"): macOS as above; Windows target is the bare service name, persist
//     local machine; Linux attributes service and username, label
//     "Password for 'key' on 'service'".
//
// go-keyring matches neither on Windows (target "service:user") and matches
// the key pair only on Linux, so Windows and Linux use the Secret Service
// and Credential Manager APIs directly with these layouts. macOS has the same
// names everywhere and uses go-keyring.
//
// Verified by reading the sources of keytar v7.9.0, the generator module and
// go-keyring v0.2.8: the names, attributes, labels and blob encodings above.
// Not verified on real systems (no Windows, macOS or desktop keyring in the
// development environment): reading keytar entries from Go and the reverse on
// each OS, libsecret finding items made here (they carry xdg:schema =
// org.freedesktop.Secret.Generic because libsecret adds it to every lookup),
// and the hex decoding of multi-line values on macOS.
//
// Known one-way gap: on macOS go-keyring stores values as
// "go-keyring-base64:<base64>", which the Electron app (keytar) would read
// back verbatim. Entries written by this package on macOS are therefore not
// readable by Electron; entries written by Electron are readable here.
//
// Values are stored as UTF-8. Reads accept what Electron's workaround code
// accepted: stray NUL bytes are dropped and a UTF-16LE blob (every second
// byte NUL) is decoded.
//
// Calls into the OS keychain cannot be interrupted: the context is checked
// before the call only.
package keychain
