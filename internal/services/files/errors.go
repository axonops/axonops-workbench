package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// Errors returned by Service. They carry no paths, names or content.
var (
	// ErrInvalidPath means the relative path is empty, absolute, not
	// canonical, too long or deep, contains "..", a backslash or a control
	// character, or leaves its root through a symlink.
	ErrInvalidPath = errors.New("files: invalid path")
	// ErrUnknownRoot means no root has that name.
	ErrUnknownRoot = errors.New("files: unknown root")
	// ErrReadOnly means the root, or the operation on it, does not allow
	// changes.
	ErrReadOnly = errors.New("files: root is read-only")
	// ErrNotFound means the file or folder does not exist.
	ErrNotFound = errors.New("files: not found")
	// ErrExists means the target already exists and the operation does not
	// replace it, or a folder to be removed is not empty.
	ErrExists = errors.New("files: already exists")
	// ErrNotRegular means the target is not of the kind the operation needs,
	// or is a symlink or special file, which are never followed.
	ErrNotRegular = errors.New("files: not a regular file or folder")
	// ErrTooLarge means a file or a copy is over the size cap.
	ErrTooLarge = errors.New("files: too large")
	// ErrTooMany means a folder, tree or set of grants is over its count,
	// depth or entry cap.
	ErrTooMany = errors.New("files: too many entries")
	// ErrGrant means the token is unknown, already used, expired, or issued
	// for another kind of operation. The cases are not told apart.
	ErrGrant = errors.New("files: invalid or expired grant")
	// ErrBusy means a dialog is already open.
	ErrBusy = errors.New("files: a dialog is already open")
	// ErrDialog means no dialog could be shown or its result is unusable.
	ErrDialog = errors.New("files: dialog unavailable")
	// ErrIO means the filesystem failed in a way the webview needs no detail
	// about. The detail stays on the Go side.
	ErrIO = errors.New("files: i/o error")
)

// public maps any error to a bare sentinel so no path or OS text reaches the
// webview.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return s
		}
	}
	return ErrIO
}

var sentinels = []error{
	ErrInvalidPath, ErrUnknownRoot, ErrReadOnly, ErrNotFound, ErrExists, ErrNotRegular,
	ErrTooLarge, ErrTooMany, ErrGrant, ErrBusy, ErrDialog,
}

// mapFS turns an OS error into a sentinel, keeping the errno (never a path)
// for the Go side.
func mapFS(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return err
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	case strings.Contains(err.Error(), "path escapes from parent"):
		return ErrInvalidPath
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR):
		return ErrNotRegular
	}
	return fmt.Errorf("%w: %w", ErrIO, bare(err))
}

// bare drops the path that *PathError and *LinkError carry, keeping the errno.
func bare(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}
