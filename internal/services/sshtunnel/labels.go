package sshtunnel

import (
	"context"
	"time"
	"unicode"
	"unicode/utf8"
)

// Labels are names an owner gives the tunnels it opens, so that it can speak of
// one before the Manager's ID for it exists (a creation still under way),
// rename it when the owner's own name for the thing changes, and end it. They
// are for Go code that calls the Manager directly: Service, which the webview
// can call, has no label and no method that takes one, so a page can only
// reach a tunnel through whatever that Go code lets it name. The owner
// scopes labels itself (the IPC layer puts the calling window in front), as
// the Manager does not know who is asking.
//
// A label is text of up to 160 bytes without control characters, and one
// tunnel holds one label at a time.
const (
	maxLabel  = 160
	maxQueued = 64
	queueTTL  = 10 * time.Minute
)

func validLabel(s string) bool {
	if s == "" || len(s) > maxLabel || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// OpenLabeled is Open for a tunnel that carries a label. It fails with
// ErrTerminated when the label was queued by Terminate before the call, and
// with ErrInvalidRequest when the label is malformed or already on a tunnel.
func (m *Manager) OpenLabeled(ctx context.Context, label string, req OpenRequest) (OpenResult, error) {
	if !validLabel(label) {
		return OpenResult{}, ErrInvalidRequest
	}
	return m.open(ctx, label, req)
}

// Relabel moves a label to a new name. It reports whether there was a tunnel
// with the old label and the new one was free and valid; otherwise nothing
// changes.
func (m *Manager) Relabel(oldLabel, newLabel string) bool {
	if !validLabel(oldLabel) || !validLabel(newLabel) || oldLabel == newLabel {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.labels[oldLabel]
	if !ok {
		return false
	}
	if _, taken := m.labels[newLabel]; taken {
		return false
	}
	e := m.entries[id]
	if e == nil {
		return false
	}
	delete(m.labels, oldLabel)
	m.labels[newLabel] = id
	e.label = newLabel
	return true
}

// Terminate ends the tunnel with the label: a creation still connecting is
// aborted (its Open fails with ErrTerminated), an open tunnel is closed. When
// no tunnel has the label yet, the label is remembered for ten minutes (up to
// 64 of them) so that a creation that starts after the request is ended at
// once instead of being left open; this is what Electron's close queue did. It
// reports whether it ended a tunnel or queued the label.
func (m *Manager) Terminate(label string) bool {
	if !validLabel(label) {
		return false
	}
	m.mu.Lock()
	id, ok := m.labels[label]
	if !ok {
		queued := m.queueLabel(label)
		m.mu.Unlock()
		return queued
	}
	e := m.drop(id)
	if e == nil {
		m.mu.Unlock()
		return false
	}
	e.terminated = true
	m.mu.Unlock()
	m.stop(e)
	return true
}

// abortReason is the error of a creation that was cut short: Terminate's
// when it was that, the Manager's being closed otherwise.
func (m *Manager) abortReason(e *entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.terminated {
		return ErrTerminated
	}
	return ErrClosed
}

// queueLabel remembers a label whose creation has not started. The caller
// holds mu.
func (m *Manager) queueLabel(label string) bool {
	now := m.now()
	for l, at := range m.queued {
		if now.Sub(at) > queueTTL {
			delete(m.queued, l)
		}
	}
	if _, dup := m.queued[label]; !dup && len(m.queued) >= maxQueued {
		return false
	}
	m.queued[label] = now
	return true
}

// takeQueued reports whether the label was queued, and forgets it. The caller
// holds mu.
func (m *Manager) takeQueued(label string) bool {
	at, ok := m.queued[label]
	if !ok {
		return false
	}
	delete(m.queued, label)
	return m.now().Sub(at) <= queueTTL
}
