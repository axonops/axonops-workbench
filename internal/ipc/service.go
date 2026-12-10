package ipc

import (
	"context"
	"encoding/json"
)

// Service is the one bound service of the compatibility layer. Every
// exported method is callable by the webview, so there are exactly two.
type Service struct {
	reg    *Registry
	window WindowResolver
}

// Option configures NewService.
type Option func(*Service)

// WithWindowResolver sets how the calling window is named. Without one the
// window is "".
func WithWindowResolver(f WindowResolver) Option {
	return func(s *Service) { s.window = f }
}

// NewService returns the bound service for a registry.
func NewService(r *Registry, opts ...Option) *Service {
	s := &Service{reg: r}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Invoke is ipcRenderer.invoke: it returns the handler's value.
func (s *Service) Invoke(ctx context.Context, channel string, payload json.RawMessage) (any, error) {
	e, err := s.reg.lookup(channel, KindInvoke)
	if err != nil {
		return nil, err
	}
	res, err := e.exec(ctx, s.call(ctx, channel), payload)
	if err != nil {
		return nil, err
	}
	if res.Value == nil {
		// A nil interface comes out of a bound call as {}, not null.
		return json.RawMessage("null"), nil
	}
	return res.Value, nil
}

// Send is ipcRenderer.send. It returns the replies for the calling window's
// own listeners, in order; the shim delivers them locally.
func (s *Service) Send(ctx context.Context, channel string, payload json.RawMessage) ([]Reply, error) {
	e, err := s.reg.lookup(channel, KindSend)
	if err != nil {
		return nil, err
	}
	res, err := e.exec(ctx, s.call(ctx, channel), payload)
	if err != nil {
		return nil, err
	}
	if res.Replies == nil {
		return []Reply{}, nil
	}
	return res.Replies, nil
}

func (s *Service) call(ctx context.Context, channel string) Call {
	c := Call{Channel: channel}
	if s.window != nil {
		c.Window = s.window(ctx)
	}
	return c
}
