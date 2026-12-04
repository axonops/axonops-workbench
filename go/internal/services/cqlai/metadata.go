package cqlai

import "context"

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
		names, err := s.Tables(ctx, ks.Name)
		if err != nil {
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
			td, err := s.Table(ctx, ks.Name, t.Name)
			if cerr := ctx.Err(); cerr != nil {
				return ClusterMetadata{}, cerr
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
