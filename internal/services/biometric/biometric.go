// Package biometric asks the person at the machine to confirm, with Touch ID
// or the account password, before the saved credentials of a connection are
// used.
//
// The check is off until the person turns it on in Settings, and it can only
// be turned on or off after a check passes, so the page cannot switch it off
// by itself. The switch is kept in the OS keychain under a service the page
// cannot reach (see the slots of internal/services/keychain).
//
// Only macOS has an authenticator so far (LocalAuthentication, through cgo).
// Elsewhere Available is false and the setting is hidden.
package biometric

import (
	"context"
	"errors"
	"sync"

	"github.com/axonops/axonops-workbench/internal/services/crypto"
)

// FlagService and FlagAccount name the keychain entry that holds the switch.
// It is not one of the keychain slots the webview can reach.
const (
	FlagService = "AxonOpsWorkbenchBiometricUnlock"
	FlagAccount = "enabled"
)

// Reason is the text the system prompt shows under the application's name
// when the switch is changed. Unlock names the node it unlocks for.
const Reason = "change whether saved credentials need Touch ID"

// unlockReason is the prompt text of Unlock, for a node when one is known.
func unlockReason(node string) string {
	const generic = "unlock the saved credentials of a connection"
	if node == "" || len(node) > 253 {
		return generic
	}
	for _, r := range node {
		if r < 0x20 || r == 0x7f || r > 0x7e {
			return generic
		}
	}
	return "unlock the saved credentials for " + node
}

// Errors returned by an Authenticator and the Manager. They carry no detail
// from the system.
var (
	// ErrUnavailable means the machine cannot run the check: no
	// authenticator, no enrolled finger, no account password, or a system
	// error.
	ErrUnavailable = errors.New("biometric: unavailable")
	// ErrCanceled means the person, the system or the caller stopped the
	// check.
	ErrCanceled = errors.New("biometric: canceled")
	// ErrFailed means the check ran and did not pass.
	ErrFailed = errors.New("biometric: failed")
	// ErrSetting means the switch could not be read or written.
	ErrSetting = errors.New("biometric: setting unavailable")
)

// Authenticator runs the system check.
type Authenticator interface {
	// Available says whether the machine can run a biometric check: the
	// hardware is there and a finger or face is enrolled.
	Available(ctx context.Context) bool
	// Verify shows the system prompt with reason and waits for it. It ends
	// with ErrCanceled when ctx is done. A nil error means the check passed.
	Verify(ctx context.Context, reason string) error
}

// Status is what the Settings dialog shows.
type Status struct {
	// Available is false where the check cannot run; the setting is then
	// hidden.
	Available bool `json:"available"`
	// Enabled says whether saved credentials ask for the check.
	Enabled bool `json:"enabled"`
}

// Manager keeps the switch and runs the check.
type Manager struct {
	keys crypto.KeyStore
	auth Authenticator
	// prompt lets one system prompt run at a time.
	prompt chan struct{}
	mu     sync.Mutex // serialises SetEnabled
}

// NewManager returns a Manager over the keychain and the authenticator. A nil
// authenticator is one that is never available.
func NewManager(keys crypto.KeyStore, auth Authenticator) *Manager {
	if auth == nil {
		auth = none{}
	}
	return &Manager{keys: keys, auth: auth, prompt: make(chan struct{}, 1)}
}

// enabled reads the switch. An absent entry is off; any other failure is an
// error, so a keychain that cannot be read never turns the check off.
func (m *Manager) enabled(ctx context.Context) (bool, error) {
	if m.keys == nil {
		return false, ErrSetting
	}
	v, err := m.keys.Get(ctx, FlagService, FlagAccount)
	switch {
	case errors.Is(err, crypto.ErrKeyNotFound):
		return false, nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return false, err
	case err != nil:
		return false, ErrSetting
	}
	return v == "true", nil
}

// Status returns whether the check can run here and whether it is on.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	on, err := m.enabled(ctx)
	if err != nil {
		return Status{}, err
	}
	return Status{Available: m.auth.Available(ctx), Enabled: on}, nil
}

// SetEnabled turns the check on or off after a check passes. Asking for the
// state it already has changes nothing and shows no prompt. Turning it on
// where it cannot run is ErrUnavailable.
func (m *Manager) SetEnabled(ctx context.Context, on bool) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, err := m.enabled(ctx)
	if err != nil {
		return Status{}, err
	}
	avail := m.auth.Available(ctx)
	if cur == on {
		return Status{Available: avail, Enabled: cur}, nil
	}
	if on && !avail {
		return Status{Available: false, Enabled: cur}, ErrUnavailable
	}
	if err := m.verify(ctx, Reason); err != nil {
		return Status{Available: avail, Enabled: cur}, err
	}
	if on {
		err = m.keys.Set(ctx, FlagService, FlagAccount, "true")
	} else {
		err = m.keys.Delete(ctx, FlagService, FlagAccount)
		if errors.Is(err, crypto.ErrKeyNotFound) {
			err = nil
		}
	}
	if err != nil {
		return Status{Available: avail, Enabled: cur}, ErrSetting
	}
	return Status{Available: avail, Enabled: on}, nil
}

// Unlock runs the check when it is on and answers nil when it is off. It is
// called once per test or connection of a saved connection that has saved
// credentials, before any of them is decrypted. node is the host the
// credentials are for, shown in the prompt; text that is not a plain host
// name is left out.
func (m *Manager) Unlock(ctx context.Context, node string) error {
	on, err := m.enabled(ctx)
	if err != nil {
		return err
	}
	if !on {
		return nil
	}
	return m.verify(ctx, unlockReason(node))
}

// verify runs one prompt at a time; a caller waiting for its turn gives up
// when its context ends.
func (m *Manager) verify(ctx context.Context, reason string) error {
	select {
	case m.prompt <- struct{}{}:
	case <-ctx.Done():
		return ErrCanceled
	}
	defer func() { <-m.prompt }()
	if ctx.Err() != nil {
		return ErrCanceled
	}
	err := m.auth.Verify(ctx, reason)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrCanceled), errors.Is(err, ErrFailed), errors.Is(err, ErrUnavailable):
		return err
	default:
		return ErrUnavailable
	}
}

// none is the authenticator of a platform without one.
type none struct{}

func (none) Available(context.Context) bool       { return false }
func (none) Verify(context.Context, string) error { return ErrUnavailable }
