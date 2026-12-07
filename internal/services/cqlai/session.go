package cqlai

import (
	"context"
	"sync"
	"time"
)

type cursor struct {
	req PageRequest // PageState is where the next page starts
	gen uint64      // generation of the session when it was made
}

// session is an open Session and the per-session state around it: the gate
// that serialises calls, the running call's cancel, and the cursors.
type session struct {
	id      string
	s       Session
	version string
	limits  Limits

	mu     sync.Mutex
	closed bool
	busy   bool
	// closeWhenIdle is set by shutdown while a call (running or abandoned)
	// still owns the driver session: that call closes it when the driver
	// returns, before the gate opens, so Close never overlaps a driver call.
	closeWhenIdle bool
	cancel        context.CancelCauseFunc // of the running call
	cursors       map[string]cursor
	order         []string // cursor IDs, oldest first
	// gen counts the keyspace changes; a cursor made under an older
	// generation is not valid any more.
	gen uint64

	// ai is the session's assistant for the AI query mode, built on first use.
	ai sessionAI
}

func newSession(id string, s Session, l Limits) *session {
	return &session{id: id, s: s, version: s.Version(), limits: l, cursors: make(map[string]cursor)}
}

func (ss *session) isBusy() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.busy
}

// begin takes the gate and returns the context of the call, the function that
// releases the gate and the one that frees the context's resources (run it
// after the result is handed over, since it ends the context).
func (ss *session) begin(parent context.Context, timeout time.Duration) (context.Context, func(), func(), error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed {
		return nil, nil, nil, ErrNotFound
	}
	if ss.busy {
		return nil, nil, nil, ErrBusy
	}
	base, cancelCause := context.WithCancelCause(parent)
	cctx, cancelT := context.WithTimeoutCause(base, timeout, ErrTimeout)
	ss.busy = true
	ss.cancel = cancelCause
	release := func() {
		ss.mu.Lock()
		ss.busy = false
		ss.cancel = nil
		closeNow := ss.closeWhenIdle
		ss.closeWhenIdle = false
		ss.mu.Unlock()
		if closeNow {
			// Shut down after closeIfFlagged ran; the call is over and
			// nothing else can begin on the session (closed is set).
			ss.closeDriver()
		}
	}
	stop := func() {
		cancelT()
		cancelCause(context.Canceled)
	}
	return cctx, release, stop, nil
}

// cancelRunning aborts the running call; it reports whether there was one.
func (ss *session) cancelRunning() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.cancel == nil {
		return false
	}
	ss.cancel(ErrCanceled)
	return true
}

// shutdown aborts the running call and closes the driver session once. The
// call, if any, is not waited for, but the driver session is not closed under
// it either (a call that returns late may still be assigning to it, as the
// keyspace switch does): the call's goroutine closes it when the driver
// returns, and shutdown closes it itself only when no call is running.
func (ss *session) shutdown() {
	ss.mu.Lock()
	if ss.closed {
		ss.mu.Unlock()
		return
	}
	ss.closed = true
	if ss.cancel != nil {
		ss.cancel(ErrCanceled)
	}
	ss.cursors = nil
	ss.order = nil
	closeNow := !ss.busy
	ss.closeWhenIdle = !closeNow
	ss.mu.Unlock()
	if closeNow {
		ss.closeDriver()
	}
}

// closeDriver closes the driver session. A panic in the driver's Close is
// contained: this runs on goroutines nobody recovers for.
func (ss *session) closeDriver() {
	defer func() { _ = recover() }()
	ss.s.Close()
}

// closeIfFlagged closes the driver session if shutdown ran while the call was
// in progress. The call runs it as soon as the driver returns, while it still
// holds the gate and its call slot.
func (ss *session) closeIfFlagged() {
	ss.mu.Lock()
	closeNow := ss.closeWhenIdle
	ss.closeWhenIdle = false
	ss.mu.Unlock()
	if closeNow {
		ss.closeDriver()
	}
}

// generation returns the current cursor generation.
func (ss *session) generation() uint64 {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.gen
}

// dropCursors forgets every cursor and starts a new generation: a cursor
// holds an unqualified statement and a page state of the old keyspace.
func (ss *session) dropCursors() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.gen++
	if ss.closed {
		return
	}
	ss.cursors = make(map[string]cursor)
	ss.order = nil
}

func (ss *session) putCursor(c cursor) (string, error) {
	id, err := newID()
	if err != nil {
		return "", err
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed {
		return "", ErrNotFound
	}
	if c.gen != ss.gen {
		// The keyspace changed while the page was being read.
		return "", ErrCanceled
	}
	for len(ss.order) >= ss.limits.MaxCursors {
		delete(ss.cursors, ss.order[0])
		ss.order = ss.order[1:]
	}
	ss.cursors[id] = c
	ss.order = append(ss.order, id)
	return id, nil
}

// restoreCursor puts back a cursor takeCursor removed, if the session is
// still open and the cursor has not been evicted by newer ones.
func (ss *session) restoreCursor(id string, c cursor) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed || c.gen != ss.gen {
		return
	}
	for len(ss.order) >= ss.limits.MaxCursors {
		delete(ss.cursors, ss.order[0])
		ss.order = ss.order[1:]
	}
	ss.cursors[id] = c
	ss.order = append(ss.order, id)
}

// takeCursor removes and returns a cursor: each is good for one NextPage.
func (ss *session) takeCursor(id string) (cursor, bool) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	c, ok := ss.cursors[id]
	if !ok {
		return cursor{}, false
	}
	delete(ss.cursors, id)
	for i, o := range ss.order {
		if o == id {
			ss.order = append(ss.order[:i], ss.order[i+1:]...)
			break
		}
	}
	return c, true
}

// call runs fn on its own goroutine under the session's gate and one of the
// Manager's call slots, and waits for it or for the end of ctx. When ctx ends
// first the goroutine is left to finish: it holds its slot and the gate until
// the driver returns, so abandoned calls stay bounded and never overlap the
// next one. fn's panic becomes ErrExecute.
func call[T any](m *Manager, ctx context.Context, ss *session, timeout time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	cctx, release, stop, err := ss.begin(ctx, timeout)
	if err != nil {
		return zero, err
	}
	select {
	case m.calls <- struct{}{}:
	default:
		release()
		stop()
		return zero, ErrBusy
	}
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var r result
		func() {
			defer func() {
				if recover() != nil {
					r = result{err: ErrExecute}
				}
			}()
			r.v, r.err = fn(cctx)
		}()
		// Decided before release cancels cctx.
		if r.err != nil && cctx.Err() != nil {
			r.err = mapCtx(cctx, ctx, r.err)
		}
		// A session shut down while this call ran is closed now that the
		// driver has returned, before the call gives up its slot and the gate.
		ss.closeIfFlagged()
		<-m.calls
		release()
		ch <- r
		stop()
	}()

	select {
	case r := <-ch:
		return r.v, r.err
	case <-cctx.Done():
		// The result is sent before stop ends the context, so a result that
		// is there wins over the context that ended after it.
		select {
		case r := <-ch:
			return r.v, r.err
		default:
		}
		return zero, mapCtx(cctx, ctx, nil)
	}
}
