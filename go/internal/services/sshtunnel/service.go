package sshtunnel

import "context"

// Service is the part of the tunnel manager the webview may use. It is the
// only type of this package registered with Wails. Its exported method set is
// part of the security boundary (see TestService_BoundSurface): do not add
// methods that return secrets, hosts or addresses, and do not embed Manager.
//
// The webview names tunnels by the opaque ID Open returned; errors are bare
// sentinels.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Open creates a tunnel and returns its ID and local port.
func (s *Service) Open(ctx context.Context, req OpenRequest) (OpenResult, error) {
	r, err := s.m.Open(ctx, req)
	return r, public(err)
}

// Close closes one tunnel.
func (s *Service) Close(ctx context.Context, id string) error {
	return public(s.m.Close(ctx, id))
}

// CloseAll closes every tunnel.
func (s *Service) CloseAll(ctx context.Context) error {
	return public(s.m.CloseAll(ctx))
}

// Status reports whether a tunnel is connecting, open or lost, and its local
// port.
func (s *Service) Status(ctx context.Context, id string) (Status, error) {
	st, err := s.m.Status(ctx, id)
	return st, public(err)
}
