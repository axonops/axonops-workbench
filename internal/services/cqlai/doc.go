// Package cqlai runs CQL against Cassandra for the webview by calling the
// public packages of github.com/axonops/cqlai (pkg/db) directly, with no
// cqlai-node FFI layer.
//
// Manager does the work for Go code. Service is the only type meant to be
// bound to the webview: Connect, Close, CloseAll, Execute, NextPage, Cancel,
// the metadata getters and Status. A session is named by the opaque ID
// Connect returned, a paged result by the opaque cursor Execute returned.
//
// Driver and Session are the narrow interfaces the Manager needs from cqlai.
// The cqlai implementation is real.go; tests use a fake.
//
// The real driver. real.go is built with -tags cqlai_public and is, with its
// tests, all of this package that imports github.com/axonops/cqlai (the version
// is in go.mod). The Makefile sets the tag (CQLAI_TAG), so the app has the real
// driver. Without it NewDriver returns a placeholder whose Connect fails with
// ErrUnsupported: make build CQLAI_TAG= builds that, and a plain go build or
// go test does too, so real.go and its tests need the tag:
//
//	go test -race -tags cqlai_public ./internal/services/cqlai/
//
// Secrets. The password and the PEM material of a TLS client certificate are
// call arguments, or read from the keychain slot of a saved connection by
// SecretsID. They are used for one Connect and never stored, logged or
// returned. Errors that reach the webview are this package's sentinels; the
// text of cqlai and gocql errors (which names hosts and quotes statements)
// stays in Go. The one exception is a Cassandra statement error, which the
// user must see to fix the statement: Execute returns its code and message in
// ExecuteResult.Error, capped, as data and not as a Go error.
//
// Bounds. The number of sessions, the statement size, the rows and encoded
// bytes of one page, the cursors a session keeps, every timeout and the
// number of driver calls in flight are capped (see Limits). cqlai's connect
// and metadata calls take no context: they run in a goroutine that is
// abandoned when the caller's context ends, and a session that arrives after
// the caller gave up is closed. Only Execute and NextPage stop the server
// request when cancelled. A connect holds a session and a call slot until the
// driver returns and cqlai tries up to three protocol versions in turn, so
// connect timeouts are capped by Limits.MaxConnectTimeout.
//
// Closing. Close, CloseAll, Shutdown and a failed keyspace switch abort the
// running call and close the driver session, but never under a call that is
// still inside the driver (a keyspace switch assigns a new session when it
// returns): that call's goroutine closes the session once the driver returns,
// before it releases its slot. A call that ignores its context therefore keeps
// the session open until it returns.
//
// Names. Keyspace, table and object names are limited to letters, digits and
// underscores (a trigger is table.trigger), which is all Cassandra allows in
// system_schema; host names to ASCII letters, digits and . _ : - [ ] %.
//
// The driver's private folder (config file, short-lived TLS key files) must
// not lie inside any files root the webview can read; see newCQLDriver in
// cmd/workbench.
//
// One call at a time per session: cqlai's Session keeps unsynchronised
// per-session state (page size, trace ids), so a second call on a busy session
// is refused with ErrBusy. Cancel is the exception and aborts the running one.
//
// COPY TO and FROM a CSV file and the statement-by-statement run of a CQL file
// are written here on top of Execute and NextPage (Transfer, SplitStatements),
// because cqlai's own are not public; the files are dialog grants only.
//
// Not ported, because the logic lives in cqlai-node's cgo main package or in
// cqlai's internal packages and is not public: several statements in one
// Execute, the shell commands (the ipc layer answers some of them), cqlshrc
// files (the ipc layer reads the host, port, TLS and timeout options),
// variables files and the host list.
//
// A trace by session ID is read here with fixed queries on system_traces
// (QueryTrace); the ID of a traced statement is read from cqlai's unexported
// trace IDs (real.go, lastTraceID).
//
// Vault credentials are not read here either (cqlai only reads them from the
// process environment): the ipc layer reads the username and password from
// Vault or OpenBao with internal/services/vault and hands them over as a plain
// username and password, so a ConnectRequest that names a VaultPath is still
// refused.
package cqlai
