// Package cql holds the connection/query logic bound into the Wails spike.
// It deliberately does not import Wails so it can be tested in isolation.
package cql

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Sentinel errors returned by Service.
var (
	ErrNotConnected = errors.New("cql: not connected")
	ErrNoHosts      = errors.New("cql: at least one host is required")
	ErrBadPort      = errors.New("cql: port out of range")
	ErrEmptyQuery   = errors.New("cql: empty statement")
)

// MaxRows caps what is serialised across the Go/JS bridge in one call.
const MaxRows = 1000

// ConnectParams is decoded from the JS call by Wails.
type ConnectParams struct {
	Hosts    []string `json:"hosts"`
	Port     int      `json:"port"`
	Keyspace string   `json:"keyspace,omitempty"`
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	// TimeoutMs bounds connection establishment; 0 selects a default.
	TimeoutMs int `json:"timeoutMs,omitempty"`
}

// Result is a JSON-safe query result.
type Result struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	Truncated bool     `json:"truncated"`
}

// Session is the minimal driver surface the service needs.
type Session interface {
	Query(ctx context.Context, stmt string, maxRows int) (*Result, error)
	Close()
}

// Opener establishes a Session.
type Opener func(ctx context.Context, p ConnectParams) (Session, error)

// Service owns at most one live session.
type Service struct {
	open Opener

	mu   sync.Mutex
	sess Session
}

// NewService returns a Service using open to create sessions.
func NewService(open Opener) *Service {
	return &Service{open: open}
}

// Connect replaces any existing session with a new one.
func (s *Service) Connect(ctx context.Context, p ConnectParams) error {
	if err := p.validate(); err != nil {
		return err
	}
	sess, err := s.open(ctx, p)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	s.mu.Lock()
	old := s.sess
	s.sess = sess
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

// Query runs stmt on the current session.
func (s *Service) Query(ctx context.Context, stmt string) (*Result, error) {
	if stmt == "" {
		return nil, ErrEmptyQuery
	}
	s.mu.Lock()
	sess := s.sess
	s.mu.Unlock()
	if sess == nil {
		return nil, ErrNotConnected
	}
	res, err := sess.Query(ctx, stmt, MaxRows)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	return res, nil
}

// Close ends the current session, if any.
func (s *Service) Close() {
	s.mu.Lock()
	sess := s.sess
	s.sess = nil
	s.mu.Unlock()
	if sess != nil {
		sess.Close()
	}
}

func (p ConnectParams) validate() error {
	if len(p.Hosts) == 0 {
		return ErrNoHosts
	}
	for _, h := range p.Hosts {
		if h == "" {
			return ErrNoHosts
		}
	}
	if p.Port < 1 || p.Port > 65535 {
		return ErrBadPort
	}
	return nil
}
