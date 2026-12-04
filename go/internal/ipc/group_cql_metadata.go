package ipc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

// The schema tree of the work area and the CQL descriptions of its nodes.
// Electron's answers came from cqlai-node; these keep their shapes:
//
//	pty:metadata {id, metadataSendID}
//	  -> connection:metadata:<metadataSendID>:<id> {result: {success, data}, connectionID}
//	pty:cql-desc {id, cqlDescSendID, scope}
//	  -> connection:cql-desc:<cqlDescSendID>:<id> {result: {success, data: {ddl}}, connectionID}
//
// The session is the one pty:create opened for that window and connection
// ID. A failure is an answer with success false and a fixed text, so the
// page's callback runs and the tree shows its empty state.
const (
	PtyMetadata = "pty:metadata"
	PtyCQLDesc  = "pty:cql-desc"

	// The tree is read in one driver call under the metadata timeout of the
	// cqlai manager; the handler allows a little more for the call itself.
	metadataTimeout = 90 * time.Second
	descTimeout     = 30 * time.Second
	metadataPayload = 1 << 10
	descPayload     = 4 << 10
)

type metadataRequest struct {
	ID             string `json:"id"`
	MetadataSendID string `json:"metadataSendID"`
}

type descScope struct {
	Cluster   bool   `json:"cluster"`
	Keyspace  string `json:"keyspace"`
	Table     string `json:"table"`
	Index     string `json:"index"`
	Column    string `json:"column"`
	Type      string `json:"type"`
	Function  string `json:"function"`
	Aggregate string `json:"aggregate"`
	View      string `json:"view"`
}

type descRequest struct {
	ID            string    `json:"id"`
	CQLDescSendID string    `json:"cqlDescSendID"`
	Scope         descScope `json:"scope"`
}

// metaAnswer is {result, connectionID}; result is {success, data} with an
// error text on failure.
type metaAnswer struct {
	Result       metaResult `json:"result"`
	ConnectionID string     `json:"connectionID"`
}

type metaResult struct {
	Success bool   `json:"success"`
	Data    any    `json:"data"`
	Error   string `json:"error,omitempty"`
}

func metaFailure(channel, connID string, err error) Result {
	return Result{Replies: []Reply{{Channel: channel, Payload: metaAnswer{
		Result: metaResult{Error: failureText(err)}, ConnectionID: connID,
	}}}}
}

func metaSuccess(channel, connID string, data any) Result {
	return Result{Replies: []Reply{{Channel: channel, Payload: metaAnswer{
		Result: metaResult{Success: true, Data: data}, ConnectionID: connID,
	}}}}
}

// ---- the tree, in the shape of cqlai-node's cluster metadata ----

type treeColumn struct {
	Name       string `json:"name"`
	CQLType    string `json:"cql_type"`
	IsStatic   bool   `json:"is_static"`
	IsReversed bool   `json:"is_reversed"`
}

type treeTable struct {
	Name          string       `json:"name"`
	Columns       []treeColumn `json:"columns"`
	PrimaryKey    []treeColumn `json:"primary_key"`
	PartitionKey  []treeColumn `json:"partition_key"`
	ClusteringKey []treeColumn `json:"clustering_key"`
	Options       struct{}     `json:"options"`
	Triggers      []string     `json:"triggers"`
	Views         []string     `json:"views"`
	Indexes       []string     `json:"indexes"`
}

// treeKeyspace lists only its tables: the other kinds of object are empty
// lists, which the tree shows as zero entries.
type treeKeyspace struct {
	Name        string            `json:"name"`
	Virtual     bool              `json:"virtual"`
	Replication map[string]string `json:"replication_strategy,omitempty"`
	Tables      []treeTable       `json:"tables"`
	Views       []string          `json:"views"`
	Indexes     []string          `json:"indexes"`
	UserTypes   []string          `json:"user_types"`
	Functions   []string          `json:"functions"`
	Aggregates  []string          `json:"aggregates"`
}

type treeCluster struct {
	ClusterName string         `json:"cluster_name"`
	Partitioner string         `json:"partitioner"`
	Keyspaces   []treeKeyspace `json:"keyspaces"`
	HostsInfo   []string       `json:"hosts_info"`
	Roles       []string       `json:"roles"`
	Truncated   bool           `json:"truncated,omitempty"`
}

func toTree(md cqlai.ClusterMetadata) treeCluster {
	out := treeCluster{
		ClusterName: md.ClusterName, Partitioner: md.Partitioner, Truncated: md.Truncated,
		Keyspaces: make([]treeKeyspace, 0, len(md.Keyspaces)),
		HostsInfo: []string{}, Roles: []string{},
	}
	for _, ks := range md.Keyspaces {
		tk := treeKeyspace{
			Name: ks.Name, Virtual: ks.Virtual, Replication: ks.Replication,
			Tables: make([]treeTable, 0, len(ks.Tables)),
			Views:  []string{}, Indexes: []string{}, UserTypes: []string{}, Functions: []string{}, Aggregates: []string{},
		}
		for _, t := range ks.Tables {
			tk.Tables = append(tk.Tables, toTreeTable(t))
		}
		out.Keyspaces = append(out.Keyspaces, tk)
	}
	return out
}

