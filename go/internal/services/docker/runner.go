package docker

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Command is one process to run. There is never a shell: Path is an absolute
// executable and Args its arguments.
type Command struct {
	Path string
	Args []string
	// Dir is the working directory.
	Dir string
	// Env is the whole environment of the process.
	Env []string
	// MaxOutput caps the bytes of combined stdout and stderr that are kept.
	MaxOutput int
}

// Output is what a finished process left.
type Output struct {
	// Data is the combined stdout and stderr, at most MaxOutput bytes (the
	// last ones when the output was longer).
	Data      []byte
	Truncated bool
	// ExitCode is the exit status; it is meaningful when Run returned nil.
	ExitCode int
}

// Runner starts a process and waits for it. It must kill the process and its
// children when ctx ends, and return ctx's error then. A process that ran and
// exited with a failure status is not an error: it sets ExitCode.
type Runner interface {
	Run(ctx context.Context, c Command) (Output, error)
}

// ExecRunner is the Runner that starts real processes. On Unix the child
// leads its own process group; on Windows it is put in a job object. In both
// the whole tree is killed when the context ends.
type ExecRunner struct{}

const waitDelay = 5 * time.Second

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, c Command) (Output, error) {
	if !filepath.IsAbs(c.Path) {
		return Output{}, ErrRun
	}
	if err := ctx.Err(); err != nil {
		return Output{}, err
	}
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = c.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	w := newCapWriter(c.MaxOutput)
	// The same writer for both streams makes os/exec use one pipe and one
	// copying goroutine, which keeps draining after the cap is reached so
	// the child never blocks on a full pipe.
	cmd.Stdout = w
	cmd.Stderr = w
	g := newGroup()
	defer g.close()
	g.configure(cmd)
	cmd.Cancel = func() error {
		g.kill(cmd)
		return nil
	}
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		return Output{}, ErrRun
	}
	if err := g.attach(cmd); err != nil {
		g.kill(cmd)
		_ = cmd.Wait()
		return Output{}, ErrRun
	}
	err := cmd.Wait()
	if cerr := ctx.Err(); cerr != nil {
		return Output{}, cerr
	}
	out := Output{Data: w.bytes(), Truncated: w.truncated}
	var ee *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
	case errors.As(err, &ee):
		out.ExitCode = ee.ExitCode()
	default:
		return Output{}, ErrRun
	}
	return out, nil
}

// capWriter keeps the last max bytes written to it and accepts everything.
type capWriter struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func newCapWriter(max int) *capWriter {
	if max <= 0 {
		max = 64 << 10
	}
	return &capWriter{max: max}
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	if len(w.buf) > 2*w.max {
		w.buf = bytes.Clone(w.buf[len(w.buf)-w.max:])
		w.truncated = true
	}
	return len(p), nil
}

func (w *capWriter) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > w.max {
		w.buf = bytes.Clone(w.buf[len(w.buf)-w.max:])
		w.truncated = true
	}
	return w.buf
}
