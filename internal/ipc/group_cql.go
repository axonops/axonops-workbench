package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/legacyfile"
	"github.com/axonops/axonops-workbench/internal/services/sshtunnel"
	"github.com/axonops/axonops-workbench/internal/services/variables"
	"github.com/axonops/axonops-workbench/internal/services/vault"
)

// The Electron app ran a cqlsh-like process per connection in its main
// process: the renderer sent pty:* messages and read the answers from
// pty:* pushes. These channels keep those names and are served by the cqlai
// service. The payloads are the ones of the Go build, which differ from the
// Electron ones where those carried a file path or a ciphertext:
//
//   - pty:test-connection takes what the dialog shows (host, port, the
//     credentials as typed, an optional SSH hop with a password) and answers
//     on pty:test-connection:<requestID> in the shape the dialog reads.
//   - pty:create takes the workspace and the ID of a saved connection. The
//     host, port, tunnel and credentials are read here from the store and
//     the keychain; none of them comes from the page, except the secrets a
//     person types in the prompt shown for a connection saved without them
//     (see typedCredentials).
//   - pty:command runs one statement. The answer is the cqlai-node output the
//     terminal block renders.
//
// Whatever goes wrong in a call that has a reply channel is an answer on that
// channel with a fixed text, so a dialog is never left waiting; the texts
// carry nothing from the driver (hosts, users, paths, statements).
const (
	PtyTestConnection = "pty:test-connection"
	PtyTestTerminate  = "pty:test-connection:terminate"
	PtyCreate         = "pty:create"
	PtyCommand        = "pty:command"
	PtyFetchNext      = "pty:fetch-next-query"
	PtyClose          = "pty:close"
	PtyGetInfo        = "pty:get-info"
	PtySetPaging      = "pty:set-paging"
	SSHTunnelClose    = "ssh-tunnel:close"
	PtyStopSource     = "pty:stop-source-execution"
	PtyQueryTracing   = "pty:query-tracing"
)

const (
	cqlMaxPayload     = 64 << 10
	cqlMaxCreate      = 32 << 10
	cqlMaxCommand     = 300 << 10
	cqlMaxTests       = 8
	cqlMaxSessions    = 16
	cqlMaxPageSize    = 5000
	cqlConnectTimeout = 2 * time.Minute
	cqlExecTimeout    = 3 * time.Minute
	cqlCloseTimeout   = 10 * time.Second
)

// cqlIDRe is what the page may use as a request, process or connection ID:
// they become part of a reply channel's name.
var cqlIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// The parts of the services the handlers use, so tests can stand in for them.
type cqlAPI interface {
	Connect(ctx context.Context, req cqlai.ConnectRequest) (cqlai.ConnectResult, error)
	Close(ctx context.Context, id string) error
	Cancel(ctx context.Context, id string) (bool, error)
	Execute(ctx context.Context, id string, req cqlai.ExecuteRequest) (cqlai.ExecuteResult, error)
	NextPage(ctx context.Context, id, cursor string, timeoutSeconds int) (cqlai.ExecuteResult, error)
	TestConnection(ctx context.Context, req cqlai.ConnectRequest) (cqlai.TestResult, error)
	Metadata(ctx context.Context, id string) (cqlai.ClusterMetadata, error)
	DDL(ctx context.Context, id, kind, keyspace, name string) (string, error)
	Keyspaces(ctx context.Context, id string) ([]cqlai.KeyspaceInfo, error)
	Tables(ctx context.Context, id, keyspace string) ([]cqlai.TableSummary, error)
	Objects(ctx context.Context, id, keyspace string) (map[string][]string, error)
	UseKeyspace(ctx context.Context, id, keyspace string) error
	QueryTrace(ctx context.Context, id, traceID string) (cqlai.QueryTrace, error)
	Ask(ctx context.Context, id, question string) (cqlai.AIAnswer, error)
	Reply(ctx context.Context, id, conversationID, reply string) (cqlai.AIAnswer, error)
}

type tunnelAPI interface {
	Open(ctx context.Context, req sshtunnel.OpenRequest) (sshtunnel.OpenResult, error)
	Close(ctx context.Context, id string) error
}

// TunnelLabels is the Go-only part of the SSH tunnel manager the channels use
// to name the tunnels they open after the page's own IDs, so that the page can
// end or rename one before it has an ID of its own (see group_sshtunnel.go).
// It is not part of the bound service: the webview cannot name a tunnel, only
// ask for the one a channel opened under its own ID.
type TunnelLabels interface {
	OpenLabeled(ctx context.Context, label string, req sshtunnel.OpenRequest) (sshtunnel.OpenResult, error)
	Relabel(oldLabel, newLabel string) bool
	Terminate(label string) bool
}

// tunnelLabel is the name of a tunnel in the manager: the window and the ID the
// page uses for the test or session it belongs to. A window cannot name
// another window's.
func tunnelLabel(window, id string) string { return window + "/" + id }

type secretOpener interface {
	Decrypt(ctx context.Context, ciphertext string) (string, error)
}

type cqlPusher interface {
	Push(window, channel string, payload any) error
}

func init() { RegisterGroup("cql", cqlGroup) }

func cqlGroup(d *Deps) []Entry {
	h := &cqlHandlers{
		host:     d.Host,
		stage:    d.fileStage(),
		sessions: map[cqlKey]*cqlSession{},
		pending:  map[cqlKey]context.CancelFunc{},
		tests:    map[cqlKey]*cqlTest{},

		traceWait:     traceWait,
		traceDeadline: traceDeadlineOf(nil),
	}
	// A nil service pointer in an interface is not a nil interface: keep the
	// fields nil when there is no service, so a missing one is a refusal.
	if d.CQL != nil {
		h.cql = d.CQL
	}
	if d.Config != nil {
		h.traceDeadline = traceDeadlineOf(d.Config)
	}
	if d.SSHTunnel != nil {
		h.tunnels = d.SSHTunnel
	}
	if d.TunnelLabels != nil {
		h.labels = d.TunnelLabels
	}
	if d.CQLTransfer != nil {
		h.xfer = d.CQLTransfer
	}
	if d.Crypto != nil {
		h.crypto = d.Crypto
	}
	if d.Vault != nil {
		h.vault = d.Vault
	}
	if d.Files != nil && d.Keychain != nil && d.Crypto != nil {
		h.store = &connectionStore{fs: d.Files, ws: newWorkspaceStore(d.Files), kc: d.Keychain, enc: d.Crypto}
	}
	if d.Keychain != nil {
		h.vars = keychainVariables{kc: d.Keychain}
	}
	if d.LegacyFiles != nil {
		h.legacy = d.LegacyFiles
	}
	if d.Logging != nil {
		h.logger = d.Logging
	}
	h.gate = d.CredentialGate
	if d.Docker != nil {
		h.store = sandboxSource{inner: h.store, projects: d.Docker}
	}
	return h.entries()
}

// cqlKey names a session or a test: the window that made it and the page's
// ID for it. A window cannot reach another window's.
type cqlKey struct{ window, id string }

type cqlSession struct {
	id       string // the cqlai session
	tunnelID string
	host     string
	// username is the Cassandra user the session logged in as, shown in the
	// work area's connection details. Never the password.
	username string
	pageSize int
	// lease is the Vault lease behind the session's credentials, if any.
	lease *vault.Lease

	// What the cqlsh shell commands set (see group_cql_shell.go).
	tracing     bool
	consistency string // empty is the session's own level
	pagingOff   bool
	keyspace    string // what USE set; empty until one ran
}

type cqlTest struct {
	cancel     context.CancelFunc
	terminated bool // under cqlHandlers.mu
}

