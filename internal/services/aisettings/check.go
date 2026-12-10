package aisettings

import (
	"context"
	"errors"
)

// Reasons a check or a model list gives. The page turns each into its own
// text.
const (
	ReasonOK            = "ok"
	ReasonNotConfigured = "not-configured"
	ReasonAuth          = "auth"
	ReasonModel         = "model"
	ReasonRate          = "rate"
	ReasonNetwork       = "network"
	ReasonProvider      = "provider"
	ReasonUnavailable   = "unavailable"
)

// Check is the outcome of one plain request to the chosen provider: no tools,
// no schema, a few tokens. It tells a refused key, an unknown model or an
// unreachable endpoint apart, in the provider's own words with the key taken
// out.
type Check struct {
	OK       bool   `json:"ok"`
	Reason   string `json:"reason"`
	Status   int    `json:"status,omitempty"`
	Message  string `json:"message,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// Failure is how a Prober reports a provider that refused or did not answer.
type Failure struct {
	Reason  string
	Status  int
	Message string
}

// Prober reaches the provider itself: cqlai's pkg/ai in the application. It
// returns nil, or a Failure.
type Prober interface {
	Check(ctx context.Context, a Active) *Failure
	Models(ctx context.Context, a Active) ([]string, *Failure)
}

// Option adjusts a Manager.
type Option func(*Manager)

// WithProber sets how providers are reached. Without one, checks and model
// lists answer ReasonUnavailable.
func WithProber(p Prober) Option { return func(m *Manager) { m.prober = p } }

// WithLog sets where the cause of a failed config or keychain call is
// written.
func WithLog(logf func(ctx context.Context, msg string)) Option {
	return func(m *Manager) { m.logf = logf }
}

var unavailableFailure = &Failure{Reason: ReasonUnavailable, Message: "AI queries are not available in this build"}

// Check sends a plain request to the provider chosen in the saved settings.
// A failure of the provider is an answer, not an error: the error is kept
// for a keychain or config store that cannot be read.
func (m *Manager) Check(ctx context.Context) (Check, error) {
	a, err := m.Active(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return Check{Reason: ReasonNotConfigured}, nil
	}
	if err != nil {
		return Check{}, err
	}
	out := Check{Provider: a.Provider, Model: a.Model}
	f := unavailableFailure
	if m.prober != nil {
		f = m.prober.Check(ctx, a)
	}
	if f == nil {
		out.OK, out.Reason = true, ReasonOK
		return out, nil
	}
	out.Reason, out.Status, out.Message = f.Reason, f.Status, f.Message
	return out, nil
}
