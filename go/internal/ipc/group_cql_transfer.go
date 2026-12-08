package ipc

import (
	"context"
	"errors"
	"html"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

// COPY and the file run (SOURCE). Both outlive the 3 minutes a call has, so
// each is a job of the session: the call answers at once and the job pushes
// what it has to say on the channels the page already listens on (pty:data for
// a COPY, cql:file:execute:data for a file run). A session has one job at a
// time; pty:stop-source-execution, pty:close and the end of the session's
// window cancel it. The files are only ever dialog grants, written in a
// statement or a run as 'grant:<token>': the page cannot name a path, and a
// COPY or a run that does is refused with a fixed text.

const (
	// copyTimeout and sourceTimeout bound a whole job, whatever its
	// statements do; each statement has the service's own timeout too.
	copyTimeout   = 35 * time.Minute
	sourceTimeout = time.Hour
	// stopWait is how long the stop button waits for a job to end: less than
	// the channel's own timeout, so the page always gets its answer.
	stopWait = 5 * time.Second
	// progressEvery, after progressDense lines, is how many progress lines of
	// a COPY are skipped for each one shown, so a long run goes on showing
	// a line now and then without filling the block.
	progressDense = 30
	progressEvery = 10
	// sourcePushEvery is the pause between progress events of a file run.
	sourcePushEvery = 200 * time.Millisecond
	// maxSourceErrors bounds the error list of one file run.
	maxSourceErrors = 200
)

// transferAPI is the part of cqlai.Transfer the handlers use.
type transferAPI interface {
	Copy(ctx context.Context, id string, req cqlai.CopyRequest) (cqlai.CopyResult, error)
	ReadSource(ctx context.Context, token string) ([]cqlai.Statement, error)
}

// cqlJob is the COPY or file run a session is running.
type cqlJob struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// startJob registers a job for the session, or reports that it has one. The
// returned finish ends the job; it must be called exactly once.
func (h *cqlHandlers) startJob(key cqlKey, timeout time.Duration) (context.Context, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.jobs == nil {
		h.jobs = map[cqlKey]*cqlJob{}
	}
	if _, busy := h.jobs[key]; busy {
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	j := &cqlJob{cancel: cancel, done: make(chan struct{})}
	h.jobs[key] = j
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			h.mu.Lock()
			if h.jobs[key] == j {
				delete(h.jobs, key)
			}
			h.mu.Unlock()
			cancel()
			close(j.done)
		})
	}, true
}

// stopJob cancels the session's job and waits, a little, for it to end. It
// reports whether there was one.
func (h *cqlHandlers) stopJob(key cqlKey) bool {
	h.mu.Lock()
	j := h.jobs[key]
	h.mu.Unlock()
	if j == nil {
		return false
	}
	j.cancel()
	select {
	case <-j.done:
	case <-time.After(stopWait):
	}
	return true
}

// cancelJob cancels the session's job without waiting.
func (h *cqlHandlers) cancelJob(key cqlKey) {
	h.mu.Lock()
	j := h.jobs[key]
	h.mu.Unlock()
	if j != nil {
		j.cancel()
	}
}

// transferText is what a failure of COPY or a file run is shown as.
func transferText(err error) string {
	if m := cqlai.MessageOf(err); m != "" {
		return m
	}
	if errors.Is(err, cqlai.ErrCanceled) {
		return "the run was stopped"
	}
	return failureText(err)
}

func (h *cqlHandlers) push(window, channel string, payload any) {
	if h.host != nil {
		_ = h.host.Push(window, channel, payload)
	}
}

// ---- COPY ----

func copyOutput(stmt string) cqlOutput {
	id, _, _ := tokens(stmt)
	// What follows COPY is a table name and a grant: nothing the block needs.
	return cqlOutput{Identifier: id}
}

