package ipc

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/scripts"
)

// Programs that run before a saved connection connects and after it
// disconnects (Electron's script:run, which ran a path from cqlsh.rc through a
// shell). None of these channels takes or returns a path: a program is added
// with an open-file dialog grant, named by an ID this build made, and run by
// the IDs of its connection and a phase.
//
//	scripts:list    {workspaceID, connectionID}                 -> {enabled, pre, post}
//	scripts:add     {workspaceID, connectionID, phase, grant}   -> {enabled, pre, post}
//	scripts:remove  {workspaceID, connectionID, phase, id}      -> {enabled, pre, post}
//	scripts:enable  {workspaceID, connectionID, enabled}        -> {enabled, pre, post}
//	scripts:run     {workspaceID, connectionID, phase}          -> {ok, ran, code, index, count, status}
//
// Switching on shows a native box naming the programs; only a yes in that box
// does it.
const (
	ScriptsList   = "scripts:list"
	ScriptsAdd    = "scripts:add"
	ScriptsRemove = "scripts:remove"
	ScriptsEnable = "scripts:enable"
	ScriptsRun    = "scripts:run"

	scriptsMaxPayload = 1 << 10
	scriptsAskTimeout = 3 * time.Minute
	scriptsRunTimeout = scripts.DefaultTotal + 30*time.Second
)

func init() { RegisterGroup("scripts", scriptsGroup) }

// scriptsAPI is the part of scripts.Service the channels use.
type scriptsAPI interface {
	List(ctx context.Context, workspace, connection string) (scripts.Config, error)
	Add(ctx context.Context, workspace, connection, phase, grant string) (scripts.Config, error)
	Remove(ctx context.Context, workspace, connection, phase, id string) (scripts.Config, error)
	SetEnabled(ctx context.Context, window, workspace, connection string, on bool) (scripts.Config, error)
	Run(ctx context.Context, workspace, connection, phase string) (scripts.RunResult, error)
}

type scriptsConn struct {
	WorkspaceID  string `json:"workspaceID"`
	ConnectionID string `json:"connectionID"`
}

type scriptsAddPayload struct {
	scriptsConn
	Phase string `json:"phase"`
	Grant string `json:"grant"`
}

type scriptsRemovePayload struct {
	scriptsConn
	Phase string `json:"phase"`
	ID    string `json:"id"`
}

type scriptsEnablePayload struct {
	scriptsConn
	Enabled bool `json:"enabled"`
}

type scriptsRunPayload struct {
	scriptsConn
	Phase string `json:"phase"`
}

// scriptsRunReply is what a run answers: a failure is a value with a fixed
// code, not an error, so the page can say which program failed. Nothing in it
// comes from the program.
type scriptsRunReply struct {
	OK     bool   `json:"ok"`
	Ran    int    `json:"ran"`
	Code   string `json:"code,omitempty"`
	Index  int    `json:"index,omitempty"`
	Count  int    `json:"count,omitempty"`
	Status int    `json:"status,omitempty"`
}

func scriptsGroup(d *Deps) []Entry {
	// A nil service pointer in an interface is not a nil interface.
	if d.Scripts == nil {
		return scriptsEntries(nil)
	}
	return scriptsEntries(d.Scripts)
}

var errScriptsUnavailable = errors.New("ipc: scripts unavailable")

// scriptsErr keeps the page's view of an error to the fixed texts of this
// layer and of the scripts package, none of which holds a path.
func scriptsErr(err error) error {
	if errors.Is(err, scripts.ErrInvalidInput) {
		return ErrBadPayload
	}
	return err
}

