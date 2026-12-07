package aisettings

import "context"

// Service is the part of the manager the webview's channels use. No method
// returns an API key. Its exported method set is part of the security
// boundary (see TestService_BoundSurface).
type Service struct {
	m *Manager
}

// NewService returns the facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Get returns the settings and whether each provider has a key stored.
func (s *Service) Get(ctx context.Context) (Settings, error) { return s.m.Get(ctx) }

// Save writes the chosen provider and the models and URLs.
func (s *Service) Save(ctx context.Context, u Update) (Settings, error) { return s.m.Save(ctx, u) }

// SetKey stores a provider's API key.
func (s *Service) SetKey(ctx context.Context, provider, key string) error {
	return s.m.SetKey(ctx, provider, key)
}

// DeleteKey removes a provider's API key.
func (s *Service) DeleteKey(ctx context.Context, provider string) error {
	return s.m.DeleteKey(ctx, provider)
}

// Test sends a plain request to the provider chosen in the saved settings and
// says whether it answered, and if not why, in the provider's words with the
// key taken out.
func (s *Service) Test(ctx context.Context) (Check, error) {
	return s.m.Check(ctx)
}

// Models asks the provider for the models it offers, with the stored key and
// the saved base URL, or the one given. A provider that cannot be asked is an
// answer with no models and the reason.
func (s *Service) Models(ctx context.Context, r ModelsRequest) (Models, error) {
	return s.m.Models(ctx, r)
}
