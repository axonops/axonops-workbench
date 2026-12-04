package ipc

import (
	"sort"

	"github.com/axonops/axonops-workbench/go/internal/ipc/chanscan"
)

// State says what the compatibility layer does with a channel.
type State string

const (
	// Implemented: a registry entry handles the channel.
	Implemented State = "implemented"
	// Answer: the channel is an answer or push that an implemented handler
	// produces (named in its Spec.Replies).
	Answer State = "reply"
	// Internal: a channel of the shim itself, not an Electron channel.
	Internal State = "internal"
	// Deferred: the renderer uses it and a later group will implement it,
	// or it has no Go home yet. The reason says which.
	Deferred State = "deferred"
	// Orphan: the sources send it with no handler, or listen on it with no
	// sender, so there is nothing to implement.
	Orphan State = "orphan"
)

// Disposition is the state of one channel and, when it is not implemented,
// why.
type Disposition struct {
	State  State
	Reason string
}

// Classify says what happens to a channel (a name as the scanner writes it,
// with "*" for the part the renderer chooses). ok is false when the channel
// is neither registered, answered, deferred nor an orphan.
func (r *Registry) Classify(channel string) (d Disposition, ok bool) {
	if e, found := r.entries[channel]; found && !isInternal(channel) {
		return Disposition{State: Implemented, Reason: e.spec.Note}, true
	}
	if isInternal(channel) {
		return Disposition{State: Internal, Reason: "channel of the shim, no Electron counterpart"}, true
	}
	for _, e := range r.entries {
		for _, rep := range e.spec.Replies {
			if rep == channel {
				return Disposition{State: Answer, Reason: "answer or push of " + e.spec.Channel}, true
			}
		}
	}
	if reason, found := deferred[channel]; found {
		return Disposition{State: Deferred, Reason: reason}, true
	}
	if reason, found := orphans[channel]; found {
		return Disposition{State: Orphan, Reason: reason}, true
	}
	return Disposition{}, false
}

// DynamicChannels resolves the call sites whose channel is a variable, by
// "file:line". Each names the channel the variable holds, read from the code.
var DynamicChannels = map[string]string{
	"main/ipc.js:145":                         "logging:add",
	"custom_modules/main/cqlsession.js:271":   "connection:metadata:*:*",
	"custom_modules/main/cqlsession.js:292":   "connection:cql-desc:*:*",
	"custom_modules/main/scripts.js:48":       "script:result:*",
	"renderer/js/background_processes.js:431": "detect-differentiation:result:*",
}

func group(reason string, names ...string) map[string]string {
	m := make(map[string]string, len(names))
	for _, n := range names {
		m[n] = reason
	}
	return m
}

func merge(parts ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, p := range parts {
		for k, v := range p {
			if _, dup := out[k]; dup {
				panic("ipc: channel listed twice: " + k)
			}
			out[k] = v
		}
	}
	return out
}

// deferred lists the channels the layer does not handle yet, each with the
// reason. A channel can leave this table only by being registered.
var deferred = merge(
	group("cqlai group, not wired yet: the metadata tree, CQL descriptions, tracing, SOURCE files and the stop "+
		"of a file run need cqlai calls the page's payloads do not map to yet",
		"pty:stop-source-execution", "pty:stop-source-execution:*", "pty:metadata", "pty:cql-desc",
		"pty:query-tracing", "cql:file:execute:data:*",
		"connection:metadata:*:*", "connection:cql-desc:*:*", "connection:query-tracing:*"),
	group("no registered name: the channel carries the page's process ID, and a channel is registered by exact "+
		"name; the Go build's call sites stop a test through pty:test-connection:terminate",
		"process:terminate:*"),
	group("ssh tunnel group: the renderer passes key file paths and picks the local port; the service takes "+
		"a key grant or content and chooses its own port. The Go build opens a connection's tunnel inside "+
		"pty:test-connection and pty:create, so the renderer does not ask for one",
		"ssh-tunnel:create", "ssh-tunnel:create:result:*"),
	group("no Go home: sshtunnel.Service has no update, no terminate of a creation in flight and no close queue",
		"ssh-tunnel:update", "ssh-tunnel:terminate", "ssh-tunnel:close:queue"),
	group("transform group: transform.Service covers it, the payload adapter and the grant-based call sites "+
		"come with the group",
		"detect-differentiation", "detect-differentiation:result:*",
		"blob:read-convert", "blob:read-convert:result:*", "blob:convert-write", "blob:convert-write:result:*"),
	group("dialogs: the renderer call sites must take grants (files.Choose*), not paths, so they change with "+
		"their group; message boxes need a Host method",
		"dialog:create", "dialog:*", "box:create", "box:*"),
	group("by design: no public key or key material is handed to the renderer; the call sites that fetch a key "+
		"are removed with the crypto call sites",
		"public-key:get", "public-key:*"),
	group("no Go home: runs an arbitrary user script through a shell", "script:run", "script:result:*"),
	group("context-menu group: the menu is built in Go from an allowlist and each click emits one of these event "+
		"names, never a string to evaluate",
		"show-context-menu",
		"alter-keyspace", "alter-table", "alter-udt", "axonops-integration", "copy-table", "cql-desc:get",
		"cql-snippets:view", "cql:snippets:create", "cql:snippets:metadata:fetch", "create-counter-table",
		"create-dba-user", "create-index", "create-keyspace", "create-super-user", "create-table", "create-udt",
		"delete-row-column", "drop-column", "drop-keyspace", "drop-table", "drop-udt", "find-udt-usages",
		"insert-row", "insert-statements:generate", "reset-counters", "select-row", "truncate-table",
		"update-row", "workarea:close"),
	group("CLI mode (custom_modules/main/argv.js) is not part of the windowed app's first slice",
		"cli:connect", "cli:connect:result", "cli:connect:ssh:handle", "cli:connect:variables:get",
		"cli:connect:variables:get:result", "cli:import-connection", "cli:import-connection:found-sens-data",
		"cli:import-connection:result", "cli:import-connection:test-connection:result", "cli:import-workspace",
		"cli:import-workspace:result", "cli:list-connections", "cli:list-connections:result",
		"cli:list-workspaces", "cli:list-workspaces:result"),
	group("window control: needs the close-prevention flow (app-terminating) and a relaunch",
		"options:actions:quit", "options:actions:restart", "app-terminating"),
	group("window control: platform calls not wired in this slice",
		"content-protection", "badge:update"),
	group("webview: the webview tag has no Wails equivalent (#1108)", "reload-webview"),
	group("not needed: only stored the Electron webContents id", "view-content-id"),
)