type cqlHandlers struct {
	host    cqlPusher
	cql     cqlAPI
	tunnels tunnelAPI
	labels  TunnelLabels
	crypto  secretOpener
	vault   vaultAPI
	store   connectionSource
	stage   *fileStage
	// vars and legacy are optional: without them a placeholder is an unknown
	// variable and a path saved by the Electron app is not read.
	vars   variableLoader
	legacy legacyReader
	// logger is optional: it receives the names of the cqlsh.rc options that
	// were not applied.
	logger blobLogger
	// gate, when set, runs before the saved credentials of a connection are
	// used: once per test or connection, in lookup.
	gate CredentialGate

	mu       sync.Mutex
	sessions map[cqlKey]*cqlSession
	pending  map[cqlKey]context.CancelFunc // sessions being opened
	tests    map[cqlKey]*cqlTest
	jobs     map[cqlKey]*cqlJob // the COPY or file run of a session

	// xfer runs COPY and reads the files of a file run; without it both are
	// refused with a fixed text.
	xfer transferAPI

	// traceWait is the first pause between reads of a trace that is not
	// complete yet, and traceDeadline how long it is asked for in all.
	traceWait     time.Duration
	traceDeadline func(context.Context) time.Duration
}

func (h *cqlHandlers) entries() []Entry {
	spec := func(channel string, kind Kind, max int, timeout time.Duration, replies []string, targets ...string) Spec {
		return Spec{
			Channel: channel, Kind: kind, Windows: []string{WindowMain}, MaxPayload: max,
			Timeout: timeout, Replies: replies, Targets: targets,
		}
	}
	const (
		test    = "cqlai.Service.TestConnection"
		connect = "cqlai.Service.Connect"
		exec    = "cqlai.Service.Execute"
		next    = "cqlai.Service.NextPage"
		closeS  = "cqlai.Service.Close"
		open    = "sshtunnel.Service.Open"
		closeT  = "sshtunnel.Service.Close"
		decrypt = "crypto.Service.Decrypt"
		kget    = "keychain.Service.Get"
		kset    = "keychain.Service.Set"
		kdel    = "keychain.Service.Delete"
		encr    = "crypto.Service.Encrypt"
		read    = "files.Service.ReadText"
		write   = "files.Service.WriteText"
		rmTree  = "files.Service.RemoveTree"
	)
	testSpec := spec(PtyTestConnection, KindSend, cqlMaxPayload, cqlConnectTimeout,
		[]string{"pty:test-connection:*", "process:can-be-terminated:*"}, test, open, closeT, decrypt, encr, kget, kset, kdel, read, write, rmTree)
	testSpec.Note = "payload of the Go build: host, port, credentials as typed, optional SSH password hop, or a saved connection with the secrets typed in the connect prompt as credentials; no cqlsh.rc path; the Vault settings of the dialog, with the token as typed credentials, are read for the test; the SSH key and the TLS files are references from files:stage, or those kept with the saved connection; ${NAME} placeholders in the host and in the saved connection are filled from the saved variables"
	createSpec := spec(PtyCreate, KindSend, cqlMaxCreate, cqlConnectTimeout,
		[]string{"pty:connection-status:*"}, connect, open, closeT, closeS, decrypt, encr, kget, kset, kdel, read, write, rmTree)
	createSpec.Note = "the saved connection is read here by workspace and connection ID; SSH works with a password or key content kept with the connection; secrets typed in the connect prompt ride along as credentials, used once and never kept; TLS files are those kept with the connection, or references from files:stage; a key or TLS file that an earlier version saved as a path is read from the saved connection and kept encrypted; ${NAME} placeholders in the saved connection are filled from the saved variables; a DataStax Astra DB connection saved by the Electron release is refused"
	cmdSpec := spec(PtyCommand, KindSend, cqlMaxCommand, cqlExecTimeout, []string{"pty:data:*", "cql:file:execute:data:*"}, exec)
	cmdSpec.Note = "one statement. TRACING, CONSISTENCY and PAGING are cqlsh shell commands answered here in cqlsh's words " +
		"and kept per session: the consistency level and the page size go with the statements that follow, and with tracing on each statement " +
		"is traced and its output carries data.traceSessionId, which the trace button of the block asks pty:query-tracing with. SERIAL CONSISTENCY answers " +
		"'not available in this build', as cqlai cannot send the level. COPY table [(columns)] TO|FROM 'grant:<token>'|STDOUT [WITH options] is run here as a job of the session " +
		"(the answer comes on pty:data:<id>, with progress lines first); the file is a dialog grant, a path is refused, STDIN is refused. " +
		"CAPTURE, SHOW, LOGIN, CLEAR, EXPAND, SOURCE and HELP answer a fixed 'not available in this build' text; " +
		"DESCRIBE and USE are answered in Go from the cqlai lists (group_cql_describe.go); the forms listed in the QA matrix that cqlai cannot give answer a fixed text. With isSourceCommand the cmd is a file grant, 'grant:<token>': the file is split in " +
		"statements and run one by one as a job, with progress on cql:file:execute:data:<id> (statementsTotal/Run/Failed, the errors since the last event, " +
		"isComplete, cancelled); without the transfer service it is refused with a fixed text on that channel, complete"
	metaSpec := spec(PtyMetadata, KindSend, metadataPayload, metadataTimeout,
		[]string{"connection:metadata:*:*"}, "cqlai.Service.Metadata")
	metaSpec.Note = "keyspaces and tables with columns and keys; views, indexes, types, functions, aggregates, roles and nodes are empty lists"
	descSpec := spec(PtyCQLDesc, KindSend, descPayload, descTimeout,
		[]string{"connection:cql-desc:*:*"}, "cqlai.Service.DDL")
	descSpec.Note = "cluster, keyspace, table, index, type, function, aggregate and view scopes; a column has no description"
	stopSpec := spec(PtyStopSource, KindSend, 1<<10, cqlCloseTimeout, []string{"pty:stop-source-execution:*"}, "cqlai.Service.Cancel")
	stopSpec.Note = "stops the COPY or file run of the session (it ends between statements, or between pages of a COPY) and the statement the session is running, " +
		"and answers {output: {success, cancelled}}; the answer is the same when the session has nothing running or does not exist"
	traceSpec := spec(PtyQueryTracing, KindSend, 1<<10, metadataTimeout, []string{"connection:query-tracing:*"}, "cqlai.Service.QueryTrace")
	traceSpec.Note = "the trace session the page names (a UUID from data.traceSessionId of a traced statement) is read from system_traces " +
		"as {result: {success, data: {session, events}}, connectionID}, events in Cassandra's order and capped. A trace that is not written, or not closed by its coordinator, " +
		"is asked for again for limit.traceWaitSeconds (10 by default, 60 at most); what is there then is answered with data.complete false. " +
		"A session ID that is not a UUID or a failed read answers null, which the page takes as no result. " +
		"The session summary leaves out the client address and the statement parameters"
	return append([]Entry{
		Handle(testSpec, h.testConnection),
		Handle(spec(PtyTestTerminate, KindSend, 1<<10, 0, nil, test), h.terminateTest),
		Handle(createSpec, h.create),
		Handle(cmdSpec, h.command),
		Handle(spec(PtyFetchNext, KindSend, 4<<10, cqlExecTimeout, []string{"pty:data:*"}, next), h.fetchNext),
		Handle(spec(PtyClose, KindSend, 1<<10, 0, nil, closeS, closeT), h.closeSession),
		Handle(spec(PtyGetInfo, KindInvoke, 1<<10, 0, nil, exec), h.getInfo),
		Handle(spec(PtySetPaging, KindSend, 1<<10, 0, nil, exec), h.setPaging),
		Handle(metaSpec, h.metadata),
		Handle(descSpec, h.cqlDesc),
		Handle(spec(SSHTunnelClose, KindSend, 1<<10, cqlCloseTimeout, nil, closeT), h.closeTunnelOf),
		Handle(stopSpec, h.stopSource),
		Handle(traceSpec, h.queryTracing),
	}, h.aiSpecs()...)
}

