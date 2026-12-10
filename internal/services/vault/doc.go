// Package vault reads the username and password of a connection from a Vault
// or OpenBao server, and ends the lease behind them when the session is done.
//
// It is the Go side of what cqlai-node did with a connection's Vault settings
// (vaultPath, vaultAddr, vaultNamespace, vaultCaCert, vaultToken): one GET of
// the secret path with the token in X-Vault-Token, the username and password
// taken from the answer, and a revoke of the lease when the session closes or
// the app exits. The path is read as it is, so both a database secrets engine
// (database/creds/role, which hands out a lease) and a key-value secret (KV
// version 1, or version 2 with its extra data level) work. The only
// authentication is the token itself: AppRole, LDAP and the other login
// methods are not part of this package.
//
// The address is https, or http for the machine itself (a development
// server). The server's certificate is checked against the system roots or,
// when the connection has one, the CA certificate it was saved with. A redirect
// is never followed, since it would carry the token to wherever it points; an
// answer is read up to 1 MiB; the call is bounded in time.
//
// The token, the password and every lease print and encode as a fixed text,
// and the errors of this package are fixed sentinels: none carries an
// address, a path, a token or any part of an answer.
package vault
