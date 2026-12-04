package config

import (
	"context"
	"errors"
	"strings"
)

// Service is the part of the configuration the webview may use. It is the
// only config type registered with Wails. Its exported method set is part of
// the security boundary (see TestService_BoundSurface): do not add methods
// that take paths or whole documents, and do not embed Store.
type Service struct {
	store *Store
	// refusePath, when set, says that a folder may not be added to the
	// folders searched for the containers tool.
	refusePath func(dir string) bool
}

// ServiceOption customises a Service.
type ServiceOption func(*Service)

// WithToolDirGuard sets a check run on every folder of the
// containersManagementToolsPaths settings: when it returns true the value is
// refused (ErrInvalid). The shell uses it to keep out folders the webview
// can write to, which would let it choose the program that gets run. The
// docker service checks again when it looks for the tool.
func WithToolDirGuard(refuse func(dir string) bool) ServiceOption {
	return func(s *Service) { s.refusePath = refuse }
}

// NewService returns the webview facade over store.
func NewService(store *Store, opts ...ServiceOption) *Service {
	s := &Service{store: store}
	for _, o := range opts {
		o(s)
	}
	return s
}

// public maps internal errors to bare sentinels so that neither file paths nor
// file content reach the renderer. The detail is already in the log.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, ErrParse):
		return ErrParse
	case errors.Is(err, ErrNoSection):
		return ErrNoSection
	case errors.Is(err, ErrInvalid):
		return ErrInvalid
	case errors.Is(err, ErrInterpolation):
		return ErrInterpolation
	case errors.Is(err, ErrNotAllowed):
		return ErrNotAllowed
	default:
		return ErrUnavailable
	}
}

// Get returns one interpolated value. found is false when the section or key
// does not exist.
func (s *Service) Get(ctx context.Context, section, key string) (value string, found bool, err error) {
	value, found, err = s.store.Get(ctx, section, key)
	return value, found, public(err)
}

// GetAll returns every section's raw key/value pairs.
func (s *Service) GetAll(ctx context.Context) (map[string]map[string]string, error) {
	all, err := s.store.GetAll(ctx)
	return all, public(err)
}

// Set changes one setting. Only the (section, key) pairs in allowedSettings
// can be written, each with its own value check; anything else is
// ErrNotAllowed.
func (s *Service) Set(ctx context.Context, section, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.validateSetting(Setting{Section: section, Key: key, Value: value}); err != nil {
		return err
	}
	return public(s.store.Set(ctx, section, key, value))
}

// SetMany changes several settings as one unit: every entry is checked first
// as Set would, and if any fails nothing is written. Otherwise the file is
// loaded once, all entries are applied in order (a repeated key keeps its last
// value) and it is saved once. The error is a bare sentinel and never says
// which entry or value was refused.
func (s *Service) SetMany(ctx context.Context, settings []Setting) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, st := range settings {
		if err := s.validateSetting(st); err != nil {
			return err
		}
	}
	return public(s.store.SetMany(ctx, settings))
}

func (s *Service) validateSetting(st Setting) error {
	check, ok := allowedSettings[[2]string{st.Section, st.Key}]
	if !ok {
		return ErrNotAllowed
	}
	// No renderer-written setting is a template. Rejecting placeholders here
	// keeps %(key)s expansion a file-only feature.
	if strings.Contains(st.Value, "%(") {
		return ErrInvalid
	}
	if err := check(st.Value); err != nil {
		return ErrInvalid
	}
	if st.Section == "containersManagementToolsPaths" && s.refusePath != nil {
		for _, p := range strings.Split(st.Value, "|") {
			if p != "" && s.refusePath(p) {
				return ErrInvalid
			}
		}
	}
	return nil
}