func (h *cqlHandlers) copyCommand(c Call, p commandPayload, stmt string) (Result, error) {
	reply := func(o cqlOutput) (Result, error) {
		return dataAnswer(p.ID, dataReply{Output: o, BlockID: p.BlockID}), nil
	}
	s, ok := h.session(c, p.ID)
	if !ok {
		return reply(failedOutput(stmt, cqlai.ErrNotFound))
	}
	// A statement that is not a COPY this build reads is answered before a job
	// is made, with the same fixed texts.
	spec, err := cqlai.ParseCopy(stmt)
	if err != nil {
		out := copyOutput(stmt)
		out.Error, out.Code, out.AllCompleted = transferText(err), invalidCode, true
		return reply(out)
	}
	key := cqlKey{c.Window, p.ID}
	ctx, finish, ok := h.startJob(key, copyTimeout)
	if !ok {
		out := copyOutput(stmt)
		out.Error, out.AllCompleted = "another COPY or file run is still going on this session", true
		return reply(out)
	}
	go func() {
		defer func() {
			if recover() != nil {
				finish()
				out := copyOutput(stmt)
				out.Error, out.AllCompleted = "the COPY failed", true
				h.push(c.Window, "pty:data:"+p.ID, dataReply{Output: out, BlockID: p.BlockID})
			}
		}()
		pushed := 0
		progress := func(line string) {
			if pushed++; pushed > progressDense && pushed%progressEvery != 0 {
				return
			}
			out := copyOutput(stmt)
			out.Success = true
			out.Data = &cqlOutData{Rows: []orderedRow{}, Message: line}
			h.push(c.Window, "pty:data:"+p.ID, dataReply{Output: out, BlockID: p.BlockID})
		}
		// The page greys the work area out when a statement has said nothing for
		// a second and a half and only releases it after a paged result, so a
		// COPY says something at once, as cqlsh does.
		ks := spec.Keyspace
		if ks == "" {
			ks = s.keyspace
		}
		progress("Starting copy of " + ks + "." + spec.Table + ".")
		res, err := h.xfer.Copy(ctx, s.id, cqlai.CopyRequest{
			Statement: stmt, Keyspace: s.keyspace, Consistency: s.consistency, Progress: progress,
		})
		finish()
		out := copyOutput(stmt)
		out.AllCompleted = true
		if err != nil {
			out.Error, out.Code = transferText(err), invalidCode
		} else {
			// The page puts a message in the block as HTML, and the output of
			// COPY TO STDOUT is the table's own text.
			res.Output = html.EscapeString(res.Output)
			out.Success = true
			out.Data = &cqlOutData{Rows: []orderedRow{}, Message: res.Message()}
		}
		h.push(c.Window, "pty:data:"+p.ID, dataReply{Output: out, BlockID: p.BlockID})
	}()
	return Result{}, nil
}

// ---- the file run ----

type sourceEvent struct {
	Output  sourceOutput `json:"output"`
	BlockID string       `json:"blockID"`
}

type sourceOutput struct {
	Success          bool `json:"success"`
	IsComplete       bool `json:"isComplete"`
	Cancelled        bool `json:"cancelled"`
	StatementsTotal  int  `json:"statementsTotal"`
	StatementsRun    int  `json:"statementsRun"`
	StatementsFailed int  `json:"statementsFailed"`
	// Errors are the ones since the last event: the page adds each event's to
	// the list it shows.
	Errors []string `json:"errors"`
}

func sourceChannel(id string) string { return "cql:file:execute:data:" + id }

// sourceFailed ends a run that never started, with one error.
func sourceFailed(msg string) sourceOutput {
	return sourceOutput{IsComplete: true, StatementsFailed: 1, Errors: []string{html.EscapeString(msg)}}
}

