package sshtunnel

import (
	"context"
	"errors"
)

// Errors returned by Service. They carry no hosts, addresses, user names,
// paths or key material; the cause stays on the Go side.
var (
	// ErrInvalidRequest means a field of the request is missing, malformed or
	// over its cap, or no credential was given.
	ErrInvalidRequest = errors.New("sshtunnel: invalid request")
	// ErrTooMany means the cap on tunnels is reached.
	ErrTooMany = errors.New("sshtunnel: too many tunnels")
	// ErrNotFound means no tunnel has that ID.
	ErrNotFound = errors.New("sshtunnel: unknown tunnel")
	// ErrConnect means the SSH server could not be reached.
	ErrConnect = errors.New("sshtunnel: cannot connect to the SSH server")
	// ErrHandshake means the SSH handshake failed before authentication.
	ErrHandshake = errors.New("sshtunnel: SSH handshake failed")
	// ErrAuth means the server refused the credentials.
	ErrAuth = errors.New("sshtunnel: authentication failed")
	// ErrHostKeyChanged means the server's host key differs from the one
	// stored on first use. A key is stored only after a connection to the
	// server authenticated, so a server that is legitimately re-keyed is
	// recovered by removing that host's line from the ssh_known_hosts file in
	// the app config folder; the next successful connection pins the new key.
	ErrHostKeyChanged = errors.New("sshtunnel: host key changed")
	// ErrHostKeyStore means the host key store failed, so the server could
	// not be checked.
	ErrHostKeyStore = errors.New("sshtunnel: host key store unavailable")
	// ErrKey means the private key could not be used: it is not a key, or
	// the passphrase is missing or wrong.
	ErrKey = errors.New("sshtunnel: invalid private key or passphrase")
	// ErrGrant means the key file grant is invalid, expired, unreadable or
	// too large.
	ErrGrant = errors.New("sshtunnel: invalid key grant")
	// ErrForward means the SSH server could not open a connection to the
	// destination (for Cassandra: it is not up, or not reachable from the SSH
	// host).
	ErrForward = errors.New("sshtunnel: cannot reach the destination through the tunnel")
	// ErrTimeout means readyTimeout or forwardTimeout expired.
	ErrTimeout = errors.New("sshtunnel: timed out")
	// ErrListen means the local listener could not be created.
	ErrListen = errors.New("sshtunnel: cannot listen locally")
	// ErrClosed means the Manager is shut down.
	ErrClosed = errors.New("sshtunnel: closed")
	// ErrTerminated means the creation was ended on its owner's request (see
	// Manager.Terminate) before the tunnel was ready, or the request was made
	// after its owner had asked for it to be ended.
	ErrTerminated = errors.New("sshtunnel: terminated")
)

var sentinels = []error{
	ErrInvalidRequest, ErrTooMany, ErrNotFound, ErrConnect, ErrHandshake, ErrAuth,
	ErrHostKeyChanged, ErrHostKeyStore, ErrKey, ErrGrant, ErrForward, ErrTimeout,
	ErrListen, ErrClosed, ErrTerminated,
}

// public keeps only this package's sentinels and context errors, so no
// library error text (which can name hosts and users) reaches the webview.
func public(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return s
		}
	}
	return ErrConnect
}
