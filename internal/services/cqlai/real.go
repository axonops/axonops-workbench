//go:build cqlai_public

package cqlai

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unsafe"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	cqlaiai "github.com/axonops/cqlai/pkg/ai"
	"github.com/axonops/cqlai/pkg/config"
	"github.com/axonops/cqlai/pkg/db"
	cqlsession "github.com/axonops/cqlai/pkg/session"
)

// Driver implementation over github.com/axonops/cqlai/pkg/db.
//
// cqlai's only constructor (db.NewSessionWithOptions) starts from the user's
// own configuration (cqlshrc, cqlai.json, CASSANDRA_* and CQLAI_* variables)
// and lays the options over it. This driver therefore always passes a
// service-owned empty config file, a non-nil SSL config, explicit timeouts
// and consistency, and refuses to connect without complete credentials when
// the environment or a cqlshrc holds some (ErrAmbientConfig), so those are
// never sent to a host the webview chose. What it cannot override from here:
// keyspace from CASSANDRA_KEYSPACE or CQLAI_KEYSPACE when the request has
// none. cqlai's debug log is off unless its CLI switches it on, which this
// package never does.

// CQLAIDriver is the Driver backed by cqlai.
type CQLAIDriver struct {
	dir        string
	configFile string
	cfgMu      sync.Mutex
}

const emptyConfig = "{}\n"

// ensureConfig makes sure the service-owned config file is there and empty.
// cqlai falls back to its own defaults (user cassandra, password cassandra)
// when the file cannot be loaded, so a missing or altered file must stop the
// connection rather than be used.
func (d *CQLAIDriver) ensureConfig() error {
	d.cfgMu.Lock()
	defer d.cfgMu.Unlock()
	if b, err := os.ReadFile(d.configFile); err == nil && string(b) == emptyConfig {
		return nil
	}
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(d.configFile, []byte(emptyConfig), 0o600)
}

