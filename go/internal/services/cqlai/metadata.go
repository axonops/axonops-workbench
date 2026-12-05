package cqlai

import (
	"context"
	"sort"
	"strings"
	"unicode"
)

// Caps on one schema read. A cluster with more than this is cut off and the
// result says so, so a hostile or enormous schema cannot grow the answer or
// the time spent without bound.
const (
	maxMetaKeyspaces = 500
	maxMetaTables    = 5000
	maxMetaColumns   = 100000
	// Views, indexes, types, functions and aggregates over all keyspaces.
	maxMetaObjects = 20000
	maxMetaRoles   = 1000
	maxMetaNodes   = 2000
	// Parts of one object: the fields of a type, the arguments of a function.
	maxMetaParts = 256
	// A CQL type, an initial condition or a role name as the tree shows it.
	maxMetaText = 1024
)

// KeyspaceMeta is a keyspace with its tables described.
type KeyspaceMeta struct {
	Name        string            `json:"name"`
	Virtual     bool              `json:"virtual"`
	Replication map[string]string `json:"replication,omitempty"`
	Tables      []TableDetail     `json:"tables"`
	Views       []ViewMeta        `json:"views"`
	Indexes     []IndexMeta       `json:"indexes"`
	Types       []TypeMeta        `json:"types"`
	Functions   []FunctionMeta    `json:"functions"`
	Aggregates  []AggregateMeta   `json:"aggregates"`
}

// ViewMeta is a materialized view with its columns and keys. Its columns come
// from the same read as the tables'.
type ViewMeta struct {
	Keyspace       string       `json:"keyspace"`
	Name           string       `json:"name"`
	BaseTable      string       `json:"baseTable"`
	Columns        []ColumnInfo `json:"columns"`
	PartitionKeys  []string     `json:"partitionKeys"`
	ClusteringKeys []string     `json:"clusteringKeys"`
}

