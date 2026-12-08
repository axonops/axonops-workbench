package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Kind is how the renderer calls a channel.
type Kind uint8

const (
	// KindSend is ipcRenderer.send: no return value. The replies a handler
	// returns are delivered to the calling window's own listeners.
	KindSend Kind = iota + 1
	// KindInvoke is ipcRenderer.invoke: the handler's Value is the result.
	KindInvoke
)

func (k Kind) String() string {
	switch k {
	case KindSend:
		return "send"
	case KindInvoke:
		return "invoke"
	}
	return "unknown"
}

// Defaults for entries that do not set their own.
const (
	DefaultTimeout    = 30 * time.Second
	DefaultMaxPayload = 1 << 20
)

// AnyWindow in Spec.Windows marks a channel every window may call. Making it
// an explicit marker means a channel cannot be open to all windows by leaving
// the field out.
const AnyWindow = "*"

// HostTarget is the prefix of a Target that names Go code in the application
// shell (window control, lifecycle) instead of a bound service method.
const HostTarget = "host:"

// Spec describes one channel.
type Spec struct {
	// Channel is the exact channel name the renderer uses.
	Channel string
	Kind    Kind
	// Targets name what the handler calls: "<package>.Service.<Method>" for
	// a bound service method (checked against the real types by the tests),
	// or "host:<what>" for the application shell.
	Targets []string
	// Replies lists the channels the handler answers on (a "*" stands for
	// the part the renderer chooses, such as a request ID) and the channels
	// it pushes to windows. They are what the coverage test checks the
	// renderer's listeners against.
	Replies []string
	// Windows names the windows that may call the channel. It is never empty:
	// a channel any window may call says so with AnyWindow.
	Windows []string
	// Timeout bounds the handler. Zero means DefaultTimeout. Channels that
	// wait for a person or the network set their own.
	Timeout time.Duration
	// MaxPayload is the largest accepted payload in bytes. Zero means
	// DefaultMaxPayload.
	MaxPayload int
	// Note says what the handler does differently from the Electron channel
	// or does not do yet. It is shown in the status table.
	Note string
}

// Reply is a message for the calling window's listeners.
type Reply struct {
	Channel string `json:"channel"`
	Payload any    `json:"payload"`
}

// Result is what a handler produces.
type Result struct {
	// Value is the return value of an invoke.
	Value any
	// Replies are dispatched to the caller's listeners after a send.
	Replies []Reply
}

// Call is what a handler knows about the request.
type Call struct {
	Channel string
	// Window is the name of the calling window, as seen by the host, or ""
	// when it is not known.
	Window string
}

// Entry is a registered channel. Make one with Handle.
type Entry struct {
	spec Spec
	run  func(ctx context.Context, c Call, raw json.RawMessage) (Result, error)
}

// Spec returns the entry's description.
func (e Entry) Spec() Spec { return e.spec }

// Handle makes an entry whose payload is decoded strictly into P: unknown
// fields, trailing data and a wrong type are errors. A handler that takes no
// payload uses None.
func Handle[P any](spec Spec, fn func(ctx context.Context, c Call, p P) (Result, error)) Entry {
	return Entry{
		spec: spec,
		run: func(ctx context.Context, c Call, raw json.RawMessage) (Result, error) {
			var p P
			if err := decodeStrict(raw, &p); err != nil {
				return Result{}, err
			}
			return fn(ctx, c, p)
		},
	}
}

// None is the payload type of a channel that carries nothing. The renderer
// may send undefined or null.
type None struct{}

// Errors returned by the bound Service. They carry no payload content.
var (
	// ErrUnknownChannel is returned for a channel with no registry entry, or
	// one called the wrong way (invoke on a send channel, or the reverse).
	ErrUnknownChannel = errors.New("ipc: unknown channel")
	// ErrPayloadTooLarge is returned when the payload exceeds the entry's cap.
	ErrPayloadTooLarge = errors.New("ipc: payload too large")
	// ErrBadPayload is returned when the payload does not decode strictly
	// into the shape the channel takes.
	ErrBadPayload = errors.New("ipc: invalid payload")
	// ErrTimeout is returned when the handler did not finish in time.
	ErrTimeout = errors.New("ipc: call timed out")
	// ErrForbiddenWindow is returned when the calling window may not use the
	// channel.
	ErrForbiddenWindow = errors.New("ipc: channel not available to this window")
)

