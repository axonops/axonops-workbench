package vault

import "errors"

// Errors returned by this package. None carries an address, a secret path, a
// token or any part of a response; the cause stays on the Go side.
var (
	// ErrInvalidRequest means a setting is missing, malformed, over its cap,
	// or the address is neither https nor the local machine.
	ErrInvalidRequest = errors.New("vault: invalid settings")
	// ErrNoToken means there is no token to read the secret with.
	ErrNoToken = errors.New("vault: no token")
	// ErrCA means the CA certificate is not a usable PEM certificate.
	ErrCA = errors.New("vault: CA certificate not usable")
	// ErrUnreachable means the server could not be reached.
	ErrUnreachable = errors.New("vault: server not reachable")
	// ErrTLS means the server's certificate was not accepted.
	ErrTLS = errors.New("vault: server certificate not accepted")
	// ErrTimeout means the server did not answer in time.
	ErrTimeout = errors.New("vault: timed out")
	// ErrDenied means the server refused the token for this path.
	ErrDenied = errors.New("vault: permission denied")
	// ErrNotFound means the server has no secret at the path.
	ErrNotFound = errors.New("vault: no such path")
	// ErrRedirect means the server answered with a redirect, which is not
	// followed.
	ErrRedirect = errors.New("vault: redirect refused")
	// ErrResponse means the answer was not usable: another status, not JSON,
	// over the size cap, or without a username and a password.
	ErrResponse = errors.New("vault: unusable response")
)
