package updater

import (
	"context"
	"errors"
)

// Errors returned by Service. They carry no host, URL, header, response text
// or version.
var (
	// ErrInvalidVersion means the current version is not a semantic version
	// (MAJOR.MINOR.PATCH with optional pre-release and build parts).
	ErrInvalidVersion = errors.New("updater: invalid version")
	// ErrRateLimited means a check was made too soon after the last one, or
	// the release service asked the client to slow down.
	ErrRateLimited = errors.New("updater: rate limited")
	// ErrUnavailable means the release service could not be reached or
	// answered with an error status.
	ErrUnavailable = errors.New("updater: unavailable")
	// ErrBadResponse means the answer is not a release this build accepts:
	// not JSON, or no valid version tag.
	ErrBadResponse = errors.New("updater: unexpected response")
	// ErrTooLarge means the answer is over the size cap. Nothing is used.
	ErrTooLarge = errors.New("updater: response too large")
	// ErrRedirect means the service redirected to another host, to another
	// scheme or too many times.
	ErrRedirect = errors.New("updater: redirect refused")
	// ErrCABundle means the CA bundle named by SSL_CERT_FILE or SSL_CERT_DIR
	// could not be used. No check is made until it is fixed and the app is
	// restarted.
	ErrCABundle = errors.New("updater: CA bundle unusable")
)

var sentinels = []error{ErrInvalidVersion, ErrRateLimited, ErrUnavailable, ErrBadResponse, ErrTooLarge, ErrRedirect, ErrCABundle}

// public keeps only this package's sentinels and context errors.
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
	return ErrUnavailable
}
