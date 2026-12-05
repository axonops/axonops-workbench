package files

import (
	"context"
)

// Service is the part of the filesystem the webview may use. It is the only
// type of this package registered with Wails. Its exported method set is part
// of the security boundary (see TestService_BoundSurface): no method takes or
// returns an absolute path, and AddRoot, RootDir and SweepStaleTemp stay on
// Manager. Do not embed Manager.
//
// Paths are relative, slash-separated and canonical, inside a named root.
// Files the user picks come back as single-use tokens from the Choose
// methods. Every error is a bare sentinel.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Roots lists the roots and whether they are read-only.
func (s *Service) Roots(ctx context.Context) ([]RootInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.m.Roots(), nil
}

// Stat describes a file or folder; a final symlink is reported, not followed.
func (s *Service) Stat(ctx context.Context, root, rel string) (Info, error) {
	i, err := s.m.Stat(ctx, root, rel)
	return i, public(err)
}

// Exists reports whether the path exists.
func (s *Service) Exists(ctx context.Context, root, rel string) (bool, error) {
	ok, err := s.m.Exists(ctx, root, rel)
	return ok, public(err)
}

// List returns the entries of a folder, sorted by name.
func (s *Service) List(ctx context.Context, root, rel string) ([]Info, error) {
	l, err := s.m.List(ctx, root, rel)
	return l, public(err)
}

// ReadText returns a regular file as text, up to the size cap.
func (s *Service) ReadText(ctx context.Context, root, rel string) (string, error) {
	b, err := s.m.ReadFile(ctx, root, rel)
	return string(b), public(err)
}

// ReadBytes returns a regular file's bytes, up to the size cap.
func (s *Service) ReadBytes(ctx context.Context, root, rel string) ([]byte, error) {
	b, err := s.m.ReadFile(ctx, root, rel)
	return b, public(err)
}

// WriteText atomically replaces or creates a file.
func (s *Service) WriteText(ctx context.Context, root, rel, text string) error {
	return public(s.m.WriteFile(ctx, root, rel, []byte(text)))
}

// WriteBytes atomically replaces or creates a file.
func (s *Service) WriteBytes(ctx context.Context, root, rel string, data []byte) error {
	return public(s.m.WriteFile(ctx, root, rel, data))
}

// AppendText appends to a file, creating it if needed.
func (s *Service) AppendText(ctx context.Context, root, rel, text string) error {
	return public(s.m.AppendFile(ctx, root, rel, []byte(text)))
}

// Mkdir creates a folder and its missing parents.
func (s *Service) Mkdir(ctx context.Context, root, rel string) error {
	return public(s.m.Mkdir(ctx, root, rel))
}

// Remove deletes a file or an empty folder.
func (s *Service) Remove(ctx context.Context, root, rel string) error {
	return public(s.m.Remove(ctx, root, rel))
}

// RemoveTree deletes a file or a folder and everything below it.
func (s *Service) RemoveTree(ctx context.Context, root, rel string) error {
	return public(s.m.RemoveTree(ctx, root, rel))
}

// Rename moves a file or folder inside a root; the destination must not exist.
func (s *Service) Rename(ctx context.Context, root, from, to string) error {
	return public(s.m.Rename(ctx, root, from, to))
}

// Copy copies a file or folder tree inside a root; the destination must not
// exist.
func (s *Service) Copy(ctx context.Context, root, from, to string) error {
	return public(s.m.Copy(ctx, root, from, to))
}

// ChooseOpenFile shows an open-file dialog and returns a grant per picked
// file; none if the user cancelled.
func (s *Service) ChooseOpenFile(ctx context.Context, opts ChooseOptions) ([]Grant, error) {
	g, err := s.m.ChooseOpenFile(ctx, opts)
	return g, public(err)
}

// ChooseSaveFile shows a save-file dialog and returns one grant, or none if
// the user cancelled.
func (s *Service) ChooseSaveFile(ctx context.Context, opts ChooseOptions) ([]Grant, error) {
	g, err := s.m.ChooseSaveFile(ctx, opts)
	return g, public(err)
}

// ChooseFolder shows a select-folder dialog and returns one grant, or none if
// the user cancelled.
func (s *Service) ChooseFolder(ctx context.Context, opts ChooseOptions) ([]Grant, error) {
	g, err := s.m.ChooseFolder(ctx, opts)
	return g, public(err)
}

// ReadGrantText reads the file an open-file grant stands for. The grant is
// used up.
func (s *Service) ReadGrantText(ctx context.Context, token string) (string, error) {
	b, err := s.m.ReadGrant(ctx, token)
	return string(b), public(err)
}

// ReadGrantBytes reads the file an open-file grant stands for. The grant is
// used up.
func (s *Service) ReadGrantBytes(ctx context.Context, token string) ([]byte, error) {
	b, err := s.m.ReadGrant(ctx, token)
	return b, public(err)
}

// StatGrant returns the name and size of the file an open-file grant stands
// for. The grant is kept.
func (s *Service) StatGrant(ctx context.Context, token string) (GrantInfo, error) {
	i, err := s.m.StatGrant(ctx, token)
	return i, public(err)
}

// WriteGrantText writes the file a save-file grant stands for. The grant is
// used up.
func (s *Service) WriteGrantText(ctx context.Context, token, text string) error {
	return public(s.m.WriteGrant(ctx, token, []byte(text)))
}

// WriteGrantBytes writes the file a save-file grant stands for. The grant is
// used up.
func (s *Service) WriteGrantBytes(ctx context.Context, token string, data []byte) error {
	return public(s.m.WriteGrant(ctx, token, data))
}

// ImportFile copies an open-file grant's file into a root. The grant is used
// up.
func (s *Service) ImportFile(ctx context.Context, token, root, rel string) error {
	return public(s.m.ImportFile(ctx, token, root, rel))
}

// ExportFile copies a file from a root to a save-file grant. The grant is used
// up.
func (s *Service) ExportFile(ctx context.Context, root, rel, token string) error {
	return public(s.m.ExportFile(ctx, root, rel, token))
}

// ImportTree copies a folder grant's folder into a new folder in a root. The
// grant is used up.
func (s *Service) ImportTree(ctx context.Context, token, root, rel string) error {
	return public(s.m.ImportTree(ctx, token, root, rel))
}

// ExportTree copies a file or folder from a root into a folder grant's folder
// under the given name. The grant is used up.
func (s *Service) ExportTree(ctx context.Context, root, rel, token, name string) error {
	return public(s.m.ExportTree(ctx, root, rel, token, name))
}

// AdoptFolder makes the folder a folder grant stands for a root called name
// (for a workspace kept in a folder the user chose). The grant is used up and
// no path comes back; Go code that needs to keep the folder asks the Manager
// (RootDir) and registers it again at the next start (RestoreRoot).
func (s *Service) AdoptFolder(ctx context.Context, token, name string) error {
	return public(s.m.AdoptFolder(ctx, token, name))
}
