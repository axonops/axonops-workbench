package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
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
	Views         []treeView   `json:"views"`
	Indexes       []treeIndex  `json:"indexes"`
}

type treeView struct {
	Name          string       `json:"name"`
	BaseTable     string       `json:"base_table_name"`
	Columns       []treeColumn `json:"columns"`
	PartitionKey  []treeColumn `json:"partition_key"`
	ClusteringKey []treeColumn `json:"clustering_key"`
}

type treeIndex struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Table string `json:"table"`
}

type treeUserType struct {
	Name       string   `json:"name"`
	FieldNames []string `json:"field_names"`
	FieldTypes []string `json:"field_types"`
}

type treeFunction struct {
	Name              string   `json:"name"`
	ArgumentNames     []string `json:"argument_names"`
	ArgumentTypes     []string `json:"argument_types"`
	ReturnType        string   `json:"return_type"`
	Language          string   `json:"language"`
	CalledOnNullInput bool     `json:"called_on_null_input"`
	Deterministic     bool     `json:"deterministic"`
	Monotonic         bool     `json:"monotonic"`
}

type treeAggregate struct {
	Name          string   `json:"name"`
	ArgumentTypes []string `json:"argument_types"`
	ReturnType    string   `json:"return_type"`
	StateFunc     string   `json:"state_func"`
	StateType     string   `json:"state_type"`
	FinalFunc     string   `json:"final_func"`
	InitialCond   string   `json:"initial_condition"`
	Deterministic bool     `json:"deterministic"`
}

// treeHost is a node as the tree lists it under its data center and rack.
// The address is a label ("Node 1"), never the node's address, and the
// status is unknown (null).
type treeHost struct {
	Datacenter       string `json:"datacenter"`
	Rack             string `json:"rack"`
	Address          string `json:"address"`
	IsUp             *bool  `json:"is_up"`
	BroadcastAddress string `json:"broadcast_rpc_address"`
}

type treeRole struct {
	Role        string `json:"role"`
	IsSuperuser bool   `json:"is_superuser"`
}

type treeKeyspace struct {
	Name        string            `json:"name"`
	Virtual     bool              `json:"virtual"`
	Replication map[string]string `json:"replication_strategy,omitempty"`
	Tables      []treeTable       `json:"tables"`
	Views       []treeView        `json:"views"`
	Indexes     []treeIndex       `json:"indexes"`
	UserTypes   []treeUserType    `json:"user_types"`
	Functions   []treeFunction    `json:"functions"`
	Aggregates  []treeAggregate   `json:"aggregates"`
}

type treeCluster struct {
	ClusterName string         `json:"cluster_name"`
	Partitioner string         `json:"partitioner"`
	Keyspaces   []treeKeyspace `json:"keyspaces"`
	HostsInfo   []treeHost     `json:"hosts_info"`
	Roles       []treeRole     `json:"roles"`
	Truncated   bool           `json:"truncated,omitempty"`
}

