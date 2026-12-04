// Package machineid gives the webview a stable identifier for this machine
// that is safe to show and to put in a file name. The renderer used the
// node-machine-id package, which returned the operating system's own machine
// ID; here only a keyed hash of it leaves Go, so the raw ID (which other
// software uses as an identity) is never given to a page.
package machineid

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
)

// ErrUnavailable means the machine has no readable ID. It carries nothing.
var ErrUnavailable = errors.New("machineid: unavailable")

// idLength is how many hex characters of the hash are returned: 128 bits.
const idLength = 32

// hashKey separates this application's IDs from any other use of the raw ID.
var hashKey = []byte("axonops-workbench/machine-id/v1")

// Source reads the raw machine ID. It must not log or return it anywhere but
// to its caller.
type Source func() (string, error)

// Service is the only type of this package meant to be bound to the webview.
// Its one method takes no argument.
type Service struct {
	source Source

	once sync.Once
	id   string
	err  error
}

// NewService returns a service over the operating system's machine ID.
func NewService() *Service { return &Service{source: platformSource} }

// NewServiceFrom returns a service over a given source, for tests.
func NewServiceFrom(src Source) *Service { return &Service{source: src} }

// ID returns the hashed machine ID: 32 lower-case hex characters, the same on
// every call and every run on this machine.
func (s *Service) ID(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.once.Do(func() { s.id, s.err = derive(s.source) })
	return s.id, s.err
}

func derive(src Source) (string, error) {
	if src == nil {
		return "", ErrUnavailable
	}
	raw, err := src()
	raw = strings.ToLower(strings.TrimSpace(raw))
	if err != nil || raw == "" {
		return "", ErrUnavailable
	}
	m := hmac.New(sha256.New, hashKey)
	m.Write([]byte(raw))
	return hex.EncodeToString(m.Sum(nil))[:idLength], nil
}
