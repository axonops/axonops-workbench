package cqlai

import (
	"context"
	"sort"
)

// Caps on one schema read. A cluster with more than this is cut off and the
// result says so, so a hostile or enormous schema cannot grow the answer or
// the time spent without bound.
const (
	maxMetaKeyspaces = 500
	maxMetaTables    = 5000
	maxMetaColumns   = 100000
)

// KeyspaceMeta is a keyspace with its tables described.
type KeyspaceMeta struct {
	Name        string            `json:"name"`
	Virtual     bool              `json:"virtual"`
	Replication map[string]string `json:"replication,omitempty"`
	Tables      []TableDetail     `json:"tables"`
}

// ClusterMetadata is what the work area's schema tree shows: the cluster's
// name and partitioner and every keyspace with its tables, their columns and
// keys. It names no node and carries no credential. Tables whose columns
// could not be read are listed by name only. Truncated is set when a cap cut
// the schema off.
type ClusterMetadata struct {
	ClusterName string         `json:"clusterName"`
	Partitioner string         `json:"partitioner"`
	Keyspaces   []KeyspaceMeta `json:"keyspaces"`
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
	tables, columns := 0, 0
	for _, ks := range kss {
		if !identifier(ks.Name) {
			continue
		}
		if len(out.Keyspaces) >= maxMetaKeyspaces {
			out.Truncated = true
			break
		}
		km := KeyspaceMeta{Name: ks.Name, Virtual: ks.Virtual, Replication: ks.Replication, Tables: []TableDetail{}}
		known, fromBulk := bulk.of(ks)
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
			if !identifier(t.Name) {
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
		out.Keyspaces = append(out.Keyspaces, km)
	}
	return out, nil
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
