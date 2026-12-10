package toolpaths

import "context"

// Service is the part of the manager the webview's channels use. No method
// takes a path: a folder is added with a dialog grant and removed with an ID
// from List. Its exported method set is part of the security boundary (see
// TestService_BoundSurface).
type Service struct {
	m *Manager
}

// NewService returns the facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// List returns the folders of both tools with their status.
func (s *Service) List(ctx context.Context) ([]Tool, error) { return s.m.List(ctx) }

// Add stores the folder a folder-dialog grant stands for, if it passes the
// check. The grant is used up.
func (s *Service) Add(ctx context.Context, tool, grant string) (AddResult, error) {
	return s.m.Add(ctx, tool, grant)
}

// Remove deletes a folder by the ID List gave and returns the lists.
func (s *Service) Remove(ctx context.Context, tool, id string) ([]Tool, error) {
	return s.m.Remove(ctx, tool, id)
}
