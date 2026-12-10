package ipc

import (
	"context"
	"errors"
	"time"

	"github.com/axonops/axonops-workbench/internal/services/biometric"
)

// The Touch ID section of the Settings dialog.
//
//	settings:biometric:get                -> {available, enabled}
//	settings:biometric:set  {enabled}     -> {available, enabled, ok, reason}
//
// set shows the system prompt and changes the switch only when it passes;
// reason is "canceled", "failed", "unavailable" or "setting" when it did not.
// The check itself is run by Go before saved credentials are used (see
// cqlHandlers.lookup); no channel unlocks them.
const (
	BiometricGet = "settings:biometric:get"
	BiometricSet = "settings:biometric:set"

	// biometricPromptTimeout leaves the person time to answer the prompt.
	biometricPromptTimeout = 2 * time.Minute
)

// ErrCredentialsLocked means saved credentials were needed and the check
// that guards them did not pass.
var ErrCredentialsLocked = errors.New("ipc: saved credentials locked")

// CredentialGate is the Go-only check run before the saved credentials of a
// connection are used; node is the host they are for, shown in the prompt.
// biometric.Manager is one.
type CredentialGate interface {
	Unlock(ctx context.Context, node string) error
}

func init() { RegisterGroup("biometric", biometricGroup) }

// biometricAPI is the part of biometric.Service the channels use.
type biometricAPI interface {
	Status(ctx context.Context) (biometric.Status, error)
	SetEnabled(ctx context.Context, on bool) (biometric.Status, error)
}

type biometricSetPayload struct {
	Enabled bool `json:"enabled"`
}

type biometricSetReply struct {
	biometric.Status
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

var errBiometricUnavailable = errors.New("ipc: biometric settings unavailable")

func biometricGroup(d *Deps) []Entry {
	// A nil service pointer in an interface is not a nil interface.
	if d.Biometric == nil {
		return biometricEntries(nil)
	}
	return biometricEntries(d.Biometric)
}

func biometricReason(err error) string {
	switch {
	case errors.Is(err, biometric.ErrCanceled), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	case errors.Is(err, biometric.ErrFailed):
		return "failed"
	case errors.Is(err, biometric.ErrSetting):
		return "setting"
	default:
		return "unavailable"
	}
}

func biometricEntries(svc biometricAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: BiometricGet, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"biometric.Service.Status"},
			Note:    "new in the Go build: whether Touch ID can guard saved credentials here, and whether it does; unavailable answers {available: false}",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			if svc == nil {
				return Result{Value: biometric.Status{}}, nil
			}
			s, err := svc.Status(ctx)
			if err != nil {
				return Result{Value: biometric.Status{}}, nil
			}
			return Result{Value: s}, nil
		}),
		Handle(Spec{
			Channel: BiometricSet, Kind: KindInvoke, Windows: []string{WindowMain},
			Timeout: biometricPromptTimeout,
			Targets: []string{"biometric.Service.SetEnabled"},
			Note:    "new in the Go build: shows the system prompt and turns the check on or off only when it passes",
		}, func(ctx context.Context, _ Call, p biometricSetPayload) (Result, error) {
			if svc == nil {
				return Result{}, errBiometricUnavailable
			}
			s, err := svc.SetEnabled(ctx, p.Enabled)
			r := biometricSetReply{Status: s, OK: err == nil}
			if err != nil {
				r.Reason = biometricReason(err)
			}
			return Result{Value: r}, nil
		}),
	}
}
