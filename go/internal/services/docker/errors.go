package docker

import (
	"context"
	"errors"
)

// Errors returned by Service. They carry no paths, project names, command
// lines or command output; the cause stays on the Go side. Output of a
// command that ran and failed is returned in Result, not in an error.
var (
	// ErrInvalidRequest means a field of the request is missing, malformed or
	// over its cap.
	ErrInvalidRequest = errors.New("docker: invalid request")
	// ErrNotFound means the project is not saved or its folder is gone.
	ErrNotFound = errors.New("docker: unknown project")
	// ErrBusy means another operation runs on the project, or too many
	// operations run at once.
	ErrBusy = errors.New("docker: busy")
	// ErrRunning means the project has containers and cannot be deleted;
	// stop it first.
	ErrRunning = errors.New("docker: project is running")
	// ErrTooMany means the cap on saved projects is reached.
	ErrTooMany = errors.New("docker: too many projects")
	// ErrNotInstalled means the containers tool (docker or podman) was not
	// found.
	ErrNotInstalled = errors.New("docker: containers tool not found")
	// ErrRun means the containers tool could not be started.
	ErrRun = errors.New("docker: cannot run the containers tool")
	// ErrTimeout means the operation took longer than its limit and was
	// killed.
	ErrTimeout = errors.New("docker: timed out")
	// ErrStorage means the project folder or the project list could not be
	// read or written.
	ErrStorage = errors.New("docker: project storage unavailable")
	// ErrClosed means the Manager is shut down.
	ErrClosed = errors.New("docker: closed")
)

var sentinels = []error{
	ErrInvalidRequest, ErrNotFound, ErrBusy, ErrRunning, ErrTooMany, ErrNotInstalled,
	ErrRun, ErrTimeout, ErrStorage, ErrClosed,
}

// public keeps only this package's sentinels and context errors, so no
// library error text (which can name paths) reaches the webview.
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
	return ErrStorage
}
