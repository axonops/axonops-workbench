package transform

import "context"

// Service is the part of the transforms the webview may use. It is the only
// type of this package registered with Wails. Its exported method set is part
// of the security boundary (see TestService_BoundSurface): no method takes a
// path, a key or a root name, and Manager is not embedded.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// DetectDifferences compares two texts line by line. See Manager.DetectDifferences.
func (s *Service) DetectDifferences(ctx context.Context, oldText, newText string) ([]Difference, error) {
	d, err := s.m.DetectDifferences(ctx, oldText, newText)
	return d, public(err)
}

// ReadBlobHex returns the file an open-file grant stands for as 0x and hex
// digits. The grant is used up. A file over maxBytes (when above zero) is
// ErrTooLarge.
func (s *Service) ReadBlobHex(ctx context.Context, grant string, maxBytes int64) (string, error) {
	h, err := s.m.ReadBlobHex(ctx, grant, maxBytes)
	return h, public(err)
}

// WriteBlobPreview writes hex bytes to a new preview file of the given type in
// the temp folder and returns its folder name and file name.
func (s *Service) WriteBlobPreview(ctx context.Context, hexText, fileType string) (TempFile, error) {
	f, err := s.m.WriteBlobPreview(ctx, hexText, fileType)
	return f, public(err)
}

// SaveMetadata encrypts text and stores it as the metadata blob called name.
func (s *Service) SaveMetadata(ctx context.Context, name, text string) error {
	return public(s.m.SaveMetadata(ctx, name, text))
}

// LoadMetadata returns the decrypted text of the metadata blob called name.
func (s *Service) LoadMetadata(ctx context.Context, name string) (string, error) {
	t, err := s.m.LoadMetadata(ctx, name)
	return t, public(err)
}