// NewDriver returns the cqlai Driver. dir is a private folder (0700) for the
// empty config file and for the short-lived PEM files of a TLS connection;
// "" creates one in the system temp folder, which Close removes. The folder
// holds the TLS private key during a connect, so it must not lie inside
// anything the webview can read or write (a files root).
func NewDriver(dir string) (*CQLAIDriver, error) {
	var err error
	if dir == "" {
		if dir, err = os.MkdirTemp("", "axonops-cqlai-"); err != nil {
			return nil, err
		}
	} else if dir, err = os.MkdirTemp(dir, "cqlai-"); err != nil {
		return nil, err
	}
	cf := filepath.Join(dir, "cqlai.json")
	d := &CQLAIDriver{dir: dir, configFile: cf}
	if err := d.ensureConfig(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return d, nil
}

// Close removes the driver's folder.
func (d *CQLAIDriver) Close() error { return os.RemoveAll(d.dir) }

// ambientAuth reports whether cqlai would find credentials outside the
// options: in the environment or in a cqlshrc (which may name a credentials
// file). The check is deliberately crude and errs towards true.
func ambientAuth() bool {
	for _, k := range []string{"CASSANDRA_USERNAME", "CASSANDRA_PASSWORD", "CQLAI_USERNAME", "CQLAI_PASSWORD"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	paths := []string{
		filepath.Join(os.Getenv("HOME"), ".cassandra", "cqlshrc"),
		filepath.Join(os.Getenv("HOME"), ".cqlshrc"),
	}
	if rc := os.Getenv("CQLSH_RC"); rc != "" {
		paths = []string{rc}
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
		_ = f.Close()
		if rcMentionsCredentials(string(b)) {
			return true
		}
	}
	return false
}

func secondsCeil(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// writePEM writes the TLS material to files only this process can read, for
// cqlai to load by path, and returns the paths and the cleanup.
func (d *CQLAIDriver) writePEM(s SSLParams) (ca, cert, key string, cleanup func(), err error) {
	dir, err := os.MkdirTemp(d.dir, "tls-")
	if err != nil {
		return "", "", "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	write := func(name string, b []byte) (string, error) {
		if len(b) == 0 {
			return "", nil
		}
		p := filepath.Join(dir, name)
		return p, os.WriteFile(p, b, 0o600)
	}
	if ca, err = write("ca.pem", s.CACert); err == nil {
		if cert, err = write("cert.pem", s.ClientCert); err == nil {
			key, err = write("key.pem", s.ClientKey)
		}
	}
	if err != nil {
		cleanup()
		return "", "", "", func() {}, err
	}
	return ca, cert, key, cleanup, nil
}

// Open implements Driver. cqlai's constructor takes no context, so ctx only
// stops it from starting.
func (d *CQLAIDriver) Open(ctx context.Context, p ConnectParams) (Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if (p.Username == "" || p.Password == "") && ambientAuth() {
		return nil, ErrAmbientConfig
	}
	if err := d.ensureConfig(); err != nil {
		return nil, ErrConnect
	}
	ssl := &config.SSLConfig{}
	if p.SSL.Enabled {
		ca, cert, key, cleanup, err := d.writePEM(p.SSL)
		if err != nil {
			return nil, ErrTLS
		}
		defer cleanup()
		ssl = &config.SSLConfig{
			Enabled: true, CAPath: ca, CertPath: cert, KeyPath: key,
			HostVerification: p.SSL.HostVerification, InsecureSkipVerify: p.SSL.InsecureSkipVerify,
			AllowLegacyCN: p.SSL.AllowLegacyCN,
		}
	}
	s, err := db.NewSessionWithOptions(db.SessionOptions{
		Host: p.Host, Port: p.Port, Keyspace: p.Keyspace,
		Username: p.Username, Password: p.Password,
		Consistency: p.Consistency, SSL: ssl,
		BatchMode:      true, // no schema cache: the metadata getters query on demand
		ConnectTimeout: secondsCeil(p.ConnectTimeout),
		RequestTimeout: secondsCeil(p.RequestTimeout),
		ConfigFile:     d.configFile,
	})
	if err != nil {
		return nil, connectError(err)
	}
	return &realSession{s: s}, nil
}

// connectError maps cqlai's connect failure to a sentinel. gocql's errors are
// flattened to text by cqlai (%v), so the class is read from the text, which
// is then dropped. Only phrases of the server's refusal and of Go's TLS and
// cqlai's TLS setup count: a host name can contain "tls" or "ssl".
func connectError(err error) error {
	t := strings.ToLower(err.Error())
	switch {
	case strings.Contains(t, "and/or password are incorrect"), strings.Contains(t, "bad credentials"),
		strings.Contains(t, "authentication failed"), strings.Contains(t, "failed to authenticate"):
		return ErrAuth
	case strings.Contains(t, "failed to create tls configuration"), strings.Contains(t, "failed to load client certificate"),
		strings.Contains(t, "failed to read ca certificate"), strings.Contains(t, "failed to parse ca certificate"),
		strings.Contains(t, "tls: "), strings.Contains(t, "x509: "), strings.Contains(t, "certificate cn "):
		return &causeError{err: ErrTLS, cause: tlsCause(t)}
	}
	return ErrConnect
}

// tlsCause names what went wrong in a TLS failure, from a fixed set.
func tlsCause(t string) string {
	switch {
	case strings.Contains(t, "failed to load client certificate"):
		return "the client certificate or key could not be loaded"
	case strings.Contains(t, "ca certificate"):
		return "the CA certificate could not be read"
	case strings.Contains(t, "unknown authority"), strings.Contains(t, "certificate is not trusted"):
		return "the server certificate is not trusted; add the cluster's CA certificate to the connection"
	case strings.Contains(t, "legacy common name"):
		return "the server certificate names the host only in its common name; allow legacy common names or use a certificate with SANs"
	case strings.Contains(t, "certificate is valid for"), strings.Contains(t, "not valid for any names"),
		strings.Contains(t, "doesn't contain any ip sans"), strings.Contains(t, "certificate cn "):
		return "the server certificate does not match the host name"
	case strings.Contains(t, "not standards compliant"):
		return "the server certificate is not accepted by the system (macOS requires SANs and a validity under 825 days)"
	case strings.Contains(t, "unsupported protocol version"), strings.Contains(t, "protocol version not supported"):
		return "the node offers only a TLS version older than 1.2"
	case strings.Contains(t, "expired"), strings.Contains(t, "not yet valid"):
		return "the server certificate has expired or is not yet valid"
	case strings.Contains(t, "first record does not look like a tls handshake"):
		return "the node did not answer with TLS"
	case strings.Contains(t, "certificate required"), strings.Contains(t, "bad certificate"):
		return "the node refused the client certificate"
	case strings.Contains(t, "remote error: tls: handshake failure"):
		return "the node ended the handshake; it may need a client certificate or other TLS settings"
	}
	return "the TLS handshake failed"
}

type realSession struct {
	s *db.Session
}

func (r *realSession) Version() string { return r.s.CassandraVersion() }
func (r *realSession) Close()          { r.s.Close() }

// execError maps a driver error: the server's answer to a statement is kept
// as a StatementError, anything else is dropped to a sentinel.
func execError(err error) error {
	if err == nil {
		return nil
	}
	// A context error can wrap the driver's own text: map it, never pass it.
	if errors.Is(err, context.Canceled) {
		return ErrCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, gocql.ErrTimeoutNoResponse) {
		return ErrTimeout
	}
	var re gocql.RequestError
	if errors.As(err, &re) {
		return &StatementError{Code: re.Code(), Message: re.Message()}
	}
	return ErrExecute
}

func (r *realSession) Query(ctx context.Context, req PageRequest) (Page, error) {
	p, err := r.s.QueryPage(ctx, db.PageRequest{
		Statement: req.Statement, Consistency: req.Consistency, PageSize: req.PageSize,
		PageState: req.PageState, Trace: req.Trace,
	})
	if err != nil {
		return Page{}, execError(err)
	}
	out := Page{Keyspace: p.Keyspace, PageState: p.PageState, Warnings: p.Warnings}
	if req.Trace {
		out.TraceID = lastTraceID(r.s)
	}
	for _, c := range p.Columns {
		out.Columns = append(out.Columns, Column{Name: c.Name, Type: c.Type})
	}
	out.Rows = convertRows(out.Columns, p.Rows)
	return out, nil
}

// convertRows puts the maps cqlai returns in column order, with every value
// made JSON-safe: db.JSONValue for the CQL types, then safeJSON for what
// JSON or a JavaScript number cannot hold.
func convertRows(cols []Column, rows []map[string]interface{}) [][]any {
	out := make([][]any, 0, len(rows))
	for _, row := range rows {
		vals := make([]any, len(cols))
		for i, c := range cols {
			vals[i] = safeJSON(db.JSONValue(row[c.Name]))
		}
		out = append(out, vals)
	}
	return out
}

// The metadata calls of cqlai take no context; the Manager abandons them when
// the caller's ends.

func (r *realSession) Keyspaces(_ context.Context) ([]KeyspaceInfo, error) {
	l, err := r.s.DescribeKeyspacesQuery()
	if err != nil {
		return nil, ErrExecute
	}
	out := make([]KeyspaceInfo, 0, len(l))
	for _, k := range l {
		out = append(out, KeyspaceInfo{Name: k.Name, Replication: k.Replication, Virtual: k.Virtual})
	}
	return out, nil
}

func (r *realSession) Tables(ctx context.Context, keyspace string) ([]TableSummary, error) {
	if r.s.IsVirtualKeyspace(keyspace) {
		l, err := r.s.DescribeTablesQuery(keyspace)
		if err != nil {
			return nil, ErrExecute
		}
		out := make([]TableSummary, 0, len(l))
		for _, t := range l {
			out = append(out, TableSummary{Name: t.Name, Virtual: true})
		}
		return out, nil
	}
	iter := r.s.Query("SELECT table_name FROM system_schema.tables WHERE keyspace_name = ?", keyspace).IterContext(ctx)
	var out []TableSummary
	var name string
	for iter.Scan(&name) {
		out = append(out, TableSummary{Name: name})
	}
	if err := iter.Close(); err != nil {
		return nil, execError(err)
	}
	return out, nil
}

var _ SchemaReader = (*realSession)(nil)

// Schema implements SchemaReader with two queries for the regular keyspaces
// and two for the virtual ones; the driver pages through the rows.
func (r *realSession) Schema(ctx context.Context) (regular, virtual []SchemaColumn, err error) {
	if regular, err = r.schemaOf(ctx, "system_schema"); err != nil {
		return nil, nil, err
	}
	if virtual, err = r.schemaOf(ctx, "system_virtual_schema"); err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		virtual = nil // before Cassandra 4.0, or not readable: read one by one
	}
	return regular, virtual, nil
}

func (r *realSession) schemaOf(ctx context.Context, schema string) ([]SchemaColumn, error) {
	var out []SchemaColumn
	iter := r.s.Query("SELECT keyspace_name, table_name FROM " + schema + ".tables").PageSize(1000).IterContext(ctx)
	var ks, table string
	for iter.Scan(&ks, &table) {
		out = append(out, SchemaColumn{Keyspace: ks, Table: table, TableOnly: true})
	}
	if err := iter.Close(); err != nil {
		return nil, execError(err)
	}
	iter = r.s.Query("SELECT keyspace_name, table_name, column_name, type, kind, position, clustering_order FROM " + schema + ".columns").PageSize(1000).IterContext(ctx)
	var c ColumnInfo
	for iter.Scan(&ks, &table, &c.Name, &c.Type, &c.Kind, &c.Position, &c.ClusteringOrder) {
		out = append(out, SchemaColumn{Keyspace: ks, Table: table, Column: c})
		c = ColumnInfo{}
	}
	if err := iter.Close(); err != nil {
		return nil, execError(err)
	}
	return out, nil
}

var _ ObjectReader = (*realSession)(nil)

// rowsOf runs one fixed statement and calls each after every row scanned
// into dest, stopping after max rows. A failure other than the end of ctx is
// the caller's to ignore: the part of the tree it fills stays empty.
func (r *realSession) rowsOf(ctx context.Context, stmt string, max int, dest []any, each func()) error {
	iter := r.s.Query(stmt).PageSize(500).IterContext(ctx)
	for n := 0; n < max && iter.Scan(dest...); n++ {
		each()
	}
	if err := iter.Close(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return execError(err)
	}
	return nil
}

// SchemaObjects implements ObjectReader with one query per kind over
// system_schema, each at most maxMetaObjects rows. A kind the server does not
// have, or refuses, is left empty; only the end of ctx fails the read.
func (r *realSession) SchemaObjects(ctx context.Context) (SchemaObjects, error) {
	var out SchemaObjects
	var ks, name string
	var kind, base string

	var views []ViewMeta
	if err := r.rowsOf(ctx, "SELECT keyspace_name, view_name, base_table_name FROM system_schema.views", maxMetaObjects, []any{&ks, &name, &base}, func() {
		views = append(views, ViewMeta{Keyspace: ks, Name: name, BaseTable: base})
	}); err == nil {
		out.Views = views
	} else if ctx.Err() != nil {
		return SchemaObjects{}, err
	}

	var indexes []IndexMeta
	if err := r.rowsOf(ctx, "SELECT keyspace_name, table_name, index_name, kind FROM system_schema.indexes", maxMetaObjects, []any{&ks, &base, &name, &kind}, func() {
		indexes = append(indexes, IndexMeta{Keyspace: ks, Table: base, Name: name, Kind: kind})
	}); err == nil {
		out.Indexes = indexes
	} else if ctx.Err() != nil {
		return SchemaObjects{}, err
	}

	var fieldNames, fieldTypes []string
	var types []TypeMeta
	if err := r.rowsOf(ctx, "SELECT keyspace_name, type_name, field_names, field_types FROM system_schema.types", maxMetaObjects, []any{&ks, &name, &fieldNames, &fieldTypes}, func() {
		types = append(types, TypeMeta{Keyspace: ks, Name: name, FieldNames: fieldNames, FieldTypes: fieldTypes})
		fieldNames, fieldTypes = nil, nil
	}); err == nil {
		out.Types = types
	} else if ctx.Err() != nil {
		return SchemaObjects{}, err
	}

	var argNames, argTypes []string
	var ret, lang string
	var onNull, det, mono bool
	var funcs []FunctionMeta
	each := func() {
		funcs = append(funcs, FunctionMeta{
			Keyspace: ks, Name: name, ArgumentNames: argNames, ArgumentTypes: argTypes,
			ReturnType: ret, Language: lang, CalledOnNullInput: onNull, Deterministic: det, Monotonic: mono,
		})
		argNames, argTypes, det, mono = nil, nil, false, false
	}
	// deterministic and monotonic exist on newer servers only.
	err := r.rowsOf(ctx, "SELECT keyspace_name, function_name, argument_names, argument_types, return_type, language, called_on_null_input, deterministic, monotonic FROM system_schema.functions",
		maxMetaObjects, []any{&ks, &name, &argNames, &argTypes, &ret, &lang, &onNull, &det, &mono}, each)
	if err != nil && ctx.Err() == nil {
		funcs = nil
		err = r.rowsOf(ctx, "SELECT keyspace_name, function_name, argument_names, argument_types, return_type, language, called_on_null_input FROM system_schema.functions",
			maxMetaObjects, []any{&ks, &name, &argNames, &argTypes, &ret, &lang, &onNull}, each)
	}
	if err == nil {
		out.Functions = funcs
	} else if ctx.Err() != nil {
		return SchemaObjects{}, err
	}

	var final, initc, state, stateType string
	var aggs []AggregateMeta
	eachAgg := func() {
		aggs = append(aggs, AggregateMeta{
			Keyspace: ks, Name: name, ArgumentTypes: argTypes, ReturnType: ret,
			StateFunc: state, StateType: stateType, FinalFunc: final, InitialCond: initc, Deterministic: det,
		})
		argTypes, det = nil, false
	}
	err = r.rowsOf(ctx, "SELECT keyspace_name, aggregate_name, argument_types, return_type, state_func, state_type, final_func, initcond, deterministic FROM system_schema.aggregates",
		maxMetaObjects, []any{&ks, &name, &argTypes, &ret, &state, &stateType, &final, &initc, &det}, eachAgg)
	if err != nil && ctx.Err() == nil {
		aggs = nil
		err = r.rowsOf(ctx, "SELECT keyspace_name, aggregate_name, argument_types, return_type, state_func, state_type, final_func, initcond FROM system_schema.aggregates",
			maxMetaObjects, []any{&ks, &name, &argTypes, &ret, &state, &stateType, &final, &initc}, eachAgg)
	}
	if err == nil {
		out.Aggregates = aggs
	} else if ctx.Err() != nil {
		return SchemaObjects{}, err
	}
	return out, nil
}

// Roles implements ObjectReader. The password hashes in the same table are
// not selected. A user who may not read system_auth, or a server with no such
// table, has no roles to show.
func (r *realSession) Roles(ctx context.Context) ([]RoleMeta, error) {
	var role string
	var super bool
	var out []RoleMeta
	err := r.rowsOf(ctx, "SELECT role, is_superuser FROM system_auth.roles", maxMetaRoles+1, []any{&role, &super}, func() {
		out = append(out, RoleMeta{Name: role, Superuser: super})
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, nil
	}
	return out, nil
}

// Topology implements ObjectReader: the data center and rack of this node and
// of its peers, nothing that locates them. Cassandra 4.0 and later answer
// from system.peers_v2, the earlier ones from system.peers.
func (r *realSession) Topology(ctx context.Context) ([]NodeMeta, error) {
	var dc, rack string
	var out []NodeMeta
	each := func() { out = append(out, NodeMeta{Datacenter: dc, Rack: rack}) }
	if err := r.rowsOf(ctx, "SELECT data_center, rack FROM system.local", 1, []any{&dc, &rack}, each); err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, nil
	}
	err := r.rowsOf(ctx, "SELECT data_center, rack FROM system.peers_v2", maxMetaNodes, []any{&dc, &rack}, each)
	if err != nil && ctx.Err() == nil {
		err = r.rowsOf(ctx, "SELECT data_center, rack FROM system.peers", maxMetaNodes, []any{&dc, &rack}, each)
	}
	if err != nil && ctx.Err() != nil {
		return nil, err
	}
	return out, nil
}

func (r *realSession) Objects(_ context.Context, keyspace string) (map[string][]string, error) {
	return r.s.KeyspaceObjects(keyspace), nil
}

func (r *realSession) Table(_ context.Context, keyspace, table string) (TableDetail, error) {
	t, err := r.s.DescribeTableQuery(keyspace, table)
	if err != nil || t == nil {
		return TableDetail{}, ErrExecute
	}
	out := TableDetail{
		Keyspace: t.KeyspaceName, Name: t.TableName,
		PartitionKeys: t.PartitionKeys, ClusteringKeys: t.ClusteringKeys,
		Columns: make([]ColumnInfo, 0, len(t.Columns)),
	}
	for _, c := range t.Columns {
		out.Columns = append(out.Columns, ColumnInfo{
			Name: c.Name, Type: c.DataType, Kind: c.Kind, Position: c.Position, ClusteringOrder: c.ClusteringOrder,
		})
	}
	return out, nil
}

func (r *realSession) DDL(_ context.Context, kind, keyspace, name string) (string, error) {
	var text string
	var err error
	switch kind {
	case "cluster", "keyspace":
		// cqlai does not use the session manager argument for this call.
		var v interface{}
		v, err = r.s.DBDescribeFullSchema(cqlsession.NewManager(nil), keyspace)
		if s, ok := v.(string); ok {
			text = s
		} else if err == nil {
			err = ErrExecute
		}
	case "tables":
		var t *db.TableInfo
		if t, err = r.s.DescribeTableQuery(keyspace, name); err == nil && t != nil {
			text = db.FormatTableCreateStatement(t, false)
		}
	default:
		text, err = r.s.DescribeSchemaObject(kind, keyspace, name)
	}
	if err != nil {
		return "", ErrExecute
	}
	return text, nil
}

func (r *realSession) Info(ctx context.Context) (Info, error) {
	info := Info{Version: r.s.CassandraVersion()}
	var dc string
	if err := r.s.Query("SELECT data_center FROM system.local").WithContext(ctx).Scan(&dc); err != nil {
		return Info{}, execError(err)
	}
	info.Datacenter = dc
	seen := map[string]bool{dc: true}
	info.Datacenters = []string{dc}
	for _, table := range []string{"system.peers_v2", "system.peers"} {
		iter := r.s.Query("SELECT data_center FROM " + table).IterContext(ctx)
		var peer string
		for iter.Scan(&peer) {
			if peer != "" && !seen[peer] {
				seen[peer] = true
				info.Datacenters = append(info.Datacenters, peer)
			}
		}
		if iter.Close() == nil {
			break // peers_v2 exists from 4.0; older servers only have peers
		}
	}
	return info, nil
}

// Use reconnects with keyspace as the session's keyspace: gocql sessions are
// bound to one keyspace and USE is not usable through a pool.
func (r *realSession) Use(_ context.Context, keyspace string) error {
	if err := r.s.SetKeyspace(keyspace); err != nil {
		return ErrConnect
	}
	return nil
}

func (r *realSession) Trace(_ context.Context) (Trace, error) {
	rows, headers, _, err := r.s.GetTraceData()
	if err != nil {
		if strings.Contains(err.Error(), "no trace data") {
			return Trace{}, ErrNoTrace
		}
		return Trace{}, ErrExecute
	}
	return Trace{Headers: headers, Rows: rows}, nil
}

// lastTraceID is the trace session of the request cqlai has just run, as the
// UUID text. cqlai keeps the IDs of a traced statement's requests in a field
// it does not export and reads them only to build the trace table, so the ID
// is read from that field, under the lock cqlai guards it with. It is empty
// when the field is not what this reads (a different cqlai); the statement
// then simply has no trace to ask for. TestLastTraceIDFieldsExist keeps the
// two in step.
func lastTraceID(s *db.Session) string {
	if s == nil {
		return ""
	}
	v := reflect.ValueOf(s).Elem()
	ids, mu := v.FieldByName("traceIDs"), v.FieldByName("traceMu")
	if !ids.IsValid() || !mu.IsValid() ||
		ids.Type() != reflect.TypeOf([][]byte(nil)) || mu.Type() != reflect.TypeOf(sync.Mutex{}) {
		return ""
	}
	lock := (*sync.Mutex)(unsafe.Pointer(mu.UnsafeAddr()))
	lock.Lock()
	defer lock.Unlock()
	all := *(*[][]byte)(unsafe.Pointer(ids.UnsafeAddr()))
	if len(all) == 0 {
		return ""
	}
	u, err := gocql.UUIDFromBytes(all[len(all)-1])
	if err != nil {
		return ""
	}
	return u.String()
}

// QueryTrace reads one trace session. traceID is a UUID the Manager has
// checked and is only ever a bound parameter of the two fixed queries.
func (r *realSession) QueryTrace(ctx context.Context, traceID string) (QueryTrace, error) {
	id, err := gocql.ParseUUID(traceID)
	if err != nil {
		return QueryTrace{}, ErrInvalidRequest
	}
	var (
		out        = QueryTrace{Events: []TraceEvent{}}
		coord, req string
		command    string
		// The coordinator writes the duration when it closes the trace; it is
		// null until then.
		duration *int
		started  time.Time
	)
	err = r.s.Query("SELECT coordinator, duration, request, command, started_at FROM system_traces.sessions WHERE session_id = ?", id).
		Consistency(gocql.LocalOne).WithContext(ctx).Scan(&coord, &duration, &req, &command, &started)
	if err != nil {
		if errors.Is(err, gocql.ErrNotFound) {
			return QueryTrace{}, ErrNoTrace
		}
		return QueryTrace{}, execError(err)
	}
	out.Session = TraceSession{
		SessionID: id.String(), Command: command, Coordinator: coord,
		StartedAt: started.Format(time.RFC3339Nano), Request: req,
	}
	if duration != nil {
		out.Complete, out.Session.Duration = true, int64(*duration)
	}
	iter := r.s.Query("SELECT activity, source, source_elapsed, event_id, thread, source_port FROM system_traces.events WHERE session_id = ? LIMIT ?",
		id, maxTraceEvents+1).Consistency(gocql.LocalOne).IterContext(ctx)
	var (
		activity, source, thread string
		elapsed, port            int
		eventID                  gocql.UUID
	)
	for iter.Scan(&activity, &source, &elapsed, &eventID, &thread, &port) {
		out.Events = append(out.Events, TraceEvent{
			Activity: activity, EventID: eventID.String(), Timestamp: eventID.Time().Format(time.RFC3339Nano),
			Source: source, SourceElapsed: int64(elapsed), SourcePort: port, Thread: thread, SessionID: id.String(),
		})
	}
	if err := iter.Close(); err != nil {
		return QueryTrace{}, execError(err)
	}
	if len(out.Events) == 0 {
		return QueryTrace{}, ErrNoTrace
	}
	return out, nil
}

// NewAssistant builds a pkg/ai assistant on the session. It reads the schema
// once, through the driver; its turns answer from that copy.
func (r *realSession) NewAssistant(cfg AIConfig) (Assistant, error) {
	a, err := cqlaiai.New(r.s, cqlaiConfig(cfg))
	if err != nil {
		if errors.Is(err, cqlaiai.ErrNotConfigured) {
			return nil, ErrAINotConfigured
		}
		return nil, ErrExecute
	}
	return realAssistant{a: a}, nil
}

type realAssistant struct{ a *cqlaiai.Assistant }

func (r realAssistant) Ask(ctx context.Context, question string) (AIAnswer, error) {
	ans, err := aiAnswer(r.a.Ask(ctx, question))
	return ans, aiFailure(err)
}

func (r realAssistant) Reply(ctx context.Context, conversationID, reply string) (AIAnswer, error) {
	ans, err := aiAnswer(r.a.Reply(ctx, conversationID, reply))
	return ans, aiFailure(err)
}

func (r realAssistant) RefreshSchema() error { return r.a.RefreshSchema() }

func aiAnswer(a *cqlaiai.Answer, err error) (AIAnswer, error) {
	if err != nil {
		return AIAnswer{}, err
	}
	out := AIAnswer{
		ConversationID: a.ConversationID,
		CQL:            a.CQL,
		Explanation:    a.Explanation,
		Mutating:       a.Mutating,
		Warnings:       a.Warnings,
		NotRelevant:    a.NotRelevant,
	}
	if c := a.Clarification; c != nil {
		out.Clarification = &AIClarification{Question: c.Question, Kind: c.Kind, Options: c.Options}
	}
	return out, nil
}

func cqlaiConfig(cfg AIConfig) *config.AIConfig {
	return &config.AIConfig{
		Provider:   cfg.Provider,
		Model:      cfg.Model,
		URL:        cfg.URL,
		APIKey:     cfg.APIKey,
		HTTPClient: cfg.HTTPClient,
	}
}

// aiFailure turns pkg/ai's *ProviderError into an *AIFailure, sorted by the
// kind cqlai found. Its message already has the key taken out.
func aiFailure(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, cqlaiai.ErrNotConfigured) {
		return ErrAINotConfigured
	}
	var pe *cqlaiai.ProviderError
	if !errors.As(err, &pe) {
		return err
	}
	kind := ErrAIProvider
	switch {
	case errors.Is(err, cqlaiai.ErrAuth):
		kind = ErrAIAuth
	case errors.Is(err, cqlaiai.ErrModelNotFound):
		kind = ErrAIModel
	case errors.Is(err, cqlaiai.ErrRateLimited):
		kind = ErrAIRateLimit
	case errors.Is(err, cqlaiai.ErrUnreachable):
		kind = ErrAINetwork
	}
	return &AIFailure{Kind: kind, Status: pe.Status, Message: pe.Message}
}

type realAIProbe struct{}

// NewAIProbe returns the probe over cqlai's pkg/ai.
func NewAIProbe() AIProbe { return realAIProbe{} }

func (realAIProbe) Check(ctx context.Context, cfg AIConfig) error {
	return aiFailure(cqlaiai.Check(ctx, cqlaiConfig(cfg)))
}

func (realAIProbe) Models(ctx context.Context, cfg AIConfig) ([]string, error) {
	models, err := cqlaiai.ListModels(ctx, cqlaiConfig(cfg))
	return models, aiFailure(err)
}