// ---- failures ----

// failureText is the one text a failure is shown with, and its short code (the
// Electron app showed "message [code]"). Nothing here comes from the driver.
func failureText(err error) string {
	type rule struct {
		is   error
		text string
		code string
	}
	rules := []rule{
		{cqlai.ErrAuth, "authentication failed", "auth"},
		{cqlai.ErrConnect, "the node could not be reached", "connect"},
		{cqlai.ErrTLS, "the TLS settings could not be used or verified", "tls"},
		{cqlai.ErrTunnel, "the SSH tunnel is not available", "tunnel"},
		{cqlai.ErrTimeout, "the request timed out", "timeout"},
		{cqlai.ErrInvalidRequest, "the connection settings are not valid", "invalid"},
		{cqlai.ErrUnsupported, "this option is not supported", "unsupported"},
		{cqlai.ErrCredentials, "the saved credentials are not available", "credentials"},
		{ErrCredentialsLocked, "the saved credentials were not unlocked", "locked"},
		{cqlai.ErrAmbientConfig, "give a username and password explicitly", "ambient"},
		{cqlai.ErrGrant, "a certificate file could not be used", "grant"},
		{ErrAstraUnsupported, "DataStax Astra DB connections are not supported, remove this connection", "unsupported"},
		{ErrStagedFile, "the selected file can no longer be used, select it again", "file"},
		{ErrWorkspaceGrant, "the selected file can no longer be used, select it again", "file"},
		{cqlai.ErrTooMany, "too many open sessions", "limit"},
		{cqlai.ErrBusy, "the session is busy", "busy"},
		{cqlai.ErrNotFound, "no such session", "session"},
		{cqlai.ErrClosed, "the service is shutting down", "closed"},
		{cqlai.ErrCanceled, "the request was canceled", "canceled"},
		{cqlai.ErrResultTooLarge, "the result is too large, use a smaller page", "size"},
		{sshtunnel.ErrAuth, "SSH authentication failed", "ssh-auth"},
		{sshtunnel.ErrHostKeyChanged, "the SSH host key changed", "ssh-hostkey"},
		{sshtunnel.ErrKey, "the SSH private key could not be used", "ssh-key"},
		{sshtunnel.ErrForward, "the SSH server could not reach the node", "ssh-forward"},
		{sshtunnel.ErrTimeout, "the SSH connection timed out", "ssh-timeout"},
		{sshtunnel.ErrInvalidRequest, "the SSH settings are not valid", "ssh-invalid"},
		{sshtunnel.ErrTooMany, "too many open tunnels", "limit"},
		{sshtunnel.ErrTerminated, "the SSH tunnel creation was terminated", "terminated"},
		{ErrConnectionNotFound, "the saved connection was not found", "not-found"},
		{errRCTarget, "the saved connection has no usable host", "invalid"},
		{errLegacyGone, "a key or certificate file saved with the connection was not found, select it again", "file-missing"},
		{errLegacyUnusable, "a key or certificate file saved with the connection cannot be used, select it again", "file"},
		{variables.ErrInvalid, "the saved variables could not be read", "variables"},
		{errVariablesStore, "the saved variables are not available", "variables"},
		{vault.ErrInvalidRequest, "the Vault settings are not valid", "vault-invalid"},
		{vault.ErrNoToken, "no Vault token was given", "vault-token"},
		{vault.ErrCA, "the Vault CA certificate could not be used", "vault-ca"},
		{vault.ErrTLS, "the Vault server's certificate was not accepted", "vault-tls"},
		{vault.ErrTimeout, "Vault did not answer in time", "vault-timeout"},
		{vault.ErrUnreachable, "Vault could not be reached", "vault-connect"},
		{vault.ErrDenied, "Vault refused the token for this path", "vault-denied"},
		{vault.ErrNotFound, "Vault has no secret at this path", "vault-not-found"},
		{vault.ErrRedirect, "Vault answered with a redirect, which is not followed", "vault-redirect"},
		{vault.ErrResponse, "the answer from Vault is not usable, it needs a username and a password", "vault-response"},
		{variables.ErrTooLarge, "the connection settings are too large once variables are applied", "variables"},
	}
	var unknown *variables.UnknownError
	if errors.As(err, &unknown) {
		if unknown.Name != "" {
			return "the connection uses the variable " + unknown.Name + ", which is not defined for its workspace [variable]"
		}
		return "the connection uses a variable that is not defined for its workspace [variable]"
	}
	for _, r := range rules {
		if errors.Is(err, r.is) {
			if c := cqlai.Cause(err); c != "" {
				return r.text + ": " + c + " [" + r.code + "]"
			}
			return r.text + " [" + r.code + "]"
		}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "the request timed out [timeout]"
	case errors.Is(err, context.Canceled):
		return "the request was canceled [canceled]"
	}
	if errors.Is(err, sshtunnel.ErrConnect) || errors.Is(err, sshtunnel.ErrHandshake) || errors.Is(err, sshtunnel.ErrListen) {
		return "the SSH server could not be reached [ssh-connect]"
	}
	return "the request failed [failed]"
}

// ---- test connection ----

type testSSH struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	Passphrase string `json:"passphrase"`
}

