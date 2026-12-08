package updater

import "context"

// Service is the part of the update check the webview may use. It is the only
// type of this package that a channel reaches. Its exported method set is part
// of the security boundary (see TestService_BoundSurface): no method takes a
// URL, a host or a header, and Manager is not embedded.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Check says whether the project's latest release is newer than current, a
// semantic version. Nothing else comes from the caller.
func (s *Service) Check(ctx context.Context, current string) (Result, error) {
	r, err := s.m.Check(ctx, current)
	return r, public(err)
}