func toTreeTable(t cqlai.TableDetail) treeTable {
	tt := treeTable{
		Name: t.Name, Columns: []treeColumn{}, PrimaryKey: []treeColumn{}, PartitionKey: []treeColumn{},
		ClusteringKey: []treeColumn{}, Triggers: []string{}, Views: []string{}, Indexes: []string{},
	}
	byName := make(map[string]cqlai.ColumnInfo, len(t.Columns))
	for _, c := range t.Columns {
		byName[c.Name] = c
	}
	key := func(name string, clustering bool) treeColumn {
		c := byName[name]
		return treeColumn{Name: name, CQLType: c.Type, IsReversed: clustering && c.ClusteringOrder == "desc"}
	}
	for _, n := range t.PartitionKeys {
		tt.PartitionKey = append(tt.PartitionKey, key(n, false))
	}
	for _, n := range t.ClusteringKeys {
		tt.ClusteringKey = append(tt.ClusteringKey, key(n, true))
	}
	tt.PrimaryKey = append(append(tt.PrimaryKey, tt.PartitionKey...), tt.ClusteringKey...)
	isKey := map[string]bool{}
	for _, k := range tt.PrimaryKey {
		isKey[k.Name] = true
	}
	for _, c := range t.Columns {
		// The keys are listed apart; the tree adds them to the column list.
		if isKey[c.Name] || c.Kind == "partition_key" || c.Kind == "clustering" {
			continue
		}
		tt.Columns = append(tt.Columns, treeColumn{Name: c.Name, CQLType: c.Type, IsStatic: c.Kind == "static"})
	}
	return tt
}

func (h *cqlHandlers) metadata(ctx context.Context, c Call, raw json.RawMessage) (Result, error) {
	var p metadataRequest
	if err := decodeStrict(raw, &p); err != nil || !cqlIDRe.MatchString(p.ID) || !cqlIDRe.MatchString(p.MetadataSendID) {
		var peek metadataRequest
		if json.Unmarshal(raw, &peek) == nil && cqlIDRe.MatchString(peek.ID) && cqlIDRe.MatchString(peek.MetadataSendID) {
			return metaFailure(metadataChannel(peek), peek.ID, cqlai.ErrInvalidRequest), nil
		}
		return Result{}, ErrBadPayload
	}
	reply := metadataChannel(p)
	s, ok := h.session(c, p.ID)
	if !ok || h.cql == nil {
		return metaFailure(reply, p.ID, cqlai.ErrNotFound), nil
	}
	md, err := h.cql.Metadata(ctx, s.id)
	if err != nil {
		return metaFailure(reply, p.ID, err), nil
	}
	return metaSuccess(reply, p.ID, toTree(md)), nil
}

func metadataChannel(p metadataRequest) string {
	return "connection:metadata:" + p.MetadataSendID + ":" + p.ID
}

// ---- descriptions ----

// ddlTarget turns the scope the context menu builds into what the service
// takes. A scope that names more than one kind of object, a column (which has
// no CREATE statement) or no keyspace is refused.
func ddlTarget(s descScope) (kind, keyspace, name string, ok bool) {
	if s.Cluster {
		if s != (descScope{Cluster: true}) {
			return "", "", "", false
		}
		return "cluster", "", "", true
	}
	if s.Keyspace == "" || s.Column != "" {
		return "", "", "", false
	}
	named := []struct{ kind, name string }{
		{"tables", s.Table}, {"indexes", s.Index}, {"types", s.Type},
		{"functions", s.Function}, {"aggregates", s.Aggregate}, {"views", s.View},
	}
	var set []struct{ kind, name string }
	for _, n := range named {
		if n.name != "" {
			set = append(set, n)
		}
	}
	switch {
	case len(set) == 0:
		return "keyspace", s.Keyspace, "", true
	case len(set) == 1:
		return set[0].kind, s.Keyspace, set[0].name, true
	case len(set) == 2 && s.Table != "" && s.Index != "":
		// An index is described by its own name; the menu also sends its table.
		return "indexes", s.Keyspace, s.Index, true
	}
	return "", "", "", false
}

func (h *cqlHandlers) cqlDesc(ctx context.Context, c Call, raw json.RawMessage) (Result, error) {
	var p descRequest
	if err := decodeStrict(raw, &p); err != nil || !cqlIDRe.MatchString(p.ID) || !cqlIDRe.MatchString(p.CQLDescSendID) {
		var peek descRequest
		if json.Unmarshal(raw, &peek) == nil && cqlIDRe.MatchString(peek.ID) && cqlIDRe.MatchString(peek.CQLDescSendID) {
			return metaFailure(descChannel(peek), peek.ID, cqlai.ErrInvalidRequest), nil
		}
		return Result{}, ErrBadPayload
	}
	reply := descChannel(p)
	kind, keyspace, name, ok := ddlTarget(p.Scope)
	if !ok {
		return metaFailure(reply, p.ID, cqlai.ErrInvalidRequest), nil
	}
	s, found := h.session(c, p.ID)
	if !found || h.cql == nil {
		return metaFailure(reply, p.ID, cqlai.ErrNotFound), nil
	}
	ddl, err := h.cql.DDL(ctx, s.id, kind, keyspace, name)
	if err != nil {
		return metaFailure(reply, p.ID, err), nil
	}
	return metaSuccess(reply, p.ID, struct {
		DDL string `json:"ddl"`
	}{ddl}), nil
}

func descChannel(p descRequest) string {
	return "connection:cql-desc:" + p.CQLDescSendID + ":" + p.ID
}