type testPayload struct {
	RequestID string `json:"requestID"`
	ProcessID string `json:"processID"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	// TLS asks for an encrypted connection; Validate says the certificate
	// and host name are checked. The certificate and key files come from Files.
	TLS      bool `json:"tls"`
	Validate bool `json:"validate"`
	// Vault says the credentials are read from Vault or OpenBao; the token
	// goes in Credentials.
	Vault *vaultInfo `json:"vault,omitempty"`
	SSH   *testSSH   `json:"ssh,omitempty"`
	// WorkspaceID and ConnectionID name a saved connection whose stored
	// credentials stand in for a username and password left empty.
	WorkspaceID  string `json:"workspaceID"`
	ConnectionID string `json:"connectionID"`
	// Credentials are the secrets typed in the prompt of a connection saved
	// without them. They stand in for the stored ones, for this call only.
	Credentials *typedCredentials `json:"credentials,omitempty"`
	// Files are references from files:stage: the SSH key of the hop and the
	// TLS files. They stand in for the stored ones, for this call only.
	Files *stagedRefs `json:"files,omitempty"`
}

type dataCenterView struct {
	Datacenter string `json:"datacenter"`
}

// testReply is what the dialog reads. Terminated is absent unless the test
// was stopped: the dialog treats any value as a stop.
type testReply struct {
	Connected   bool             `json:"connected"`
	Version     string           `json:"version"`
	Datacenter  string           `json:"datacenter,omitempty"`
	Datacenters []dataCenterView `json:"datacenters,omitempty"`
	Error       string           `json:"error,omitempty"`
	Terminated  *bool            `json:"terminated,omitempty"`
	RequestID   string           `json:"requestID"`
}

func testAnswer(requestID string, r testReply) Result {
	r.RequestID = requestID
	return Result{Replies: []Reply{{Channel: "pty:test-connection:" + requestID, Payload: r}}}
}

func testFailure(requestID string, err error) Result {
	return testAnswer(requestID, testReply{Version: "-", Error: failureText(err)})
}

// requestIDOf finds the request ID of a payload that did not decode, so the
// dialog can still be answered.
func requestIDOf(raw json.RawMessage) (string, bool) {
	var p struct {
		RequestID string `json:"requestID"`
	}
	if json.Unmarshal(raw, &p) != nil || !cqlIDRe.MatchString(p.RequestID) {
		return "", false
	}
	return p.RequestID, true
}

func (h *cqlHandlers) testConnection(ctx context.Context, c Call, raw json.RawMessage) (Result, error) {
	var p testPayload
	if err := decodeStrict(raw, &p); err != nil || !cqlIDRe.MatchString(p.RequestID) || !cqlIDRe.MatchString(p.ProcessID) || p.Credentials.check() != nil {
		if id, ok := requestIDOf(raw); ok {
			return testFailure(id, cqlai.ErrInvalidRequest), nil
		}
		return Result{}, ErrBadPayload
	}
	if h.cql == nil {
		return testFailure(p.RequestID, cqlai.ErrUnsupported), nil
	}
	staged, err := h.stage.resolve(c.Window, p.Files)
	if err != nil {
		return testFailure(p.RequestID, err), nil
	}
	key := cqlKey{c.Window, p.ProcessID}
	tctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := &cqlTest{cancel: cancel}
	h.mu.Lock()
	inWindow := 0
	for k := range h.tests {
		if k.window == c.Window {
			inWindow++
		}
	}
	if _, dup := h.tests[key]; dup || inWindow >= cqlMaxTests {
		h.mu.Unlock()
		return testFailure(p.RequestID, cqlai.ErrBusy), nil
	}
	h.tests[key] = run
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.tests, key)
		h.mu.Unlock()
	}()

	// The terminate button appears once the test is under way. A reply only
	// reaches the page when the call returns, so this goes out as a push.
	if h.host != nil {
		_ = h.host.Push(c.Window, "process:can-be-terminated:"+p.ProcessID, true)
	}

	res, err := h.runTest(tctx, c.Window, p, staged)
	h.mu.Lock()
	stopped := run.terminated
	h.mu.Unlock()
	if stopped {
		t := true
		return testAnswer(p.RequestID, testReply{Terminated: &t}), nil
	}
	if err != nil {
		return testFailure(p.RequestID, err), nil
	}
	dcs := make([]dataCenterView, 0, len(res.Datacenters))
	for _, dc := range res.Datacenters {
		dcs = append(dcs, dataCenterView{Datacenter: dc})
	}
	return testAnswer(p.RequestID, testReply{Connected: true, Version: res.Version, Datacenter: res.Datacenter, Datacenters: dcs}), nil
}

func (h *cqlHandlers) runTest(ctx context.Context, window string, p testPayload, staged stagedContent) (cqlai.TestResult, error) {
	if p.Vault != nil && (!p.Vault.valid() || strings.TrimSpace(p.Vault.Path) == "") {
		return cqlai.TestResult{}, cqlai.ErrInvalidRequest
	}
	if p.Host == "" && p.ConnectionID != "" {
		return h.runStoredTest(ctx, window, p, staged)
	}
	// The host as typed may be a variable; the workspace of the saved connection,
	// when there is one, decides which.
	x := h.newExpander(ctx, p.WorkspaceID)
	var err error
	if p.Host, err = x.strict(p.Host); err != nil {
		return cqlai.TestResult{}, err
	}
	if p.SSH != nil {
		hop := *p.SSH
		if hop.Host, err = x.strict(hop.Host); err != nil {
			return cqlai.TestResult{}, err
		}
		p.SSH = &hop
	}
	req := cqlai.ConnectRequest{
		Host: p.Host, Port: p.Port, Username: p.Username, Password: p.Password,
		SSL: tlsRequest(p.TLS, p.Validate),
	}
	noCreds := p.Username == "" && p.Password == ""
	var sc *storedConnection
	if p.ConnectionID != "" && (noCreds || p.TLS || p.SSH != nil) {
		found, err := h.lookupFor(ctx, p.WorkspaceID, p.ConnectionID, p.Host)
		switch {
		case err == nil:
			sc = &found
		case noCreds, errors.Is(err, ErrCredentialsLocked):
			return cqlai.TestResult{}, err
		}
	}
	if sc != nil && noCreds {
		if req.Username, req.Password, err = h.credentials(ctx, *sc); err != nil {
			return cqlai.TestResult{}, err
		}
		req.Username, req.Password = p.Credentials.db(req.Username, req.Password)
	}
	if err := h.addTLSFiles(ctx, &req.SSL, sc, staged, rcFiles(sc)); err != nil {
		return cqlai.TestResult{}, err
	}
	if p.Vault != nil {
		// What is kept with the saved connection (token, CA) goes only to the
		// address it was saved with: the page names this one.
		kept := sc
		if sc != nil && (sc.Vault == nil || strings.TrimSpace(sc.Vault.Addr) != strings.TrimSpace(p.Vault.Addr)) {
			kept = nil
		}
		lease, err := h.useVault(ctx, &req, kept, *p.Vault, staged, p.Credentials)
		defer revokeLease(ctx, lease)
		if err != nil {
			return cqlai.TestResult{}, err
		}
	}
	if p.SSH != nil {
		if h.tunnels == nil {
			return cqlai.TestResult{}, cqlai.ErrTunnel
		}
		oreq := sshtunnel.OpenRequest{
			Host: p.SSH.Host, Port: p.SSH.Port, Username: p.SSH.Username, Password: p.SSH.Password,
			Passphrase: p.SSH.Passphrase, PrivateKey: staged.of(stageSSHKey),
			DstAddr: p.Host, DstPort: p.Port,
		}
		// An edited connection tested without retyping its key uses the kept one.
		if sc != nil && oreq.PrivateKey == "" && oreq.Password == "" {
			if oreq.PrivateKey, err = h.open(ctx, *sc, "sshPrivatekey"); err != nil {
				return cqlai.TestResult{}, err
			}
			if oreq.PrivateKey != "" && !strings.Contains(oreq.PrivateKey, "-----BEGIN ") {
				path := oreq.PrivateKey
				oreq.PrivateKey = ""
				if asLegacyPath(path) {
					if oreq.PrivateKey, err = h.legacyContent(ctx, *sc, "sshPrivatekey", path, legacyfile.PrivateKey); err != nil {
						return cqlai.TestResult{}, err
					}
				}
			}
			if oreq.Passphrase == "" {
				if oreq.Passphrase, err = h.open(ctx, *sc, "sshPassphrase"); err != nil {
					return cqlai.TestResult{}, err
				}
			}
		}
		tun, err := h.openTunnel(ctx, tunnelLabel(window, p.ProcessID), oreq)
		if err != nil {
			return cqlai.TestResult{}, err
		}
		defer h.closeTunnel(ctx, tun.ID)
		req.TunnelID = tun.ID
	}
	return h.cql.TestConnection(ctx, req)
}

// runStoredTest tests a saved connection named by workspace and connection
// ID, as the card's Test connection button does: the host, port, tunnel and
// credentials are read here from the store and the keychain.
func (h *cqlHandlers) runStoredTest(ctx context.Context, window string, p testPayload, staged stagedContent) (cqlai.TestResult, error) {
	sc, err := h.lookup(ctx, p.WorkspaceID, p.ConnectionID)
	if err != nil {
		return cqlai.TestResult{}, err
	}
	target, err := parseRCWith(sc.CQLSHRC, sc.x.expandStrict())
	if err != nil {
		return cqlai.TestResult{}, err
	}
	req := cqlai.ConnectRequest{Host: target.Host, Port: target.Port, SSL: tlsRequest(target.TLS, target.Validate)}
	applyRC(&req, target)
	h.noteIgnored(ctx, target)
	if req.Username, req.Password, err = h.credentials(ctx, sc); err != nil {
		return cqlai.TestResult{}, err
	}
	req.Username, req.Password = p.Credentials.db(req.Username, req.Password)
	if err := h.addTLSFiles(ctx, &req.SSL, &sc, staged, target); err != nil {
		return cqlai.TestResult{}, err
	}
	if sc.Vault != nil {
		lease, err := h.useVault(ctx, &req, &sc, *sc.Vault, staged, p.Credentials)
		defer revokeLease(ctx, lease)
		if err != nil {
			return cqlai.TestResult{}, err
		}
	}
	if sc.SSH != nil {
		if req.TunnelID, err = h.openStoredTunnel(ctx, tunnelLabel(window, p.ProcessID), sc, target, p.Credentials, staged); err != nil {
			return cqlai.TestResult{}, err
		}
		defer h.closeTunnel(ctx, req.TunnelID)
	}
	return h.cql.TestConnection(ctx, req)
}

func tlsRequest(enabled, validate bool) cqlai.SSLRequest {
	if !enabled {
		return cqlai.SSLRequest{}
	}
	return cqlai.SSLRequest{Enabled: true, HostVerification: validate, InsecureSkipVerify: !validate}
}

// addTLSFiles gives an enabled TLS request its CA, client certificate and key:
// those staged for this call, else those kept with the saved connection, else
// the files the connection was saved with by the Electron app (rc holds their
// paths), which are read once and kept.
func (h *cqlHandlers) addTLSFiles(ctx context.Context, ssl *cqlai.SSLRequest, sc *storedConnection, staged stagedContent, rc rcTarget) error {
	if !ssl.Enabled {
		return nil
	}
	for _, f := range []struct {
		kind, name, path string
		pem              legacyfile.Kind
		to               *string
	}{
		{stageCA, "tlsCA", rc.CAFile, legacyfile.Certificate, &ssl.CACert},
		{stageCert, "tlsCert", rc.CertFile, legacyfile.Certificate, &ssl.ClientCert},
		{stageKey, "tlsKey", rc.KeyFile, legacyfile.PrivateKey, &ssl.ClientKey},
	} {
		if v := staged.of(f.kind); v != "" {
			*f.to = v
			continue
		}
		if sc == nil {
			continue
		}
		v, err := h.open(ctx, *sc, f.name)
		if err != nil {
			return err
		}
		if v == "" && asLegacyPath(f.path) {
			if v, err = h.legacyContent(ctx, *sc, f.name, f.path, f.pem); err != nil {
				return err
			}
		}
		*f.to = v
	}
	if (ssl.ClientCert == "") != (ssl.ClientKey == "") {
		return cqlai.ErrInvalidRequest
	}
	return nil
}

// rcFiles is the [ssl] file paths of a saved connection, or none when its
// cqlsh.rc cannot be read: the host and port are then not taken from it, so a
// problem with them is not this call's to report.
func rcFiles(sc *storedConnection) rcTarget {
	if sc == nil {
		return rcTarget{}
	}
	t, err := parseRCWith(sc.CQLSHRC, sc.x.expandStrict())
	if err != nil {
		return rcTarget{}
	}
	return t
}

// openTunnel opens a tunnel under the label when the manager can name it, so
// ssh-tunnel:terminate and ssh-tunnel:update can reach it; otherwise plainly.
func (h *cqlHandlers) openTunnel(ctx context.Context, label string, req sshtunnel.OpenRequest) (sshtunnel.OpenResult, error) {
	if h.labels != nil {
		return h.labels.OpenLabeled(ctx, label, req)
	}
	return h.tunnels.Open(ctx, req)
}

func (h *cqlHandlers) closeTunnel(ctx context.Context, id string) {
	if h.tunnels == nil || id == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cqlCloseTimeout)
	defer cancel()
	_ = h.tunnels.Close(cctx, id)
}

func (h *cqlHandlers) terminateTest(_ context.Context, c Call, id string) (Result, error) {
	if !cqlIDRe.MatchString(id) {
		return Result{}, ErrBadPayload
	}
	h.mu.Lock()
	run := h.tests[cqlKey{c.Window, id}]
	if run != nil {
		run.terminated = true
	}
	h.mu.Unlock()
	if run != nil {
		run.cancel()
	}
	return Result{}, nil
}

// ---- saved connections ----

func (h *cqlHandlers) lookup(ctx context.Context, workspaceID, connectionID string) (storedConnection, error) {
	return h.lookupFor(ctx, workspaceID, connectionID, "")
}

// lookupFor is lookup for credentials that go to node rather than to the
// saved host (a test from the edit dialog): the prompt names where they go.
func (h *cqlHandlers) lookupFor(ctx context.Context, workspaceID, connectionID, node string) (storedConnection, error) {
	if h.store == nil {
		return storedConnection{}, cqlai.ErrCredentials
	}
	sc, err := h.store.stored(ctx, workspaceID, connectionID)
	if err != nil {
		return storedConnection{}, err
	}
	sc.x = h.newExpander(ctx, workspaceID)
	if h.gate != nil {
		// The key and certificate files an earlier version saved by path are
		// read and kept like the other secrets, so they are guarded too.
		rc := rcFiles(&sc)
		if len(sc.Secrets) > 0 || asLegacyPath(rc.KeyFile) || asLegacyPath(rc.CertFile) || asLegacyPath(rc.CAFile) {
			if node == "" {
				node = rc.Host
			}
			if err := h.gate.Unlock(ctx, node); err != nil {
				return storedConnection{}, ErrCredentialsLocked
			}
		}
	}
	return sc, nil
}

func (h *cqlHandlers) open(ctx context.Context, sc storedConnection, name string) (string, error) {
	v := sc.Secrets[name]
	if v == "" {
		return "", nil
	}
	if h.crypto == nil {
		return "", cqlai.ErrCredentials
	}
	out, err := h.crypto.Decrypt(ctx, v)
	if err != nil {
		return "", cqlai.ErrCredentials
	}
	return out, nil
}

func (h *cqlHandlers) credentials(ctx context.Context, sc storedConnection) (user, pass string, err error) {
	if user, err = h.open(ctx, sc, "username"); err != nil {
		return "", "", err
	}
	if pass, err = h.open(ctx, sc, "password"); err != nil {
		return "", "", err
	}
	if user, err = sc.x.lenient(user); err != nil {
		return "", "", err
	}
	if pass, err = sc.x.lenient(pass); err != nil {
		return "", "", err
	}
	return user, pass, nil
}

// ---- sessions ----

type createPayload struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceID"`
	// Credentials and Files: see testPayload.
	Credentials *typedCredentials `json:"credentials,omitempty"`
	Files       *stagedRefs       `json:"files,omitempty"`
}