func (h *cqlHandlers) sourceCommand(c Call, p commandPayload) (Result, error) {
	if h.xfer == nil {
		return sourceRefused(p.ID, p.BlockID), nil
	}
	key := cqlKey{c.Window, p.ID}
	emit := func(o sourceOutput) {
		h.push(c.Window, sourceChannel(p.ID), sourceEvent{Output: o, BlockID: p.BlockID})
	}
	fail := func(msg string) (Result, error) {
		emit(sourceFailed(msg))
		return Result{}, nil
	}
	if _, ok := h.session(c, p.ID); !ok {
		return fail("the connection is not open")
	}
	token, ok := cqlai.GrantRef(strings.TrimSpace(p.Cmd))
	if !ok {
		return fail("a file is chosen with the Execute file button, select it again")
	}
	ctx, finish, ok := h.startJob(key, sourceTimeout)
	if !ok {
		return fail("another COPY or file run is still going on this session")
	}
	go func() {
		defer func() {
			if recover() != nil {
				finish()
				emit(sourceFailed("the file run failed"))
			}
		}()
		out := h.runSource(ctx, c, p, token, emit)
		finish()
		emit(out)
	}()
	return Result{}, nil
}

// runSource runs the file's statements one by one, reporting as it goes, and
// returns the closing event.
func (h *cqlHandlers) runSource(ctx context.Context, c Call, p commandPayload, token string, emit func(sourceOutput)) sourceOutput {
	stmts, err := h.xfer.ReadSource(ctx, token)
	if err != nil {
		return sourceFailed(transferText(err))
	}
	out := sourceOutput{StatementsTotal: len(stmts), Errors: []string{}}
	if len(stmts) == 0 {
		out.Success, out.IsComplete = true, true
		return out
	}
	var pending []string // errors not yet sent
	dropped := 0
	last := time.Now()
	flush := func() {
		o := out
		o.Errors = pending
		if o.Errors == nil {
			o.Errors = []string{}
		}
		emit(o)
		pending = nil
		last = time.Now()
	}
	emit(out)
	listed := 0
	for i, st := range stmts {
		if ctx.Err() != nil {
			break
		}
		msg := h.sourceStatement(ctx, c, p, st)
		if ctx.Err() != nil && msg != "" {
			break // stopped in the middle of this statement: not its failure
		}
		out.StatementsRun++
		if msg != "" {
			out.StatementsFailed++
			if listed < maxSourceErrors {
				listed++
				pending = append(pending, html.EscapeString("Line "+strconv.Itoa(st.Line)+": "+capLine(msg)))
			} else {
				dropped++
			}
		}
		if msg != "" && p.StopOnError {
			out.IsComplete = true
			return withPending(out, moreErrors(pending, dropped))
		}
		if msg != "" || time.Since(last) >= sourcePushEvery || i == len(stmts)-1 {
			flush()
		}
	}
	out.IsComplete = true
	if ctx.Err() != nil {
		out.Cancelled = errors.Is(ctx.Err(), context.Canceled)
		if !out.Cancelled {
			pending = append(pending, "the file run took too long and was stopped")
		}
	}
	out.Success = out.StatementsFailed == 0 && ctx.Err() == nil
	return withPending(out, moreErrors(pending, dropped))
}

// sourceStatement runs one statement of a file and returns what is wrong with
// it, or "".
func (h *cqlHandlers) sourceStatement(ctx context.Context, c Call, p commandPayload, st cqlai.Statement) string {
	if st.Incomplete {
		return "the statement is not complete: no closing semicolon, or a string, comment or $$ body left open"
	}
	o := h.statementOutput(ctx, c, p, st.Text)
	if o.Success {
		return ""
	}
	msg := o.Error
	if msg == "" {
		msg = "the statement failed"
	}
	if o.Code != 0 {
		msg = "[" + strconv.Itoa(o.Code) + "]: " + msg
	}
	return msg
}

func moreErrors(pending []string, dropped int) []string {
	if dropped > 0 {
		pending = append(pending, strconv.Itoa(dropped)+" more errors are not listed")
	}
	return pending
}

func withPending(o sourceOutput, pending []string) sourceOutput {
	o.Errors = pending
	if o.Errors == nil {
		o.Errors = []string{}
	}
	return o
}

func capLine(s string) string {
	const max = 500
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && s[len(s)-1] >= 0x80 && s[len(s)-1] < 0xC0 {
		s = s[:len(s)-1]
	}
	return s + "..."
}
