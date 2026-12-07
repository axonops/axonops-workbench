package cqlai

import (
	"context"
	"errors"
)

// Errors returned by Service. They carry no hosts, addresses, user names,
// paths, statements or credentials; the cause stays on the Go side.
var (
	// ErrInvalidRequest means a field is missing, malformed or over its cap.
	ErrInvalidRequest = errors.New("cqlai: invalid request")
	// ErrUnsupported means the request asks for something this service does
	// not do (Vault credentials).
	ErrUnsupported = errors.New("cqlai: unsupported option")
	// ErrTooMany means the cap on sessions is reached.
	ErrTooMany = errors.New("cqlai: too many sessions")
	// ErrNotFound means no session or cursor has that ID.
	ErrNotFound = errors.New("cqlai: unknown session or cursor")
	// ErrBusy means the session is running another call, or too many driver
	// calls are in flight.
	ErrBusy = errors.New("cqlai: busy")
	// ErrConnect means the node could not be reached or the session could not
	// be created.
	ErrConnect = errors.New("cqlai: cannot connect")
	// ErrAuth means the node refused the credentials.
	ErrAuth = errors.New("cqlai: authentication failed")
	// ErrTLS means the TLS settings or certificates could not be used or
	// verified.
	ErrTLS = errors.New("cqlai: TLS failure")
	// ErrCredentials means the saved credentials could not be read.
	ErrCredentials = errors.New("cqlai: credentials unavailable")
	// ErrTunnel means the SSH tunnel is unknown or not open.
	ErrTunnel = errors.New("cqlai: tunnel not available")
	// ErrGrant means a certificate grant is invalid, expired or unreadable.
	ErrGrant = errors.New("cqlai: invalid file grant")
	// ErrAmbientConfig means the connection has no complete credentials and
	// the environment or a cqlshrc file of the user holds some, which cqlai
	// would apply and send to the requested host.
	ErrAmbientConfig = errors.New("cqlai: ambient credentials present, give explicit ones")
	// ErrExecute means the request failed in a way that is not a statement
	// error (connection lost, driver failure).
	ErrExecute = errors.New("cqlai: request failed")
	// ErrResultTooLarge means a page is over the encoded size cap; ask for a
	// smaller page size.
	ErrResultTooLarge = errors.New("cqlai: result too large")
	// ErrTimeout means the call took longer than its timeout.
	ErrTimeout = errors.New("cqlai: timed out")
	// ErrCanceled means Cancel (or Close) aborted the call.
	ErrCanceled = errors.New("cqlai: canceled")
	// ErrNoTrace means the session has no trace to return.
	ErrNoTrace = errors.New("cqlai: no trace available")
	// ErrClosed means the Manager is shut down.
	ErrClosed = errors.New("cqlai: closed")
)

var sentinels = []error{
	ErrInvalidRequest, ErrUnsupported, ErrTooMany, ErrNotFound, ErrBusy, ErrConnect, ErrAuth,
	ErrTLS, ErrCredentials, ErrTunnel, ErrGrant, ErrAmbientConfig, ErrExecute,
	ErrResultTooLarge, ErrTimeout, ErrCanceled, ErrNoTrace, ErrClosed,
	ErrAINotConfigured, ErrAIUnavailable, ErrAIProvider, ErrAIAuth, ErrAIModel, ErrAIRateLimit, ErrAINetwork, ErrAIRequest,
}

// public keeps only this package's sentinels, so no library error text
// reaches the webview. A context error can wrap anything (a driver may join
// its own text to it), so it is never returned as it is: it becomes ErrCanceled
// or ErrTimeout.
func public(err error) error {
	if err == nil {
		return nil
	}
	// A provider failure keeps the provider's words, which carry no key.
	var f *AIFailure
	if errors.As(err, &f) {
		return f
	}
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return s
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		return ErrCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout
	}
	return ErrExecute
}

// StatementError is an error Cassandra answered a statement with, such as a
// syntax error or an unauthorized request. Message is the server's text.
type StatementError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error implements error.
func (e *StatementError) Error() string { return "cqlai: statement error" }

// causeError keeps a sentinel and a short reason from a fixed set, chosen by
// this package; the driver's own text is never carried.
type causeError struct {
	err   error
	cause string
}

func (e *causeError) Error() string { return e.err.Error() + ": " + e.cause }
func (e *causeError) Unwrap() error { return e.err }

// Cause returns the fixed reason a failure carries, or "".
func Cause(err error) string {
	var c *causeError
	if errors.As(err, &c) {
		return c.cause
	}
	return ""
}