type statusReply struct {
	Connected bool    `json:"connected"`
	Version   string  `json:"version,omitempty"`
	Error     string  `json:"error,omitempty"`
	Data      *string `json:"data"`
}

func statusAnswer(id string, r statusReply) Result {
	return Result{Replies: []Reply{{Channel: "pty:connection-status:" + id, Payload: r}}}
}

func (h *cqlHandlers) create(ctx context.Context, c Call, raw json.RawMessage) (Result, error) {
	var p createPayload
	if err := decodeStrict(raw, &p); err != nil || !cqlIDRe.MatchString(p.ID) || p.Credentials.check() != nil {
		var peek struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &peek) == nil && cqlIDRe.MatchString(peek.ID) {
			return statusAnswer(peek.ID, statusReply{Error: failureText(cqlai.ErrInvalidRequest)}), nil
		}
		return Result{}, ErrBadPayload
	}
	fail := func(err error) (Result, error) {
		return statusAnswer(p.ID, statusReply{Error: failureText(err)}), nil
	}
	if h.cql == nil {
		return fail(cqlai.ErrUnsupported)
	}
	staged, err := h.stage.resolve(c.Window, p.Files)
	if err != nil {
		return fail(err)
	}
	key := cqlKey{c.Window, p.ID}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	h.mu.Lock()
	_, busy := h.pending[key]
	inWindow := 0
	for k := range h.pending {
		if k.window == c.Window {
			inWindow++
		}
	}
	for k := range h.sessions {
		if k.window == c.Window {
			inWindow++
		}
	}
	old := h.sessions[key]
	if old != nil {
		inWindow-- // replaced below
	}
	if busy || inWindow >= cqlMaxSessions {
		h.mu.Unlock()
		return fail(cqlai.ErrTooMany)
	}
	delete(h.sessions, key)
	h.pending[key] = cancel
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, key)
		h.mu.Unlock()
	}()
	if old != nil {
		h.release(ctx, old)
	}

	sc, err := h.lookup(cctx, p.WorkspaceID, p.ID)
	if err != nil {
		return fail(err)
	}
	target, err := parseRCWith(sc.CQLSHRC, sc.x.expandStrict())
	if err != nil {
		return fail(err)
	}
	req := cqlai.ConnectRequest{Host: target.Host, Port: target.Port, SSL: tlsRequest(target.TLS, target.Validate)}
	applyRC(&req, target)
	h.noteIgnored(cctx, target)
	if req.Username, req.Password, err = h.credentials(cctx, sc); err != nil {
		return fail(err)
	}
	req.Username, req.Password = p.Credentials.db(req.Username, req.Password)
	if err := h.addTLSFiles(cctx, &req.SSL, &sc, staged, target); err != nil {
		return fail(err)
	}
	sess := &cqlSession{host: target.Host, pageSize: 100}
	if sc.Vault != nil {
		if sess.lease, err = h.useVault(cctx, &req, &sc, *sc.Vault, staged, p.Credentials); err != nil {
			return fail(err)
		}
	}
	if sc.SSH != nil {
		if sess.tunnelID, err = h.openStoredTunnel(cctx, tunnelLabel(c.Window, p.ID), sc, target, p.Credentials, staged); err != nil {
			revokeLease(ctx, sess.lease)
			return fail(err)
		}
		req.TunnelID = sess.tunnelID
	}
	sess.username = req.Username
	res, err := h.cql.Connect(cctx, req)
	if err != nil {
		h.closeTunnel(ctx, sess.tunnelID)
		revokeLease(ctx, sess.lease)
		return fail(err)
	}
	sess.id = res.ID

	h.mu.Lock()
	// A close that arrived while connecting cancelled cctx.
	if cctx.Err() != nil {
		h.mu.Unlock()
		h.release(ctx, sess)
		return fail(cqlai.ErrCanceled)
	}
	h.sessions[key] = sess
	h.mu.Unlock()
	return statusAnswer(p.ID, statusReply{Connected: true, Version: res.Version}), nil
}

