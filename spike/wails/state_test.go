package main

import (
	"testing"

	"github.com/axonops/axonops-workbench/spike/wails/internal/probe"
)

func TestExitCode(t *testing.T) {
	tests := []struct {
		name string
		do   func(*state)
		want int
	}{
		{"nothing reported", func(*state) {}, 0},
		{"timeout without report", func(s *state) { s.markTimeout() }, 1},
		{"all pass or skip", func(s *state) { s.setReported(probe.Summary{Pass: 3, Skip: 1}) }, 0},
		{"a failure", func(s *state) { s.setReported(probe.Summary{Pass: 3, Fail: 1}) }, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s state
			tt.do(&s)
			if got := s.exitCode(); got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}