// Group builds the entries of one channel group.
type Group func(d *Deps) []Entry

var (
	groupsMu sync.Mutex
	groups   = map[string]Group{}
)

// RegisterGroup adds a channel group under a name. Group files call it from
// init. It panics on a duplicate name, which is a programming error found at
// start-up.
func RegisterGroup(name string, g Group) {
	groupsMu.Lock()
	defer groupsMu.Unlock()
	if _, dup := groups[name]; dup {
		panic("ipc: duplicate group " + name)
	}
	groups[name] = g
}

func groupNames() []string {
	groupsMu.Lock()
	defer groupsMu.Unlock()
	names := make([]string, 0, len(groups))
	for n := range groups {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Registry maps channel names to entries.
type Registry struct {
	entries map[string]Entry
}

// NewRegistry builds a registry from the registered groups.
func NewRegistry(d *Deps) (*Registry, error) {
	var all []Entry
	for _, n := range groupNames() {
		groupsMu.Lock()
		g := groups[n]
		groupsMu.Unlock()
		all = append(all, g(d)...)
	}
	return NewRegistryFrom(all...)
}

// NewRegistryFrom builds a registry from entries, checking each one.
func NewRegistryFrom(entries ...Entry) (*Registry, error) {
	r := &Registry{entries: make(map[string]Entry, len(entries))}
	for _, e := range entries {
		s := e.spec
		switch {
		case s.Channel == "" || strings.Contains(s.Channel, "*"):
			return nil, fmt.Errorf("ipc: bad channel name %q", s.Channel)
		case s.Kind != KindSend && s.Kind != KindInvoke:
			return nil, fmt.Errorf("ipc: channel %q has no kind", s.Channel)
		case len(s.Targets) == 0:
			return nil, fmt.Errorf("ipc: channel %q names no target", s.Channel)
		case e.run == nil:
			return nil, fmt.Errorf("ipc: channel %q has no handler", s.Channel)
		case len(s.Windows) == 0 || contains(s.Windows, ""):
			return nil, fmt.Errorf("ipc: channel %q names no window (use AnyWindow for all)", s.Channel)
		case len(s.Windows) > 1 && contains(s.Windows, AnyWindow):
			return nil, fmt.Errorf("ipc: channel %q mixes AnyWindow with named windows", s.Channel)
		}
		if _, dup := r.entries[s.Channel]; dup {
			return nil, fmt.Errorf("ipc: channel %q registered twice", s.Channel)
		}
		r.entries[s.Channel] = e
	}
	return r, nil
}

// Specs returns every registered spec, ordered by channel.
func (r *Registry) Specs() []Spec {
	out := make([]Spec, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out
}

func (r *Registry) lookup(channel string, kind Kind) (Entry, error) {
	e, ok := r.entries[channel]
	if !ok || e.spec.Kind != kind {
		return Entry{}, ErrUnknownChannel
	}
	return e, nil
}

// ErrHandlerPanic is returned when a handler panicked. It never carries the
// panic value, which may hold payload content.
var ErrHandlerPanic = errors.New("ipc: handler failed")

// exec applies the entry's limits and calls its handler. A panic in the
// handler is turned into ErrHandlerPanic so one bad payload cannot take the
// process down.
func (e Entry) exec(ctx context.Context, c Call, raw json.RawMessage) (res Result, err error) {
	defer func() {
		if recover() != nil {
			res, err = Result{}, ErrHandlerPanic
		}
	}()
	max := e.spec.MaxPayload
	if max <= 0 {
		max = DefaultMaxPayload
	}
	if len(raw) > max {
		return Result{}, ErrPayloadTooLarge
	}
	// A window that shows a remote page (webview:open) may call nothing, not
	// even a channel open to every window.
	if strings.HasPrefix(c.Window, WebviewWindowPrefix) {
		return Result{}, ErrForbiddenWindow
	}
	if !contains(e.spec.Windows, AnyWindow) && !contains(e.spec.Windows, c.Window) {
		return Result{}, ErrForbiddenWindow
	}
	d := e.spec.Timeout
	if d <= 0 {
		d = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	res, err = e.run(ctx, c, raw)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Result{}, ErrTimeout
		}
		return Result{}, err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{}, ErrTimeout
	}
	return res, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
