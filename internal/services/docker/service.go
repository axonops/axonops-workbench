package docker

import "context"

// Service is the part of the manager the webview may use. It is the only
// type of this package registered with Wails. Its exported method set is part
// of the security boundary (see TestService_BoundSurface): do not add methods
// that take a path, a command or an argument for the containers tool, or that
// return one, and do not embed Manager.
//
// The webview names a project by its folder ID, the value of Project.Folder.
// Errors are bare sentinels; what a command printed comes back in Result.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Check tells whether the selected containers tool can be used.
func (s *Service) Check(ctx context.Context) (CheckResult, error) {
	r, err := s.m.Check(ctx)
	return r, public(err)
}

// Projects lists the saved local clusters.
func (s *Service) Projects(ctx context.Context) ([]Project, error) {
	r, err := s.m.Projects(ctx)
	return r, public(err)
}

// Create writes and saves a new project without starting it.
func (s *Service) Create(ctx context.Context, req CreateRequest) (Project, error) {
	r, err := s.m.Create(ctx, req)
	return r, public(err)
}

// Ports reads the host ports of a project.
func (s *Service) Ports(ctx context.Context, folder string) (Ports, error) {
	r, err := s.m.Ports(ctx, folder)
	return r, public(err)
}

// IsRunning reports whether the engine has containers of the project.
func (s *Service) IsRunning(ctx context.Context, folder string) (bool, error) {
	r, err := s.m.IsRunning(ctx, folder)
	return r, public(err)
}

// Start brings the project up.
func (s *Service) Start(ctx context.Context, folder string) (Result, error) {
	r, err := s.m.Start(ctx, folder)
	return r, public(err)
}

// Stop takes the project down, cancelling a start still running.
func (s *Service) Stop(ctx context.Context, folder string) (Result, error) {
	r, err := s.m.Stop(ctx, folder)
	return r, public(err)
}

// Cancel aborts the start or stop running on a project and reports whether
// there was one.
func (s *Service) Cancel(ctx context.Context, folder string) (bool, error) {
	ok, err := s.m.Cancel(ctx, folder)
	return ok, public(err)
}

// Delete removes a project from the list and, unless keepFiles is true, its
// folder. A project with containers is refused with ErrRunning.
func (s *Service) Delete(ctx context.Context, folder string, keepFiles bool) error {
	return public(s.m.Delete(ctx, folder, keepFiles))
}
