package credits

import (
	"context"
	"errors"
)

// Errors returned by Service. They carry no paths, SQL or driver text.
var (
	// ErrNotFound means the credits database file does not exist.
	ErrNotFound = errors.New("credits: database not found")
	// ErrUnavailable means the database could not be opened or read: it is
	// not a regular file, is corrupt, or no SQLite driver is linked.
	ErrUnavailable = errors.New("credits: database unavailable")
	// ErrBusy means the database stayed locked past the busy timeout.
	ErrBusy = errors.New("credits: database busy")
	// ErrTooLarge means a result is over the row or byte cap. Nothing is
	// truncated.
	ErrTooLarge = errors.New("credits: result too large")
	// ErrClosed means the Manager is shut down.
	ErrClosed = errors.New("credits: closed")
)

var sentinels = []error{ErrNotFound, ErrUnavailable, ErrBusy, ErrTooLarge, ErrClosed}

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

// SQLite primary result codes.
const (
	sqliteBusy   = 5
	sqliteLocked = 6
)

// classify maps a driver error to a sentinel. The driver's error type is not
// imported: modernc.org/sqlite errors have a Code() int method holding the
// SQLite result code, extended codes in the high bits.
func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	var c interface{ Code() int }
	if errors.As(err, &c) {
		switch c.Code() & 0xff {
		case sqliteBusy, sqliteLocked:
			return ErrBusy
		}
	}
	return ErrUnavailable
}
