// Package sshtunnel opens local port forwards through an SSH server, as the
// Electron renderer did with ssh2 and open-ssh-tunnel: connect and
// authenticate to the SSH host, check that the destination answers through it,
// then listen on 127.0.0.1 with an OS-assigned port and forward every
// connection to the destination. The cqlsh connection then points at
// 127.0.0.1:<port>.
//
// Manager does the work for Go code. Service is the only type meant to be
// bound to the webview: it exposes Open, Close, CloseAll and Status, and
// addresses a tunnel by an opaque ID.
//
// Secrets. The password, the key passphrase and the private key are call
// arguments of Open (the renderer decrypts saved ones, as before) and are
// never logged, stored or returned. A private key file is not read from a
// renderer-supplied path: the caller sends the key content, or a single-use
// grant token from a native file dialog that the files service redeems (see
// KeyReader). How a saved connection keeps a private key across restarts is
// the open question of issue 1116; until it is settled a saved key path
// cannot be used and the user picks the file again.
//
// Host keys. ssh2 was used without a host key verifier, so any server was
// trusted. This package pins instead: the first key a host:port shows is
// stored (trust on first use) and a different key later is refused with
// ErrHostKeyChanged. The key is stored only after the handshake and
// authentication succeed, so a server that was reached but refused the
// credentials is not pinned. The store is an interface; FileHostKeys keeps it
// in a 0600 file (ssh_known_hosts) in the app config folder.
//
// Recovery. When a server is legitimately re-keyed, ErrHostKeyChanged keeps
// firing until the user removes that host's line from ssh_known_hosts; the
// next successful connection pins the new key. No webview method forgets a
// key, on purpose. A line of that file that cannot be parsed is kept as it is
// and makes connections to the host it names fail with ErrHostKeyStore until
// it is fixed or removed by hand.
//
// Timeouts keep the meaning of the [sshtunnel] config section: readyTimeout
// bounds connect, handshake and authentication together, forwardTimeout
// bounds opening the channel to the destination, both in milliseconds with a
// 60000 fallback.
package sshtunnel
