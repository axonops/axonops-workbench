package ipc

import (
	"context"
)

// What is left of the SSH tunnel channels after ssh-tunnel:create (not needed:
// the Go build opens a connection's tunnel inside pty:test-connection and
// pty:create) and ssh-tunnel:close (see group_cql.go):
//
//	ssh-tunnel:update {oldID, newID}  the page's ID for a tunnel's owner changed
//	ssh-tunnel:terminate <id>         end the creation or the tunnel of an ID
//
// The page's IDs are the ones the tests and sessions already use (the test's
// process ID, the session's connection ID); the tunnel manager holds them as
// labels, in front of which the calling window is put, so a window reaches
// only its own. An ID that names nothing is not an error and is not told
// apart from one that does: an answer never says whether a tunnel existed.
//
// Electron also sent ssh-tunnel:close:queue from the main process to its
// hidden window to close a tunnel whose creation was ended too early. No page
// sends it. Terminate does the same inside the manager: an ID whose creation
// has not started is remembered, and a creation that starts under it is ended
// at once.
const (
	SSHTunnelUpdate    = "ssh-tunnel:update"
	SSHTunnelTerminate = "ssh-tunnel:terminate"
)

type tunnelUpdatePayload struct {
	OldID string `json:"oldID"`
	NewID string `json:"newID"`
}

// tunnelTerminated is the answer Electron's main process gave on the
// creation's own result channel.
type tunnelTerminated struct {
	Object     any    `json:"object"`
	Port       int    `json:"port"`
	Error      string `json:"error"`
	Terminated bool   `json:"terminated"`
	RequestID  string `json:"requestID"`
}

func init() { RegisterGroup("sshtunnel", sshTunnelGroup) }

func sshTunnelGroup(d *Deps) []Entry {
	// A nil pointer in an interface is not a nil interface.
	if d.TunnelLabels == nil {
		return sshTunnelEntries(nil)
	}
	return sshTunnelEntries(d.TunnelLabels)
}

func sshTunnelEntries(labels TunnelLabels) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: SSHTunnelUpdate, Kind: KindSend, Windows: []string{WindowMain}, MaxPayload: 1 << 10,
			Targets: []string{HostTarget + "tunnels"},
			Note:    "renames the owner ID of a tunnel of this window; an unknown ID or a name already in use does nothing",
		}, func(_ context.Context, c Call, p tunnelUpdatePayload) (Result, error) {
			if !cqlIDRe.MatchString(p.OldID) || !cqlIDRe.MatchString(p.NewID) {
				return Result{}, ErrBadPayload
			}
			if labels != nil {
				labels.Relabel(tunnelLabel(c.Window, p.OldID), tunnelLabel(c.Window, p.NewID))
			}
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: SSHTunnelTerminate, Kind: KindSend, Windows: []string{WindowMain}, MaxPayload: 1 << 10,
			Targets: []string{HostTarget + "tunnels"},
			Replies: []string{"ssh-tunnel:create:result:*"},
			Note: "ends the tunnel creation (or the open tunnel) of a test or session ID of this window and answers on the creation's result " +
				"channel as Electron did; this also stands for ssh-tunnel:close:queue, which only the main process sent",
		}, func(_ context.Context, c Call, id string) (Result, error) {
			if !cqlIDRe.MatchString(id) {
				return Result{}, ErrBadPayload
			}
			if labels != nil {
				labels.Terminate(tunnelLabel(c.Window, id))
			}
			return Result{Replies: []Reply{{
				Channel: "ssh-tunnel:create:result:" + id,
				Payload: tunnelTerminated{Port: 0, Error: "Creation process has been terminated", Terminated: true, RequestID: id},
			}}}, nil
		}),
	}
}
