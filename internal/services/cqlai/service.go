package cqlai

import "context"

// Service is the part of the manager the webview may use. It is the only
// type of this package registered with Wails. Its exported method set is part
// of the security boundary (see TestService_BoundSurface): do not add methods
// that return credentials, hosts or page states, that take a file path, or
// that run anything outside Execute's statement, and do not embed Manager.
//
// The webview names sessions by the opaque ID Connect returned; errors are
// bare sentinels.
type Service struct {
	m *Manager
}

// NewService returns the webview facade over m.
func NewService(m *Manager) *Service { return &Service{m: m} }

// Connect opens a session.
func (s *Service) Connect(ctx context.Context, req ConnectRequest) (ConnectResult, error) {
	r, err := s.m.Connect(ctx, req)
	return r, public(err)
}

// Close closes one session, aborting a running statement.
func (s *Service) Close(ctx context.Context, id string) error {
	return public(s.m.Close(ctx, id))
}

// CloseAll closes every session.
func (s *Service) CloseAll(ctx context.Context) error {
	return public(s.m.CloseAll(ctx))
}

// Execute runs one statement and returns its first page.
func (s *Service) Execute(ctx context.Context, id string, req ExecuteRequest) (ExecuteResult, error) {
	r, err := s.m.Execute(ctx, id, req)
	return r, public(err)
}

// NextPage returns the page after the one that gave out cursor.
func (s *Service) NextPage(ctx context.Context, id, cursor string, timeoutSeconds int) (ExecuteResult, error) {
	r, err := s.m.NextPage(ctx, id, cursor, timeoutSeconds)
	return r, public(err)
}

// Cancel aborts the statement running on a session and reports whether there
// was one.
func (s *Service) Cancel(ctx context.Context, id string) (bool, error) {
	ok, err := s.m.Cancel(ctx, id)
	return ok, public(err)
}

// Keyspaces lists the keyspaces.
func (s *Service) Keyspaces(ctx context.Context, id string) ([]KeyspaceInfo, error) {
	r, err := s.m.Keyspaces(ctx, id)
	return r, public(err)
}

// Tables lists the tables of a keyspace.
func (s *Service) Tables(ctx context.Context, id, keyspace string) ([]TableSummary, error) {
	r, err := s.m.Tables(ctx, id, keyspace)
	return r, public(err)
}

// Metadata reads the schema tree of the cluster: keyspaces, tables, columns
// and keys, with no node address.
func (s *Service) Metadata(ctx context.Context, id string) (ClusterMetadata, error) {
	r, err := s.m.Metadata(ctx, id)
	return r, public(err)
}

// Objects lists the views, indexes, types, functions, aggregates and triggers
// of a keyspace by kind.
func (s *Service) Objects(ctx context.Context, id, keyspace string) (map[string][]string, error) {
	r, err := s.m.Objects(ctx, id, keyspace)
	return r, public(err)
}

// Table describes one table.
func (s *Service) Table(ctx context.Context, id, keyspace, table string) (TableDetail, error) {
	r, err := s.m.Table(ctx, id, keyspace, table)
	return r, public(err)
}

// DDL returns the CREATE statements of the cluster, a keyspace or one object.
func (s *Service) DDL(ctx context.Context, id, kind, keyspace, name string) (string, error) {
	r, err := s.m.DDL(ctx, id, kind, keyspace, name)
	return r, public(err)
}

// Trace returns the trace of the last statement run with Trace set.
func (s *Service) Trace(ctx context.Context, id string) (Trace, error) {
	r, err := s.m.Trace(ctx, id)
	return r, public(err)
}

// QueryTrace returns the trace session of a traced statement by the ID that
// ExecuteResult.TraceID carried.
func (s *Service) QueryTrace(ctx context.Context, id, traceID string) (QueryTrace, error) {
	r, err := s.m.QueryTrace(ctx, id, traceID)
	return r, public(err)
}

// UseKeyspace sets the session's current keyspace.
func (s *Service) UseKeyspace(ctx context.Context, id, keyspace string) error {
	return public(s.m.UseKeyspace(ctx, id, keyspace))
}

// TestConnection connects, reads the version and data centers and closes the
// session again.
func (s *Service) TestConnection(ctx context.Context, req ConnectRequest) (TestResult, error) {
	r, err := s.m.TestConnection(ctx, req)
	return r, public(err)
}

// Status reports whether a session is idle or busy, and the server version.
func (s *Service) Status(ctx context.Context, id string) (Status, error) {
	r, err := s.m.Status(ctx, id)
	return r, public(err)
}

// Ask turns a question in plain language into CQL on a session's schema. The
// CQL is returned, never run. The provider and its key are read in Go.
func (s *Service) Ask(ctx context.Context, id, question string) (AIAnswer, error) {
	r, err := s.m.Ask(ctx, id, question)
	return r, public(err)
}

// Reply answers a clarification, or asks a follow-up, in a conversation Ask
// started on the same session.
func (s *Service) Reply(ctx context.Context, id, conversationID, reply string) (AIAnswer, error) {
	r, err := s.m.Reply(ctx, id, conversationID, reply)
	return r, public(err)
}
