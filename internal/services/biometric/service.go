package biometric

import "context"

// Service is the part of the manager the webview's channels use. Unlock is
// deliberately not on it: only Go code decides when saved credentials are
// unlocked. Its exported method set is part of the security boundary (see
// TestService_BoundSurface).
type Service struct {
	m *Manager
}

// NewService returns the facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Status says whether the check can run here and whether it is on.
func (s *Service) Status(ctx context.Context) (Status, error) { return s.m.Status(ctx) }

// SetEnabled turns the check on or off once a check passes.
func (s *Service) SetEnabled(ctx context.Context, on bool) (Status, error) {
	return s.m.SetEnabled(ctx, on)
}
