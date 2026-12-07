package credits

import "context"

// Service is the part of the credits database the webview may use. It is the
// only type of this package registered with Wails. Its exported method set is
// part of the security boundary (see TestService_BoundSurface): no method
// takes SQL, a path or a parameter, and Manager is not embedded.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Credits returns the third-party notices, ordered by license then name.
func (s *Service) Credits(ctx context.Context) ([]Credit, error) {
	c, err := s.m.Credits(ctx)
	return c, public(err)
}

// Licenses returns the general license texts.
func (s *Service) Licenses(ctx context.Context) ([]License, error) {
	l, err := s.m.Licenses(ctx)
	return l, public(err)
}