func scriptsEntries(svc scriptsAPI) []Entry {
	conn := func(c scriptsConn) bool { return c.WorkspaceID != "" && c.ConnectionID != "" }
	return []Entry{
		Handle(Spec{
			Channel: ScriptsList, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: scriptsMaxPayload,
			Targets: []string{"scripts.Service.List"},
			Note:    "the programs of a saved connection by base name and ID, with a status (ok, missing, changed, refused), and whether they are enabled",
		}, func(ctx context.Context, _ Call, p scriptsConn) (Result, error) {
			if svc == nil {
				return Result{}, errScriptsUnavailable
			}
			if !conn(p) {
				return Result{}, ErrBadPayload
			}
			cfg, err := svc.List(ctx, p.WorkspaceID, p.ConnectionID)
			return Result{Value: cfg}, scriptsErr(err)
		}),
		Handle(Spec{
			Channel: ScriptsAdd, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: scriptsMaxPayload,
			Targets: []string{"scripts.Service.Add"},
			Note: "adds the file an open-file dialog grant stands for (the grant is used up) to the pre or post phase of a saved connection; " +
				"it must be an executable regular file outside the app's own folders. The connection is switched off",
		}, func(ctx context.Context, _ Call, p scriptsAddPayload) (Result, error) {
			if svc == nil {
				return Result{}, errScriptsUnavailable
			}
			if !conn(p.scriptsConn) || !isGrantToken(p.Grant) {
				return Result{}, ErrBadPayload
			}
			cfg, err := svc.Add(ctx, p.WorkspaceID, p.ConnectionID, p.Phase, p.Grant)
			return Result{Value: cfg}, scriptsErr(err)
		}),
		Handle(Spec{
			Channel: ScriptsRemove, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: scriptsMaxPayload,
			Targets: []string{"scripts.Service.Remove"},
			Note:    "removes a program by the ID the list gave; the connection is switched off",
		}, func(ctx context.Context, _ Call, p scriptsRemovePayload) (Result, error) {
			if svc == nil {
				return Result{}, errScriptsUnavailable
			}
			if !conn(p.scriptsConn) {
				return Result{}, ErrBadPayload
			}
			cfg, err := svc.Remove(ctx, p.WorkspaceID, p.ConnectionID, p.Phase, p.ID)
			return Result{Value: cfg}, scriptsErr(err)
		}),
		Handle(Spec{
			Channel: ScriptsEnable, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: scriptsMaxPayload,
			Timeout: scriptsAskTimeout, Targets: []string{"scripts.Service.SetEnabled"},
			Note: "switching on shows a native box that names the programs and answers with the state after it; a no, or no answer, leaves them off. " +
				"Switching off asks nothing",
		}, func(ctx context.Context, c Call, p scriptsEnablePayload) (Result, error) {
			if svc == nil {
				return Result{}, errScriptsUnavailable
			}
			if !conn(p.scriptsConn) {
				return Result{}, ErrBadPayload
			}
			cfg, err := svc.SetEnabled(ctx, c.Window, p.WorkspaceID, p.ConnectionID, p.Enabled)
			return Result{Value: cfg}, scriptsErr(err)
		}),
		Handle(Spec{
			Channel: ScriptsRun, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: scriptsMaxPayload,
			Timeout: scriptsRunTimeout, Targets: []string{"scripts.Service.Run"},
			Note: "runs the approved programs of the phase one after the other (no arguments, no shell, minimal environment, time and output limits) " +
				"and stops at the first failure. A failure is answered as {ok:false, code} with a fixed code, never the program's output or a path",
		}, func(ctx context.Context, _ Call, p scriptsRunPayload) (Result, error) {
			if svc == nil {
				return Result{}, errScriptsUnavailable
			}
			if !conn(p.scriptsConn) {
				return Result{}, ErrBadPayload
			}
			res, err := svc.Run(ctx, p.WorkspaceID, p.ConnectionID, p.Phase)
			if err == nil {
				return Result{Value: scriptsRunReply{OK: true, Ran: res.Ran}}, nil
			}
			if errors.Is(err, scripts.ErrInvalidInput) {
				return Result{}, ErrBadPayload
			}
			if cerr := ctx.Err(); cerr != nil {
				return Result{}, cerr
			}
			reply := scriptsRunReply{Ran: res.Ran, Code: scripts.Code(err)}
			var re *scripts.RunError
			if errors.As(err, &re) {
				reply.Index, reply.Count, reply.Status = re.Index, re.Count, re.Status
			}
			if reply.Code == "script-error" {
				reply.Code = "script-failed"
			}
			return Result{Value: reply}, nil
		}),
	}
}

// NewConfirmer returns what asks the person before a connection's programs
// are enabled: a native box over the window, with Go's own text. One box per
// window; no answer (the box dismissed, or the call over) is a no.
func NewConfirmer(h Host) scripts.Confirmer {
	return &boxConfirmer{h: h, open: map[string]bool{}}
}

type boxConfirmer struct {
	h    Host
	mu   sync.Mutex
	open map[string]bool
}

func (b *boxConfirmer) Confirm(ctx context.Context, window string, p scripts.Prompt) (bool, error) {
	if b.h == nil || window == "" {
		return false, errScriptsUnavailable
	}
	b.mu.Lock()
	if b.open[window] {
		b.mu.Unlock()
		return false, ErrBox
	}
	b.open[window] = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.open, window)
		b.mu.Unlock()
	}()

	// The safe button is first.
	answer := make(chan int, 1)
	err := b.h.ShowMessageBox(window, MessageBox{Kind: "warning", Title: p.Title, Message: p.Message, Buttons: []string{p.Cancel, p.Allow}}, func(i int) {
		select {
		case answer <- i:
		default:
		}
	})
	if err != nil {
		return false, ErrBox
	}
	select {
	case i := <-answer:
		return i == 1, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