func (h *cqlHandlers) openStoredTunnel(ctx context.Context, label string, sc storedConnection, t rcTarget, typed *typedCredentials, staged stagedContent) (string, error) {
	if h.tunnels == nil {
		return "", cqlai.ErrTunnel
	}
	var hop struct{ host, port, dstAddr, dstPort string }
	for _, f := range []struct {
		from string
		to   *string
	}{
		{sc.SSH.Host, &hop.host}, {sc.SSH.Port, &hop.port}, {sc.SSH.DstAddr, &hop.dstAddr}, {sc.SSH.DstPort, &hop.dstPort},
	} {
		v, err := sc.x.strict(f.from)
		if err != nil {
			return "", err
		}
		*f.to = v
	}
	port, err := strconv.Atoi(strings.TrimSpace(hop.port))
	if hop.port == "" {
		port, err = 22, nil
	}
	if err != nil {
		return "", sshtunnel.ErrInvalidRequest
	}
	req := sshtunnel.OpenRequest{Host: hop.host, Port: port, DstAddr: t.Host, DstPort: t.Port}
	if hop.dstAddr != "" {
		req.DstAddr = hop.dstAddr
	}
	if n, err := strconv.Atoi(hop.dstPort); err == nil && n > 0 {
		req.DstPort = n
	}
	for _, f := range []struct {
		name string
		to   *string
	}{
		{"sshUsername", &req.Username}, {"sshPassword", &req.Password},
		{"sshPassphrase", &req.Passphrase}, {"sshPrivatekey", &req.PrivateKey},
	} {
		if *f.to, err = h.open(ctx, sc, f.name); err != nil {
			return "", err
		}
	}
	for _, v := range []*string{&req.Username, &req.Password, &req.Passphrase} {
		if *v, err = sc.x.lenient(*v); err != nil {
			return "", err
		}
	}
	req.Username, req.Password, req.Passphrase = typed.ssh(req.Username, req.Password, req.Passphrase)
	if k := staged.of(stageSSHKey); k != "" {
		req.PrivateKey = k
	}
	// A key the Electron app kept is the path of its file, which is read from
	// the stored record and kept as content. Any other text that is not a key
	// is not used.
	if req.PrivateKey != "" && !strings.Contains(req.PrivateKey, "-----BEGIN ") {
		path := req.PrivateKey
		req.PrivateKey = ""
		var kerr error = sshtunnel.ErrKey
		if staged.of(stageSSHKey) == "" && asLegacyPath(path) {
			if req.PrivateKey, kerr = h.legacyContent(ctx, sc, "sshPrivatekey", path, legacyfile.PrivateKey); kerr != nil {
				req.PrivateKey = ""
			}
		}
		if req.PrivateKey == "" && req.Password == "" {
			return "", kerr
		}
	}
	tun, err := h.openTunnel(ctx, label, req)
	if err != nil {
		return "", err
	}
	return tun.ID, nil
}

// release closes a session and its tunnel.
func (h *cqlHandlers) release(ctx context.Context, s *cqlSession) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cqlCloseTimeout)
	defer cancel()
	if s.id != "" && h.cql != nil {
		_ = h.cql.Close(cctx, s.id)
	}
	h.closeTunnel(cctx, s.tunnelID)
	revokeLease(cctx, s.lease)
}

func (h *cqlHandlers) closeSession(ctx context.Context, c Call, id string) (Result, error) {
	if !cqlIDRe.MatchString(id) {
		return Result{}, ErrBadPayload
	}
	key := cqlKey{c.Window, id}
	h.mu.Lock()
	s := h.sessions[key]
	delete(h.sessions, key)
	cancel := h.pending[key]
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	h.cancelJob(key)
	if s != nil {
		h.release(ctx, s)
	}
	return Result{}, nil
}

// closeTunnelOf ends the SSH tunnel of the session the page calls by a
// connection ID, as the Electron app did when a connection was disconnected
// or a test failed. Tunnels are opened by pty:create and pty:test-connection,
// and the latter closes its own, so only a session's can be left. A tunnel of
// another window, or none, is a no-op; the answer never says which.
func (h *cqlHandlers) closeTunnelOf(ctx context.Context, c Call, id string) (Result, error) {
	if !cqlIDRe.MatchString(id) {
		return Result{}, ErrBadPayload
	}
	key := cqlKey{c.Window, id}
	h.mu.Lock()
	var tunnelID string
	if s := h.sessions[key]; s != nil {
		tunnelID, s.tunnelID = s.tunnelID, ""
	}
	h.mu.Unlock()
	h.closeTunnel(ctx, tunnelID)
	return Result{}, nil
}

func (h *cqlHandlers) session(c Call, id string) (*cqlSession, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[cqlKey{c.Window, id}]
	if !ok {
		return nil, false
	}
	cp := *s
	return &cp, true
}