// orphans lists channels with nothing to implement.
var orphans = merge(
	group("sent by the renderer, no handler in the main process", "pty:data", "pty:check-connection"),
	group("listened on, never sent by the main process", "connection:check-connection:*:*", "process:terminate:*:result"),
	group("bash terminal: the code that creates the session is commented out",
		"pty:*-bash-*:command:bash-session", "pty:*-bash-*:data:bash-session", "pty:create:bash-session"),
	group("commented out in the renderer", "pty:cqlsh:initialize", "pty:cqlsh:initialize:finished"),
	group("dead pair in the background window: neither side has a counterpart",
		"cql:file:execute", "cql:file:execute:data"),
)

// Row is one line of the per-channel status table.
type Row struct {
	Channel string
	Disposition
	// Sites is how many live call sites the sources have for the channel
	// (commented-out ones excluded).
	Sites int
	// Senders names who uses the channel: "renderer" calls it, "main" is the
	// main process pushing or answering, "both" is either.
	Senders string
}

// StatusRows classifies every channel of the inventory, in channel order.
// A channel the table cannot classify has State "unclassified"; the coverage
// test fails on those.
func StatusRows(reg *Registry, inv chanscan.Inventory) []Row {
	rows := make([]Row, 0, len(inv.Channels)+4)
	seen := map[string]bool{}
	for _, c := range inv.Channels {
		seen[c.Name] = true
		rows = append(rows, rowOf(reg, c.Name, c.Sites))
	}
	// Channels that exist only in the shim, or only through a dynamic site.
	for _, s := range reg.Specs() {
		if isInternal(s.Channel) && !seen[s.Channel] {
			seen[s.Channel] = true
			rows = append(rows, rowOf(reg, s.Channel, nil))
		}
	}
	for _, ch := range DynamicChannels {
		if !seen[ch] {
			seen[ch] = true
			rows = append(rows, rowOf(reg, ch, nil))
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Channel < rows[j].Channel })
	return rows
}

func rowOf(reg *Registry, name string, sites []chanscan.Site) Row {
	r := Row{Channel: name}
	if d, ok := reg.Classify(name); ok {
		r.Disposition = d
	} else {
		r.State = "unclassified"
	}
	var renderer, main bool
	for _, s := range sites {
		if s.Commented {
			continue
		}
		r.Sites++
		if s.Side == "main" && (s.Verb == "push" || s.Verb == "on" || s.Verb == "handle") && s.Window != "" || s.Verb == "push" {
			main = true
		} else {
			renderer = true
		}
	}
	switch {
	case renderer && main:
		r.Senders = "both"
	case main:
		r.Senders = "main"
	case renderer:
		r.Senders = "renderer"
	}
	return r
}

// ListedChannels returns every channel in the deferred and orphan tables.
func ListedChannels() []string {
	out := make([]string, 0, len(deferred)+len(orphans))
	for k := range deferred {
		out = append(out, k)
	}
	for k := range orphans {
		out = append(out, k)
	}
	return out
}

// isInternal reports whether a channel belongs to the shim rather than to
// the Electron app.
func isInternal(channel string) bool {
	return channel == WindowLoaded || channel == KeytarFind || channel == KeytarSet || channel == KeytarDelete ||
		channel == ConfigGetAll || channel == ConfigSetMany || isWorkspaceChannel(channel)
}

func isWorkspaceChannel(channel string) bool {
	switch channel {
	case WorkspacesList, WorkspacesCreate, WorkspacesUpdate, WorkspacesDelete, WorkspacesAccessible:
		return true
	}
	return false
}