// IndexMeta is a secondary index; Kind is the server's (COMPOSITES, CUSTOM,
// KEYS).
type IndexMeta struct {
	Keyspace string `json:"keyspace"`
	Table    string `json:"table"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// TypeMeta is a user defined type; FieldNames and FieldTypes have the same
// length.
type TypeMeta struct {
	Keyspace   string   `json:"keyspace"`
	Name       string   `json:"name"`
	FieldNames []string `json:"fieldNames"`
	FieldTypes []string `json:"fieldTypes"`
}

// FunctionMeta is a user defined function. Deterministic and Monotonic are
// false on servers that do not report them.
type FunctionMeta struct {
	Keyspace          string   `json:"keyspace"`
	Name              string   `json:"name"`
	ArgumentNames     []string `json:"argumentNames"`
	ArgumentTypes     []string `json:"argumentTypes"`
	ReturnType        string   `json:"returnType"`
	Language          string   `json:"language"`
	CalledOnNullInput bool     `json:"calledOnNullInput"`
	Deterministic     bool     `json:"deterministic"`
	Monotonic         bool     `json:"monotonic"`
}

// AggregateMeta is a user defined aggregate.
type AggregateMeta struct {
	Keyspace      string   `json:"keyspace"`
	Name          string   `json:"name"`
	ArgumentTypes []string `json:"argumentTypes"`
	ReturnType    string   `json:"returnType"`
	StateFunc     string   `json:"stateFunc"`
	StateType     string   `json:"stateType"`
	FinalFunc     string   `json:"finalFunc"`
	InitialCond   string   `json:"initialCondition"`
	Deterministic bool     `json:"deterministic"`
}

// NodeMeta places one node of the cluster. It carries no address: the schema
// tree shows how many nodes each rack holds, not where they are.
type NodeMeta struct {
	Datacenter string `json:"datacenter"`
	Rack       string `json:"rack"`
}

// RoleMeta is a role of system_auth.roles. The password hash is never read.
type RoleMeta struct {
	Name      string `json:"name"`
	Superuser bool   `json:"superuser"`
}

// SchemaObjects is what a ObjectReader read from the regular keyspaces. Each
// element names its keyspace; views have no columns yet.
type SchemaObjects struct {
	Views      []ViewMeta
	Indexes    []IndexMeta
	Types      []TypeMeta
	Functions  []FunctionMeta
	Aggregates []AggregateMeta
}

// ObjectReader is a Session that can read what the schema tree shows beyond
// tables: the views, indexes, types, functions and aggregates of the regular
// keyspaces, the roles and the placement of the nodes. The statements are
// fixed. A failed read (a server without the table, a user who may not read
// system_auth) is not an error of the tree: that part is left empty, and only
// the end of ctx is returned as an error.
type ObjectReader interface {
	SchemaObjects(ctx context.Context) (SchemaObjects, error)
	Roles(ctx context.Context) ([]RoleMeta, error)
	Topology(ctx context.Context) ([]NodeMeta, error)
}

// ClusterMetadata is what the work area's schema tree shows: the cluster's
// name and partitioner, the placement of its nodes, its roles and every
// keyspace with its tables, views, indexes, types, functions and aggregates.
// It names no node address and carries no credential. Tables whose columns
// could not be read are listed by name only. Truncated is set when a cap cut
// the schema off.
type ClusterMetadata struct {
	ClusterName string         `json:"clusterName"`
	Partitioner string         `json:"partitioner"`
	Keyspaces   []KeyspaceMeta `json:"keyspaces"`
	Nodes       []NodeMeta     `json:"nodes"`
	Roles       []RoleMeta     `json:"roles"`
	Truncated   bool           `json:"truncated"`
}

// Metadata reads the schema of the cluster a session is connected to. It is
// one call under the session's gate with the metadata timeout for the whole
// read, so it cannot interleave with a statement and the answer is either
// complete (up to the caps) or an error, never a partial tree. Names that are
// not plain identifiers are left out, as every other metadata call refuses
// them.
func (m *Manager) Metadata(ctx context.Context, id string) (ClusterMetadata, error) {
	ss, err := m.get(id)
	if err != nil {
		return ClusterMetadata{}, err
	}
	return call(m, ctx, ss, m.limits.MetadataTimeout, func(c context.Context) (ClusterMetadata, error) {
		return m.readMetadata(c, ss.s)
	})
}

func (m *Manager) readMetadata(ctx context.Context, s Session) (ClusterMetadata, error) {
	out := ClusterMetadata{Keyspaces: []KeyspaceMeta{}}
	out.ClusterName, out.Partitioner = clusterIdentity(ctx, s)
	if err := ctx.Err(); err != nil {
		return ClusterMetadata{}, err
	}
	kss, err := s.Keyspaces(ctx)
	if err != nil {
		return ClusterMetadata{}, err
	}
	bulk := readSchema(ctx, s)
	if err := ctx.Err(); err != nil {
		return ClusterMetadata{}, err
	}
	objs, err := m.readObjects(ctx, s, &out)
	if err != nil {
		return ClusterMetadata{}, err
	}
	tables, columns := 0, 0
	for _, ks := range kss {
		if !identifier(ks.Name) {
			continue
		}
		if len(out.Keyspaces) >= maxMetaKeyspaces {
			out.Truncated = true
			break
		}
		km := KeyspaceMeta{
			Name: ks.Name, Virtual: ks.Virtual, Replication: ks.Replication, Tables: []TableDetail{},
			Views: []ViewMeta{}, Indexes: []IndexMeta{}, Types: []TypeMeta{}, Functions: []FunctionMeta{}, Aggregates: []AggregateMeta{},
		}
		known, fromBulk := bulk.of(ks)
		own := objs[ks.Name]
		isView := map[string]bool{}
		for _, v := range own.Views {
			isView[v.Name] = true
		}
		var names []TableSummary
		if fromBulk {
			for _, t := range known {
				names = append(names, TableSummary{Name: t.Name, Virtual: ks.Virtual})
			}
			sort.Slice(names, func(i, j int) bool { return names[i].Name < names[j].Name })
		} else if names, err = s.Tables(ctx, ks.Name); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return ClusterMetadata{}, cerr
			}
			names = nil // the keyspace is listed without tables
		}
		names = capList(names, m.limits.MaxListItems)
		for _, t := range names {
			// system_schema.columns holds the columns of views too, so a
			// view that the bulk read found is not a table.
			if !identifier(t.Name) || isView[t.Name] {
				continue
			}
			if tables >= maxMetaTables {
				out.Truncated = true
				break
			}
			tables++
			var td TableDetail
			if fromBulk {
				td = known[t.Name]
			} else {
				td, err = s.Table(ctx, ks.Name, t.Name)
				if cerr := ctx.Err(); cerr != nil {
					return ClusterMetadata{}, cerr
				}
			}
			if err != nil || columns+len(td.Columns) > maxMetaColumns {
				if err == nil {
					out.Truncated = true
				}
				td = TableDetail{}
			}
			td.Keyspace, td.Name = ks.Name, t.Name
			td.Columns = capList(nonNil(td.Columns), m.limits.MaxListItems)
			td.PartitionKeys, td.ClusteringKeys = nonNil(td.PartitionKeys), nonNil(td.ClusteringKeys)
			columns += len(td.Columns)
			km.Tables = append(km.Tables, td)
		}
		for _, v := range own.Views {
			var td TableDetail
			if fromBulk {
				td = known[v.Name]
			} else if d, derr := s.Table(ctx, ks.Name, v.Name); derr == nil {
				td = d
			} else if cerr := ctx.Err(); cerr != nil {
				return ClusterMetadata{}, cerr
			}
			if columns+len(td.Columns) > maxMetaColumns {
				out.Truncated = true
				td = TableDetail{}
			}
			v.Columns = capList(nonNil(td.Columns), m.limits.MaxListItems)
			v.PartitionKeys, v.ClusteringKeys = nonNil(td.PartitionKeys), nonNil(td.ClusteringKeys)
			columns += len(v.Columns)
			km.Views = append(km.Views, v)
		}
		km.Indexes, km.Types = nonNil(own.Indexes), nonNil(own.Types)
		km.Functions, km.Aggregates = nonNil(own.Functions), nonNil(own.Aggregates)
		out.Keyspaces = append(out.Keyspaces, km)
	}
	return out, nil
}

// keyspaceObjects is SchemaObjects of one keyspace.
type keyspaceObjects = SchemaObjects

// readObjects reads the nodes, the roles and the schema objects of a session
// that can (see ObjectReader), checks and caps what came back, and fills in
// the cluster's Nodes and Roles. A session that cannot, or a read that fails,
// leaves them empty; only the end of ctx is an error.
func (m *Manager) readObjects(ctx context.Context, s Session, out *ClusterMetadata) (map[string]keyspaceObjects, error) {
	out.Nodes, out.Roles = []NodeMeta{}, []RoleMeta{}
	r, ok := s.(ObjectReader)
	if !ok {
		return nil, nil
	}
	if nodes, err := r.Topology(ctx); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
	} else {
		for _, n := range nodes {
			if len(out.Nodes) >= maxMetaNodes {
				out.Truncated = true
				break
			}
			out.Nodes = append(out.Nodes, NodeMeta{Datacenter: label(n.Datacenter), Rack: label(n.Rack)})
		}
	}
	if roles, err := r.Roles(ctx); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
	} else {
		seen := map[string]bool{}
		for _, ro := range roles {
			name := label(ro.Name)
			if name == "" || seen[name] {
				continue
			}
			if len(out.Roles) >= maxMetaRoles {
				out.Truncated = true
				break
			}
			seen[name] = true
			out.Roles = append(out.Roles, RoleMeta{Name: name, Superuser: ro.Superuser})
		}
		sort.Slice(out.Roles, func(i, j int) bool { return out.Roles[i].Name < out.Roles[j].Name })
	}
	raw, err := r.SchemaObjects(ctx)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return nil, nil
	}
	return m.groupObjects(raw, out), nil
}

// label cleans a name that came from the cluster for display: control and
// format characters are dropped and the length is capped.
func label(s string) string {
	s = strings.Map(func(r rune) rune {
		// Control and format characters (a bidi override reorders the text).
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	return truncate(strings.TrimSpace(s), maxMetaText)
}

// groupObjects keeps the objects with plain identifier names, in name order,
// at most maxMetaObjects of them and MaxListItems of each kind in a keyspace.
func (m *Manager) groupObjects(raw SchemaObjects, out *ClusterMetadata) map[string]keyspaceObjects {
	by := map[string]keyspaceObjects{}
	total := 0
	room := func(n int) bool {
		if n >= m.limits.MaxListItems || total >= maxMetaObjects {
			out.Truncated = true
			return false
		}
		total++
		return true
	}
	parts := func(l []string) []string {
		if len(l) > maxMetaParts {
			out.Truncated = true
			l = l[:maxMetaParts]
		}
		c := make([]string, len(l))
		for i, v := range l {
			c[i] = label(v)
		}
		return c
	}
	sort.SliceStable(raw.Views, func(i, j int) bool { return raw.Views[i].Name < raw.Views[j].Name })
	sort.SliceStable(raw.Indexes, func(i, j int) bool { return raw.Indexes[i].Name < raw.Indexes[j].Name })
	sort.SliceStable(raw.Types, func(i, j int) bool { return raw.Types[i].Name < raw.Types[j].Name })
	sort.SliceStable(raw.Functions, func(i, j int) bool { return raw.Functions[i].Name < raw.Functions[j].Name })
	sort.SliceStable(raw.Aggregates, func(i, j int) bool { return raw.Aggregates[i].Name < raw.Aggregates[j].Name })
	for _, v := range raw.Views {
		if !identifier(v.Keyspace) || !identifier(v.Name) {
			continue
		}
		k := by[v.Keyspace]
		if room(len(k.Views)) {
			v.BaseTable = label(v.BaseTable)
			k.Views = append(k.Views, ViewMeta{Keyspace: v.Keyspace, Name: v.Name, BaseTable: v.BaseTable})
			by[v.Keyspace] = k
		}
	}
	for _, x := range raw.Indexes {
		if !identifier(x.Keyspace) || !identifier(x.Name) || !identifier(x.Table) {
			continue
		}
		k := by[x.Keyspace]
		if room(len(k.Indexes)) {
			x.Kind = label(x.Kind)
			k.Indexes = append(k.Indexes, x)
			by[x.Keyspace] = k
		}
	}
	for _, t := range raw.Types {
		if !identifier(t.Keyspace) || !identifier(t.Name) {
			continue
		}
		k := by[t.Keyspace]
		if room(len(k.Types)) {
			t.FieldNames, t.FieldTypes = parts(t.FieldNames), parts(t.FieldTypes)
			// The tree pairs a field with its type by position.
			for len(t.FieldTypes) < len(t.FieldNames) {
				t.FieldTypes = append(t.FieldTypes, "")
			}
			k.Types = append(k.Types, t)
			by[t.Keyspace] = k
		}
	}
	for _, f := range raw.Functions {
		if !identifier(f.Keyspace) || !identifier(f.Name) {
			continue
		}
		k := by[f.Keyspace]
		if room(len(k.Functions)) {
			f.ArgumentNames, f.ArgumentTypes = parts(f.ArgumentNames), parts(f.ArgumentTypes)
			f.ReturnType, f.Language = label(f.ReturnType), label(f.Language)
			k.Functions = append(k.Functions, f)
			by[f.Keyspace] = k
		}
	}
	for _, a := range raw.Aggregates {
		if !identifier(a.Keyspace) || !identifier(a.Name) {
			continue
		}
		k := by[a.Keyspace]
		if room(len(k.Aggregates)) {
			a.ArgumentTypes = parts(a.ArgumentTypes)
			a.ReturnType, a.StateType = label(a.ReturnType), label(a.StateType)
			a.StateFunc, a.FinalFunc, a.InitialCond = label(a.StateFunc), label(a.FinalFunc), label(a.InitialCond)
			k.Aggregates = append(k.Aggregates, a)
			by[a.Keyspace] = k
		}
	}
	return by
}

// SchemaReader is a Session that can read every table's columns of the
// cluster in a few queries. Without it, or when it fails, the schema is read
// one table at a time: three queries a table, which over a slow link takes
// longer than the metadata timeout on a cluster of a few hundred tables.
type SchemaReader interface {
	// Schema answers the tables of the regular keyspaces and, in virtual,
	// those of the virtual ones; virtual is nil when they could not be read.
	Schema(ctx context.Context) (regular, virtual []SchemaColumn, err error)
}

// SchemaColumn is one row of system_schema.columns or its virtual twin.
type SchemaColumn struct {
	Keyspace, Table string
	Column          ColumnInfo
	// TableOnly marks a table listed with no column, from the tables query.
	TableOnly bool
}

// schemaTables holds what readSchema read: the tables of each keyspace with
// their columns, and whether the virtual keyspaces were read.
type schemaTables struct {
	regular, virtual map[string]map[string]TableDetail
}

// of gives the tables of a keyspace by name, and whether the bulk read covers
// it.
func (b schemaTables) of(ks KeyspaceInfo) (map[string]TableDetail, bool) {
	set := b.regular
	if ks.Virtual {
		set = b.virtual
	}
	if set == nil {
		return nil, false
	}
	return set[ks.Name], true
}

func readSchema(ctx context.Context, s Session) schemaTables {
	r, ok := s.(SchemaReader)
	if !ok {
		return schemaTables{}
	}
	regular, virtual, err := r.Schema(ctx)
	if err != nil {
		return schemaTables{}
	}
	out := schemaTables{regular: groupSchema(regular)}
	if virtual != nil {
		out.virtual = groupSchema(virtual)
	}
	return out
}

func groupSchema(rows []SchemaColumn) map[string]map[string]TableDetail {
	out := map[string]map[string]TableDetail{}
	for _, r := range rows {
		ks := out[r.Keyspace]
		if ks == nil {
			ks = map[string]TableDetail{}
			out[r.Keyspace] = ks
		}
		td := ks[r.Table]
		td.Keyspace, td.Name = r.Keyspace, r.Table
		if !r.TableOnly {
			td.Columns = append(td.Columns, r.Column)
		}
		ks[r.Table] = td
	}
	for _, ks := range out {
		for name, td := range ks {
			td.PartitionKeys, td.ClusteringKeys = SortColumns(td.Columns)
			ks[name] = td
		}
	}
	return out
}

// SortColumns puts columns in cqlai's order (partition key, clustering, then
// the rest, each by position, then by name) and answers the key columns.
func SortColumns(cols []ColumnInfo) (partition, clustering []string) {
	rank := func(kind string) int {
		switch kind {
		case "partition_key":
			return 0
		case "clustering":
			return 1
		}
		return 2
	}
	sort.SliceStable(cols, func(i, j int) bool {
		if a, b := rank(cols[i].Kind), rank(cols[j].Kind); a != b {
			return a < b
		}
		if cols[i].Position != cols[j].Position {
			return cols[i].Position < cols[j].Position
		}
		return cols[i].Name < cols[j].Name
	})
	for _, c := range cols {
		switch c.Kind {
		case "partition_key":
			partition = append(partition, c.Name)
		case "clustering":
			clustering = append(clustering, c.Name)
		}
	}
	return partition, clustering
}

func nonNil[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

// clusterIdentity reads the cluster name and partitioner of the node the
// session is on. A node that refuses the read (permissions, a virtual setup)
// leaves them empty: the schema is still worth showing.
func clusterIdentity(ctx context.Context, s Session) (name, partitioner string) {
	p, err := s.Query(ctx, PageRequest{Statement: "SELECT cluster_name, partitioner FROM system.local", PageSize: 1})
	if err != nil || len(p.Rows) == 0 {
		return "", ""
	}
	for i, c := range p.Columns {
		if i >= len(p.Rows[0]) {
			break
		}
		v, _ := p.Rows[0][i].(string)
		switch c.Name {
		case "cluster_name":
			name = truncate(v, maxNameBytes)
		case "partitioner":
			partitioner = truncate(v, maxNameBytes)
		}
	}
	return name, partitioner
}
