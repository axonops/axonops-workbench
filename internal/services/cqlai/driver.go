package cqlai

import (
	"context"
	"time"
)

// SSLParams is the TLS setup of a connection, with the PEM content of its
// files already resolved (from the request or from redeemed grants).
type SSLParams struct {
	Enabled            bool
	HostVerification   bool
	InsecureSkipVerify bool
	AllowLegacyCN      bool
	CACert             []byte
	ClientCert         []byte
	ClientKey          []byte
}

// ConnectParams is everything Driver.Open needs. Host is a name or address
// the webview supplied, or 127.0.0.1 with the local port of an SSH tunnel.
type ConnectParams struct {
	Host           string
	Port           int
	Username       string
	Password       string
	Keyspace       string
	Consistency    string
	SSL            SSLParams
	ConnectTimeout time.Duration
	RequestTimeout time.Duration
}

// Driver opens sessions. NewDriver is the cqlai implementation.
type Driver interface {
	// Open connects. It may ignore ctx (cqlai's constructor does); the
	// Manager does not wait for it past the caller's deadline and closes a
	// session that arrives late.
	Open(ctx context.Context, p ConnectParams) (Session, error)
}

// Column is a result column and its CQL type.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// PageRequest is one page of a statement.
type PageRequest struct {
	Statement   string
	Consistency string
	PageSize    int
	PageState   []byte
	Trace       bool
}

// Page is one page of rows. Rows hold JSON-safe values in the order of
// Columns. PageState is nil after the last page and never leaves Go.
type Page struct {
	Columns   []Column
	Rows      [][]any
	PageState []byte
	Warnings  []string
	Keyspace  string
	// TraceID is the Cassandra trace session of the statement, a UUID, when
	// the request asked for a trace and the driver can tell which it is.
	TraceID string
}

// KeyspaceInfo describes a keyspace.
type KeyspaceInfo struct {
	Name        string            `json:"name"`
	Replication map[string]string `json:"replication,omitempty"`
	Virtual     bool              `json:"virtual"`
}

// TableSummary names a table of a keyspace.
type TableSummary struct {
	Name    string `json:"name"`
	Virtual bool   `json:"virtual"`
}

// ColumnInfo describes a column of a table.
type ColumnInfo struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Kind     string `json:"kind"`
	Position int    `json:"position"`
	// ClusteringOrder is "asc" or "desc" for a clustering column, else "none".
	ClusteringOrder string `json:"clusteringOrder"`
}

// TableDetail describes a table.
type TableDetail struct {
	Keyspace       string       `json:"keyspace"`
	Name           string       `json:"name"`
	Columns        []ColumnInfo `json:"columns"`
	PartitionKeys  []string     `json:"partitionKeys"`
	ClusteringKeys []string     `json:"clusteringKeys"`
}

// Info is what a connection test reports.
type Info struct {
	Version     string   `json:"version"`
	Datacenter  string   `json:"datacenter"`
	Datacenters []string `json:"datacenters"`
}

// Trace is the trace of the last traced statement of a session.
type Trace struct {
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

// QueryTrace is one trace session of the cluster: what system_traces holds for
// a traced statement. Nothing in it names the client or carries the
// statement's parameters.
type QueryTrace struct {
	Session TraceSession `json:"session"`
	Events  []TraceEvent `json:"events"`
	// Complete is false while the coordinator has not closed the trace: there
	// may be more events to come.
	Complete bool `json:"complete"`
}

// TraceSession is the summary of a trace session. Duration is in microseconds.
type TraceSession struct {
	SessionID   string `json:"sessionId"`
	Command     string `json:"command,omitempty"`
	Coordinator string `json:"coordinator"`
	Duration    int64  `json:"duration"`
	StartedAt   string `json:"startedAt"`
	Request     string `json:"request,omitempty"`
}

// TraceEvent is one step of a trace session, in the keys the trace panel
// reads. SourceElapsed is in microseconds.
type TraceEvent struct {
	Activity      string `json:"activity"`
	EventID       string `json:"event_id"`
	Timestamp     string `json:"timestamp"`
	Source        string `json:"source"`
	SourceElapsed int64  `json:"source_elapsed"`
	SourcePort    int    `json:"source_port,omitempty"`
	Thread        string `json:"thread,omitempty"`
	SessionID     string `json:"session_id"`
}

// Session is one open cqlai session. The Manager never calls two methods at
// once on a Session and closes it exactly once.
type Session interface {
	// Query runs one statement and reads one page. It stops when ctx ends.
	Query(ctx context.Context, req PageRequest) (Page, error)
	// Keyspaces lists the keyspaces.
	Keyspaces(ctx context.Context) ([]KeyspaceInfo, error)
	// Tables lists the tables of a keyspace.
	Tables(ctx context.Context, keyspace string) ([]TableSummary, error)
	// Objects lists the names of what a keyspace holds besides its tables,
	// by kind (views, indexes, types, functions, aggregates, triggers).
	Objects(ctx context.Context, keyspace string) (map[string][]string, error)
	// Table describes a table.
	Table(ctx context.Context, keyspace, table string) (TableDetail, error)
	// DDL is the CREATE statements of a schema object. kind is one of
	// DDLKinds: cluster (keyspace and name empty), keyspace (name empty),
	// tables, views, indexes, types, functions, aggregates or triggers.
	DDL(ctx context.Context, kind, keyspace, name string) (string, error)
	// Info reports the version and the data centers of the cluster.
	Info(ctx context.Context) (Info, error)
	// Use makes keyspace the session's keyspace (empty clears it). On error
	// the session is unusable and the Manager closes it.
	Use(ctx context.Context, keyspace string) error
	// Trace is the trace of the last statement run with Trace set. It returns
	// ErrNoTrace when there is none.
	Trace(ctx context.Context) (Trace, error)
	// QueryTrace reads one trace session by its ID, a UUID the Manager has
	// checked. It returns ErrNoTrace when the cluster has none by that ID,
	// or none written yet, and what there is, not Complete, when the
	// coordinator is still writing it.
	QueryTrace(ctx context.Context, traceID string) (QueryTrace, error)
	// Version is the Cassandra release version.
	Version() string
	// Close ends the session.
	Close()
}
