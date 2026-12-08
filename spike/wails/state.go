package main

import (
	"sync"

	"github.com/axonops/axonops-workbench/spike/wails/internal/probe"
)

type state struct {
	mu       sync.Mutex
	done     bool
	timedOut bool
	sum      probe.Summary
}

func (s *state) setReported(sum probe.Summary) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done, s.sum = true, sum
}

func (s *state) markTimeout() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timedOut = true
}

func (s *state) reported() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done
}

// exitCode is 0 only when a report arrived with no failed checks.
func (s *state) exitCode() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timedOut && !s.done {
		return 1
	}
	if s.sum.Fail > 0 {
		return 1
	}
	return 0
}
