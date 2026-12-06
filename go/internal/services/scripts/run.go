package scripts

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// Run runs the connection's programs of a phase, one after the other, and
// stops at the first that fails. It refuses when the connection is not
// enabled. A connection with no program in the phase runs none and succeeds.
// A failure is a *RunError.
func (m *Manager) Run(ctx context.Context, workspace, connection, phase string) (RunResult, error) {
	key, err := keyOf(workspace, connection)
	if err != nil || !validPhase(phase) {
		return RunResult{}, ErrInvalidInput
	}
	m.mu.Lock()
	s, err := m.load()
	if err != nil {
		m.mu.Unlock()
		return RunResult{}, err
	}
	r := s.Connections[key]
	if r != nil && len(*r.list(phase)) > 0 && !r.Enabled {
		m.mu.Unlock()
		return RunResult{}, ErrDisabled
	}
	if r == nil || len(*r.list(phase)) == 0 {
		m.mu.Unlock()
		return RunResult{}, nil
	}
	if m.running[key] {
		m.mu.Unlock()
		return RunResult{}, ErrBusy
	}
	m.running[key] = true
	list := append([]entry(nil), *r.list(phase)...)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.running, key)
		m.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(ctx, m.total)
	defer cancel()
	for i, e := range list {
		runErr := m.runOne(ctx, e)
		m.logRun(ctx, phase, i+1, len(list), runErr)
		if runErr != nil {
			runErr.Index, runErr.Count = i+1, len(list)
			return RunResult{Ran: i}, runErr
		}
	}
	return RunResult{Ran: len(list)}, nil
}

func (m *Manager) logRun(ctx context.Context, phase string, i, n int, err *RunError) {
	if m.log == nil {
		return
	}
	result, level := "ok", "info"
	if err != nil {
		result, level = Code(err), "error"
		if err.Status != 0 {
			result += fmt.Sprintf(" status %d", err.Status)
		}
	}
	_ = m.log.AddLog(context.WithoutCancel(ctx), level, fmt.Sprintf("Connection script, %s phase, %d of %d: %s", phase, i, n, result))
}

// Code is the short code of a run failure, as the page is told.
func Code(err error) string {
	switch {
	case errors.Is(err, ErrDisabled):
		return "script-disabled"
	case errors.Is(err, ErrChanged):
		return "script-changed"
	case errors.Is(err, ErrMissing):
		return "script-missing"
	case errors.Is(err, ErrRefused):
		return "script-refused"
	case errors.Is(err, ErrStart):
		return "script-start"
	case errors.Is(err, ErrFailed):
		return "script-failed"
	case errors.Is(err, ErrTimeout):
		return "script-timeout"
	case errors.Is(err, ErrOutputTooLarge):
		return "script-output"
	case errors.Is(err, ErrBusy):
		return "script-busy"
	}
	return "script-error"
}

// capWriter counts what is written and tells when the limit is passed. It
// keeps nothing: what a program prints is not used.
type capWriter struct {
	max      int64
	n        atomic.Int64
	exceeded atomic.Bool
	onExceed func()
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.n.Add(int64(len(p))) > w.max && w.exceeded.CompareAndSwap(false, true) {
		w.onExceed()
	}
	// Keep draining so the program is not blocked on a full pipe while it is
	// being stopped.
	return len(p), nil
}

// runOne checks and runs one approved file.
func (m *Manager) runOne(ctx context.Context, e entry) *RunError {
	sum, err := m.inspect(e.Path)
	switch {
	case err != nil:
		return &RunError{Err: err}
	case sum != e.SHA256:
		return &RunError{Err: ErrChanged}
	}

	runCtx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	w := &capWriter{max: m.maxOutput, onExceed: cancel}

	cmd := exec.CommandContext(runCtx, e.Path)
	cmd.Dir = filepath.Dir(e.Path)
	cmd.Env = m.cleanEnv()
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = waitDelay
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killTree(cmd) }

	if err := cmd.Start(); err != nil {
		// err is a *PathError that holds the path; it is not passed on.
		return &RunError{Err: ErrStart}
	}
	waitErr := cmd.Wait()

	switch {
	case w.exceeded.Load():
		return &RunError{Err: ErrOutputTooLarge}
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return &RunError{Err: ErrTimeout}
	case ctx.Err() != nil:
		return &RunError{Err: ctx.Err()}
	}
	if waitErr == nil {
		return nil
	}
	// A program that started something which kept its output open has
	// finished; only the pipe was held.
	if errors.Is(waitErr, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return nil
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		return &RunError{Err: ErrFailed, Status: ee.ExitCode()}
	}
	return &RunError{Err: ErrFailed}
}

// cleanEnv builds the environment of a program from the allowlist.
func (m *Manager) cleanEnv() []string {
	allowed := unixEnv
	if m.goos == "windows" {
		allowed = windowsEnv
	}
	out := make([]string, 0, len(allowed)+2)
	for _, kv := range m.environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			continue
		}
		for _, a := range allowed {
			if a == name || (m.goos == "windows" && strings.EqualFold(a, name)) || (strings.HasSuffix(a, "*") && len(name) > len(a)-1 && strings.HasPrefix(name, a[:len(a)-1])) {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}

var (
	unixEnv    = []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_*", "TZ", "TMPDIR"}
	windowsEnv = []string{"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "TEMP", "TMP", "USERPROFILE", "USERNAME"}
)