func toTree(md cqlai.ClusterMetadata) treeCluster {
	out := treeCluster{
		ClusterName: md.ClusterName, Partitioner: md.Partitioner, Truncated: md.Truncated,
		Keyspaces: make([]treeKeyspace, 0, len(md.Keyspaces)),
		HostsInfo: toTreeHosts(md.Nodes), Roles: make([]treeRole, 0, len(md.Roles)),
	}
	for _, r := range md.Roles {
		out.Roles = append(out.Roles, treeRole{Role: r.Name, IsSuperuser: r.Superuser})
	}
	for _, ks := range md.Keyspaces {
		tk := treeKeyspace{
			Name: ks.Name, Virtual: ks.Virtual, Replication: ks.Replication,
			Tables: make([]treeTable, 0, len(ks.Tables)),
			Views:  make([]treeView, 0, len(ks.Views)), Indexes: []treeIndex{},
			UserTypes: make([]treeUserType, 0, len(ks.Types)), Functions: make([]treeFunction, 0, len(ks.Functions)),
			Aggregates: make([]treeAggregate, 0, len(ks.Aggregates)),
		}
		for _, v := range ks.Views {
			tk.Views = append(tk.Views, toTreeView(v))
		}
		inTree := map[string]bool{}
		for _, t := range ks.Tables {
			tt := toTreeTable(t)
			inTree[t.Name] = true
			for _, v := range tk.Views {
				if v.BaseTable == t.Name {
					tt.Views = append(tt.Views, v)
				}
			}
			for _, x := range ks.Indexes {
				if x.Table == t.Name {
					tt.Indexes = append(tt.Indexes, treeIndex{Name: x.Name, Kind: x.Kind, Table: x.Table})
				}
			}
			tk.Tables = append(tk.Tables, tt)
		}
		// The tree places a keyspace's index under the table it found it on,
		// so an index whose table is not in the answer is left out.
		for _, x := range ks.Indexes {
			if inTree[x.Table] {
				tk.Indexes = append(tk.Indexes, treeIndex{Name: x.Name, Kind: x.Kind, Table: x.Table})
			}
		}
		for _, t := range ks.Types {
			tk.UserTypes = append(tk.UserTypes, treeUserType{Name: t.Name, FieldNames: strs(t.FieldNames), FieldTypes: strs(t.FieldTypes)})
		}
		for _, f := range ks.Functions {
			tk.Functions = append(tk.Functions, treeFunction{
				Name: f.Name, ArgumentNames: strs(f.ArgumentNames), ArgumentTypes: strs(f.ArgumentTypes),
				ReturnType: f.ReturnType, Language: f.Language, CalledOnNullInput: f.CalledOnNullInput,
				Deterministic: f.Deterministic, Monotonic: f.Monotonic,
			})
		}
		for _, a := range ks.Aggregates {
			tk.Aggregates = append(tk.Aggregates, treeAggregate{
				Name: a.Name, ArgumentTypes: strs(a.ArgumentTypes), ReturnType: a.ReturnType,
				StateFunc: a.StateFunc, StateType: a.StateType, FinalFunc: a.FinalFunc,
				InitialCond: a.InitialCond, Deterministic: a.Deterministic,
			})
		}
		out.Keyspaces = append(out.Keyspaces, tk)
	}
	return out
}

func strs(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// toTreeView gives a view the shape of a table: its keys apart, the other
// columns listed.
func toTreeView(v cqlai.ViewMeta) treeView {
	t := toTreeTable(cqlai.TableDetail{
		Keyspace: v.Keyspace, Name: v.Name, Columns: v.Columns,
		PartitionKeys: v.PartitionKeys, ClusteringKeys: v.ClusteringKeys,
	})
	return treeView{Name: v.Name, BaseTable: v.BaseTable, Columns: t.Columns, PartitionKey: t.PartitionKey, ClusteringKey: t.ClusteringKey}
}

// toTreeHosts lists the nodes of each rack under a label, in the order of
// their data center and rack. Whether a node is up is not known.
func toTreeHosts(nodes []cqlai.NodeMeta) []treeHost {
	sorted := append([]cqlai.NodeMeta(nil), nodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Datacenter != sorted[j].Datacenter {
			return sorted[i].Datacenter < sorted[j].Datacenter
		}
		return sorted[i].Rack < sorted[j].Rack
	})
	width := len(strconv.Itoa(len(sorted)))
	out := make([]treeHost, 0, len(sorted))
	seq, prev := 0, [2]string{}
	for i, n := range sorted {
		if key := [2]string{n.Datacenter, n.Rack}; i == 0 || key != prev {
			seq, prev = 0, key
		}
		seq++
		label := fmt.Sprintf("Node %0*d", width, seq)
		out = append(out, treeHost{Datacenter: n.Datacenter, Rack: n.Rack, Address: label, BroadcastAddress: label})
	}
	return out
}

func toTreeTable(t cqlai.TableDetail) treeTable {
	tt := treeTable{
		Name: t.Name, Columns: []treeColumn{}, PrimaryKey: []treeColumn{}, PartitionKey: []treeColumn{},
		ClusteringKey: []treeColumn{}, Triggers: []string{}, Views: []treeView{}, Indexes: []treeIndex{},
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