type pagingPayload struct {
	ID    string `json:"id"`
	Value int    `json:"value"`
}

func (h *cqlHandlers) setPaging(_ context.Context, c Call, p pagingPayload) (Result, error) {
	if !cqlIDRe.MatchString(p.ID) || p.Value < 1 || p.Value > cqlMaxPageSize {
		return Result{}, ErrBadPayload
	}
	h.mu.Lock()
	if s := h.sessions[cqlKey{c.Window, p.ID}]; s != nil {
		s.pageSize, s.pagingOff = p.Value, false
	}
	h.mu.Unlock()
	return Result{}, nil
}

// infoQuery reads what the terminal shows when a session starts.
const infoQuery = "SELECT cluster_name, data_center, rack FROM system.local"

func (h *cqlHandlers) getInfo(ctx context.Context, c Call, id string) (Result, error) {
	if !cqlIDRe.MatchString(id) {
		return Result{}, ErrBadPayload
	}
	gone := Result{Value: map[string]any{"success": false}}
	s, ok := h.session(c, id)
	if !ok || h.cql == nil {
		return gone, nil
	}
	res, err := h.cql.Execute(ctx, s.id, cqlai.ExecuteRequest{Statement: infoQuery, PageSize: 1})
	if err != nil || res.Error != nil {
		return gone, nil
	}
	data := map[string]any{"host": s.host, "clusterName": "", "datacenter": "", "rack": "", "username": s.username}
	if len(res.Rows) > 0 {
		for i, col := range res.Columns {
			key := map[string]string{"cluster_name": "clusterName", "data_center": "datacenter", "rack": "rack"}[col.Name]
			if str, ok := res.Rows[0][i].(string); ok && key != "" {
				data[key] = str
			}
		}
	}
	return Result{Value: map[string]any{"success": true, "data": data}}, nil
}

// ---- statements ----

type commandPayload struct {
	ID       string `json:"id"`
	Cmd      string `json:"cmd"`
	BlockID  string `json:"blockID"`
	IsSource bool   `json:"isSourceCommand"`
	// StopOnError ends a file run at its first failed statement.
	StopOnError bool `json:"stopOnError"`
}

type fetchPayload struct {
	ID          string `json:"id"`
	QueryID     string `json:"queryID"`
	SubOutputID string `json:"subOutputID"`
	BlockID     string `json:"blockID"`
}

func dataAnswer(id string, d dataReply) Result {
	return Result{Replies: []Reply{{Channel: "pty:data:" + id, Payload: d}}}
}

func (h *cqlHandlers) command(ctx context.Context, c Call, p commandPayload) (Result, error) {
	if !cqlIDRe.MatchString(p.ID) || !validBlockID(p.BlockID) || !utf8.ValidString(p.Cmd) {
		return Result{}, ErrBadPayload
	}
	stmt := strings.TrimSpace(p.Cmd)
	if lower := strings.ToLower(strings.TrimRight(stmt, "; ")); lower == "quit" || lower == "exit" {
		return Result{}, nil // the page closes the session itself
	}
	reply := func(o cqlOutput) (Result, error) {
		return dataAnswer(p.ID, dataReply{Output: o, BlockID: p.BlockID}), nil
	}
	// A file run is waited for on its own channel, session or not.
	if p.IsSource {
		return h.sourceCommand(c, p)
	}
	if _, ok := h.session(c, p.ID); !ok || h.cql == nil {
		return reply(failedOutput(stmt, cqlai.ErrNotFound))
	}
	if stmt == "" {
		return reply(failedOutput(stmt, cqlai.ErrInvalidRequest))
	}
	if h.xfer != nil && cqlai.IsCopy(stmt) {
		return h.copyCommand(c, p, stmt)
	}
	return reply(h.statementOutput(ctx, c, p, stmt))
}

// statementOutput runs one statement of a session, whatever it is: a shell
// command, USE, DESCRIBE or CQL, and returns what the terminal block shows.
func (h *cqlHandlers) statementOutput(ctx context.Context, c Call, p commandPayload, stmt string) cqlOutput {
	s, ok := h.session(c, p.ID)
	if !ok || h.cql == nil {
		return failedOutput(stmt, cqlai.ErrNotFound)
	}
	if stmt == "" {
		return failedOutput(stmt, cqlai.ErrInvalidRequest)
	}
	if sc, ok := parseSchema(stmt); ok {
		res, _ := h.schemaCommand(ctx, c, p, stmt, sc)
		if len(res.Replies) == 1 {
			if d, ok := res.Replies[0].Payload.(dataReply); ok {
				return d.Output
			}
		}
		return failedOutput(stmt, cqlai.ErrExecute)
	}
	if sh, ok := parseShell(stmt); ok {
		msg := shellText(sh.name)
		if sh.kind != shellUnavailable {
			h.mu.Lock()
			live := h.sessions[cqlKey{c.Window, p.ID}]
			if live == nil {
				h.mu.Unlock()
				return failedOutput(stmt, cqlai.ErrNotFound)
			}
			msg = live.apply(sh)
			h.mu.Unlock()
		}
		return shellOutput(stmt, sh, msg)
	}
	res, err := h.cql.Execute(ctx, s.id, cqlai.ExecuteRequest{
		Statement: stmt, PageSize: s.pageSize, Consistency: s.consistency, Trace: s.tracing,
	})
	if err != nil {
		return failedOutput(stmt, err)
	}
	return resultOutput(stmt, res)
}

// traceDeadlineOf reads limit.traceWaitSeconds, whole seconds from 1 to 60.
// Anything else is the default.
func traceDeadlineOf(cfg interface {
	Get(ctx context.Context, section, key string) (value string, found bool, err error)
}) func(context.Context) time.Duration {
	return func(ctx context.Context) time.Duration {
		if cfg == nil {
			return defaultTraceDeadline
		}
		v, _, err := cfg.Get(ctx, "limit", "traceWaitSeconds")
		if err != nil {
			return defaultTraceDeadline
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 1 || n > int(maxTraceDeadline/time.Second) {
			return defaultTraceDeadline
		}
		return time.Duration(n) * time.Second
	}
}

// readTrace reads a trace session. Cassandra writes a trace after it has
// answered, so one that is not complete is asked for again until the deadline;
// what was read by then is returned, not Complete. It fails when the session
// was busy with statements all along, as that says nothing about the trace.
func (h *cqlHandlers) readTrace(ctx context.Context, id, traceID string) (cqlai.QueryTrace, error) {
	last := cqlai.QueryTrace{Session: cqlai.TraceSession{SessionID: traceID}, Events: []cqlai.TraceEvent{}}
	deadline := time.Now().Add(h.traceDeadline(ctx))
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	read := false
	for pause := h.traceWait; ; pause = min(2*pause, traceMaxWait) {
		t, err := h.cql.QueryTrace(rctx, id, traceID)
		switch {
		case err == nil && t.Complete:
			return t, nil
		case ctx.Err() != nil:
			return cqlai.QueryTrace{}, ctx.Err()
		case err == nil:
			last, read = t, true
		case errors.Is(err, cqlai.ErrNoTrace):
			read = true
		case !errors.Is(err, cqlai.ErrBusy):
			// A failure, or the deadline in the middle of a read.
			if len(last.Events) > 0 || read && rctx.Err() != nil {
				return last, nil
			}
			return cqlai.QueryTrace{}, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			if !read {
				return cqlai.QueryTrace{}, err
			}
			return last, nil
		}
		select {
		case <-ctx.Done():
			return cqlai.QueryTrace{}, ctx.Err()
		case <-time.After(min(pause, left)):
		}
	}
}

// sourceText is what a refused file run says. cqlai splits and runs the
// statements of a file in packages that are not public, so this build cannot
// run one; a statement-by-statement run built here would have its own splitter
// to get right (strings, comments, $$ bodies, batches).
const sourceText = "running a file of CQL statements is not available in this build"

// sourceRefused answers a file run on the channel the page waits on, complete,
// so the page ends the run instead of waiting for progress that never comes.
func sourceRefused(id, blockID string) Result {
	return Result{Replies: []Reply{{Channel: "cql:file:execute:data:" + id, Payload: map[string]any{
		"output": map[string]any{
			"success": false, "isComplete": true, "cancelled": false,
			"statementsTotal": 0, "statementsRun": 0, "statementsFailed": 1,
			"errors": []string{sourceText},
		},
		"blockID": blockID,
	}}}}
}

type stopPayloadAnswer struct {
	Output stopOutput `json:"output"`
}

type stopOutput struct {
	Success   bool `json:"success"`
	Cancelled bool `json:"cancelled"`
}

// stopSource is the page's stop button of a running file or COPY. It stops
// the job the session has, waiting a little for it to end, and the statement
// the session is running, if any, and always answers so the page's work area
// is released.
func (h *cqlHandlers) stopSource(ctx context.Context, c Call, id string) (Result, error) {
	if !cqlIDRe.MatchString(id) {
		return Result{}, ErrBadPayload
	}
	cancelled := h.stopJob(cqlKey{c.Window, id})
	if s, ok := h.session(c, id); ok && h.cql != nil {
		if ran, _ := h.cql.Cancel(ctx, s.id); ran {
			cancelled = true
		}
	}
	return Result{Replies: []Reply{{
		Channel: PtyStopSource + ":" + id,
		Payload: stopPayloadAnswer{Output: stopOutput{Success: true, Cancelled: cancelled}},
	}}}, nil
}

type tracingPayload struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connectionID"`
	SessionID    string `json:"sessionID"`
}

var traceSessionRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

type tracingReply struct {
	Result       tracingResult `json:"result"`
	ConnectionID string        `json:"connectionID"`
}

type tracingResult struct {
	Success bool             `json:"success"`
	Data    cqlai.QueryTrace `json:"data"`
}

// queryTracing answers the trace button of a block: the trace session the
// statement's output named, as the events and the session summary the tracing
// tab draws. A trace that is not complete at the deadline, or not there at all,
// is answered as such, with the events there are. Anything else, a session ID
// that is not a UUID, an oversize or failed read, is the empty answer (null)
// the page takes as no result; nothing of the cluster's error is passed on.
func (h *cqlHandlers) queryTracing(ctx context.Context, c Call, p tracingPayload) (Result, error) {
	if !cqlIDRe.MatchString(p.ID) || !cqlIDRe.MatchString(p.ConnectionID) {
		return Result{}, ErrBadPayload
	}
	channel := "connection:query-tracing:" + p.ID
	empty := Result{Replies: []Reply{{Channel: channel, Payload: nil}}}
	if !traceSessionRe.MatchString(p.SessionID) {
		return empty, nil
	}
	s, ok := h.session(c, p.ConnectionID)
	if !ok || h.cql == nil {
		return empty, nil
	}
	t, err := h.readTrace(ctx, s.id, strings.ToLower(p.SessionID))
	if err != nil {
		return empty, nil
	}
	return Result{Replies: []Reply{{Channel: channel, Payload: tracingReply{
		Result: tracingResult{Success: true, Data: t}, ConnectionID: p.ConnectionID,
	}}}}, nil
}

func (h *cqlHandlers) fetchNext(ctx context.Context, c Call, p fetchPayload) (Result, error) {
	if !cqlIDRe.MatchString(p.ID) || !validBlockID(p.BlockID) || !validBlockID(p.SubOutputID) || len(p.QueryID) > 128 || p.QueryID == "" {
		return Result{}, ErrBadPayload
	}
	reply := func(o cqlOutput) (Result, error) {
		return dataAnswer(p.ID, dataReply{Output: o, BlockID: p.BlockID, SubOutputID: p.SubOutputID, FromNextPage: true}), nil
	}
	s, ok := h.session(c, p.ID)
	if !ok || h.cql == nil {
		return reply(failedOutput("select", cqlai.ErrNotFound))
	}
	res, err := h.cql.NextPage(ctx, s.id, p.QueryID, 0)
	if err != nil {
		return reply(failedOutput("select", err))
	}
	return reply(resultOutput("select", res))
}

// validBlockID accepts what the page makes block IDs of; empty is allowed.
func validBlockID(s string) bool {
	return s == "" || len(s) <= 64 && cqlIDRe.MatchString(s)
}

// ---- output in the shape of the terminal blocks ----

type dataReply struct {
	Output       cqlOutput `json:"output"`
	BlockID      string    `json:"blockID"`
	SubOutputID  string    `json:"subOutputID,omitempty"`
	FromNextPage bool      `json:"fromNextPage,omitempty"`
}

type cqlOutput struct {
	Success      bool        `json:"success"`
	Identifier   string      `json:"identifier,omitempty"`
	SecondToken  string      `json:"secondToken,omitempty"`
	ThirdToken   string      `json:"thirdToken,omitempty"`
	Error        string      `json:"error,omitempty"`
	Code         int         `json:"code,omitempty"`
	AllCompleted bool        `json:"allCompleted"`
	Data         *cqlOutData `json:"data,omitempty"`
}

type cqlOutData struct {
	Rows    []orderedRow `json:"rows"`
	HasMore *bool        `json:"hasMore,omitempty"`
	QueryID string       `json:"queryId,omitempty"`
	Message string       `json:"message,omitempty"`
	// TraceSessionID is the trace session of a traced statement; the page
	// asks pty:query-tracing with it.
	TraceSessionID string `json:"traceSessionId,omitempty"`
}

// orderedRow is a row as an object whose keys follow the column order, which
// is the order the table shows them in.
type orderedRow struct {
	cols []cqlai.Column
	vals []any
}

func (r orderedRow) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, c := range r.cols {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(c.Name)
		v, err := json.Marshal(r.vals[i])
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

func tokens(stmt string) (first, second, third string) {
	f := strings.Fields(strings.TrimRight(strings.TrimSpace(stmt), ";"))
	get := func(i int) string {
		if i < len(f) && len(f[i]) <= 32 {
			return f[i]
		}
		return ""
	}
	return strings.ToUpper(get(0)), get(1), get(2)
}

func failedOutput(stmt string, err error) cqlOutput {
	id, second, third := tokens(stmt)
	return cqlOutput{Identifier: id, SecondToken: second, ThirdToken: third, Error: failureText(err), AllCompleted: true}
}

func resultOutput(stmt string, res cqlai.ExecuteResult) cqlOutput {
	id, second, third := tokens(stmt)
	out := cqlOutput{Identifier: id, SecondToken: second, ThirdToken: third}
	if res.Error != nil {
		out.Error, out.Code, out.AllCompleted = res.Error.Message, res.Error.Code, true
		return out
	}
	out.Success = true
	data := &cqlOutData{Rows: make([]orderedRow, 0, len(res.Rows))}
	for _, row := range res.Rows {
		if len(row) == len(res.Columns) {
			data.Rows = append(data.Rows, orderedRow{cols: res.Columns, vals: row})
		}
	}
	if id == "SELECT" {
		more := res.Cursor != ""
		data.HasMore, data.QueryID = &more, res.Cursor
		out.AllCompleted = !more
	} else {
		out.AllCompleted = true
	}
	data.TraceSessionID = res.TraceID
	out.Data = data
	return out
}
