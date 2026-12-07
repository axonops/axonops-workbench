package scripts

import "context"

// Service is the part of the manager the webview's channels use. No method
// takes a path: a program is added with a dialog grant and removed with an ID
// from List. Its exported method set is part of the security boundary (see
// TestService_BoundSurface).
type Service struct {
	m *Manager
}

// NewService returns the facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// List returns the programs of a connection and whether they are enabled.
func (s *Service) List(ctx context.Context, workspace, connection string) (Config, error) {
	return s.m.List(ctx, workspace, connection)
}

// Add adds the file an open-file grant stands for. The grant is used up.
func (s *Service) Add(ctx context.Context, workspace, connection, phase, grant string) (Config, error) {
	return s.m.Add(ctx, workspace, connection, phase, grant)
}

// Remove deletes a program by the ID List gave.
func (s *Service) Remove(ctx context.Context, workspace, connection, phase, id string) (Config, error) {
	return s.m.Remove(ctx, workspace, connection, phase, id)
}

// SetEnabled switches the programs on, after asking the person, or off.
func (s *Service) SetEnabled(ctx context.Context, window, workspace, connection string, on bool) (Config, error) {
	return s.m.SetEnabled(ctx, window, workspace, connection, on)
}

// Run runs the programs of a phase.
func (s *Service) Run(ctx context.Context, workspace, connection, phase string) (RunResult, error) {
	return s.m.Run(ctx, workspace, connection, phase)
}
