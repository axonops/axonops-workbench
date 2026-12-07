package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/axonops/axonops-workbench/internal/services/aisettings"
	"github.com/axonops/axonops-workbench/internal/services/cqlai"
)

// aiCheckTimeout bounds a check or a model list from the Settings dialog.
const aiCheckTimeout = 30 * time.Second

// aiConfigOf gives the CQL sessions the AI provider the user chose in
// Settings, with its key, read from the keychain at each question, and the
// application's HTTP client.
func aiConfigOf(m *aisettings.Manager, client *http.Client) cqlai.AIConfigSource {
	return func(ctx context.Context) (cqlai.AIConfig, error) {
		a, err := m.Active(ctx)
		if errors.Is(err, aisettings.ErrNotConfigured) {
			return cqlai.AIConfig{}, cqlai.ErrAINotConfigured
		}
		if err != nil {
			return cqlai.AIConfig{}, err
		}
		return aiConfig(a, client), nil
	}
}

func aiConfig(a aisettings.Active, client *http.Client) cqlai.AIConfig {
	return cqlai.AIConfig{Provider: a.Provider, Model: a.Model, URL: a.URL, APIKey: a.APIKey, HTTPClient: client}
}

// aiDiagnoseOf explains a failed question that cqlai could not sort with a
// plain request to the same provider.
func aiDiagnoseOf(m *aisettings.Manager) cqlai.AIDiagnose {
	kinds := map[string]error{
		aisettings.ReasonNotConfigured: cqlai.ErrAINotConfigured,
		aisettings.ReasonAuth:          cqlai.ErrAIAuth,
		aisettings.ReasonModel:         cqlai.ErrAIModel,
		aisettings.ReasonRate:          cqlai.ErrAIRateLimit,
		aisettings.ReasonNetwork:       cqlai.ErrAINetwork,
		aisettings.ReasonProvider:      cqlai.ErrAIProvider,
	}
	return func(ctx context.Context) cqlai.AIDiagnosis {
		c, err := m.Check(ctx)
		if err != nil || c.Reason == aisettings.ReasonUnavailable {
			return cqlai.AIDiagnosis{}
		}
		if c.OK {
			return cqlai.AIDiagnosis{OK: true}
		}
		return cqlai.AIDiagnosis{Kind: kinds[c.Reason], Message: c.Message}
	}
}

// aiProber lets the Settings dialog reach the providers through cqlai.
type aiProber struct {
	probe  cqlai.AIProbe
	client *http.Client
}

func (p aiProber) Check(ctx context.Context, a aisettings.Active) *aisettings.Failure {
	ctx, cancel := context.WithTimeout(ctx, aiCheckTimeout)
	defer cancel()
	return aiSettingsFailure(p.probe.Check(ctx, aiConfig(a, p.client)))
}

func (p aiProber) Models(ctx context.Context, a aisettings.Active) ([]string, *aisettings.Failure) {
	ctx, cancel := context.WithTimeout(ctx, aiCheckTimeout)
	defer cancel()
	models, err := p.probe.Models(ctx, aiConfig(a, p.client))
	return models, aiSettingsFailure(err)
}

func aiSettingsFailure(err error) *aisettings.Failure {
	if err == nil {
		return nil
	}
	f := &aisettings.Failure{Reason: aisettings.ReasonProvider}
	var af *cqlai.AIFailure
	if errors.As(err, &af) {
		f.Status, f.Message = af.Status, af.Message
	}
	switch {
	case errors.Is(err, cqlai.ErrAIUnavailable):
		f.Reason, f.Message = aisettings.ReasonUnavailable, "AI queries are not available in this build"
	case errors.Is(err, cqlai.ErrAINotConfigured):
		f.Reason = aisettings.ReasonNotConfigured
	case errors.Is(err, cqlai.ErrAIAuth):
		f.Reason = aisettings.ReasonAuth
	case errors.Is(err, cqlai.ErrAIModel):
		f.Reason = aisettings.ReasonModel
	case errors.Is(err, cqlai.ErrAIRateLimit):
		f.Reason = aisettings.ReasonRate
	case errors.Is(err, cqlai.ErrAINetwork), errors.Is(err, context.DeadlineExceeded):
		f.Reason = aisettings.ReasonNetwork
	}
	if f.Message == "" && af == nil {
		f.Message = "the provider could not be asked"
	}
	return f
}
