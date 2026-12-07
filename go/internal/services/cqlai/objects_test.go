package cqlai

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// objSession is a bulk session that also reads objects, roles and nodes.
type objSession struct {
	*bulkSession
	objects func(context.Context) (SchemaObjects, error)
	roles   func(context.Context) ([]RoleMeta, error)
	nodes   func(context.Context) ([]NodeMeta, error)
}

func (o *objSession) SchemaObjects(ctx context.Context) (SchemaObjects, error) { return o.objects(ctx) }
func (o *objSession) Roles(ctx context.Context) ([]RoleMeta, error)            { return o.roles(ctx) }
func (o *objSession) Topology(ctx context.Context) ([]NodeMeta, error)         { return o.nodes(ctx) }

func objectsManager(t *testing.T, mut func(*objSession), opts ...Option) (*Manager, string) {
	t.Helper()
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		fs := d.add(&fakeSession{version: "5.0.4"})
		schemaFake(fs)
		bs := &bulkSession{fakeSession: fs, schema: func(context.Context) ([]SchemaColumn, []SchemaColumn, error) {
			return []SchemaColumn{
				{Keyspace: "shop", Table: "orders", TableOnly: true},
				{Keyspace: "shop", Table: "items", TableOnly: true},
				col("shop", "orders", "id", "uuid", "partition_key", 0, "none"),
				col("shop", "orders", "email", "text", "regular", -1, "none"),
				col("shop", "items", "id", "uuid", "partition_key", 0, "none"),
				// the columns of a view are in the same table of columns
				col("shop", "orders_by_email", "email", "text", "partition_key", 0, "none"),
				col("shop", "orders_by_email", "id", "uuid", "clustering", 0, "asc"),
			}, nil, nil
		}}
		o := &objSession{
			bulkSession: bs,
			objects:     func(context.Context) (SchemaObjects, error) { return SchemaObjects{}, nil },
			roles:       func(context.Context) ([]RoleMeta, error) { return nil, nil },
			nodes:       func(context.Context) ([]NodeMeta, error) { return nil, nil },
		}
		if mut != nil {
			mut(o)
		}
		return o, nil
	}
	m := newTestManager(t, d, opts...)
	id, _ := connect(t, m, d)
	return m, id
}

func TestMetadata_ObjectsAreGroupedPerKeyspaceAndViewsAreNotTables(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.objects = func(context.Context) (SchemaObjects, error) {
			return SchemaObjects{
				Views:   []ViewMeta{{Keyspace: "shop", Name: "orders_by_email", BaseTable: "orders"}},
				Indexes: []IndexMeta{{Keyspace: "shop", Table: "orders", Name: "orders_email_idx", Kind: "COMPOSITES"}},
				Types:   []TypeMeta{{Keyspace: "shop", Name: "address", FieldNames: []string{"street", "zip"}, FieldTypes: []string{"text", "int"}}},
				Functions: []FunctionMeta{{
					Keyspace: "shop", Name: "plus", ArgumentNames: []string{"a", "b"}, ArgumentTypes: []string{"int", "int"},
					ReturnType: "int", Language: "java", CalledOnNullInput: true,
				}},
				Aggregates: []AggregateMeta{{Keyspace: "shop", Name: "total", ArgumentTypes: []string{"int"}, ReturnType: "int", StateFunc: "plus", StateType: "int", InitialCond: "0"}},
			}, nil
		}
	})
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	shop := md.Keyspaces[0]
	var tables []string
	for _, tb := range shop.Tables {
		tables = append(tables, tb.Name)
	}
	if !reflect.DeepEqual(tables, []string{"items", "orders"}) {
		t.Fatalf("a view is listed as a table: %v", tables)
	}
	if len(shop.Views) != 1 || shop.Views[0].BaseTable != "orders" {
		t.Fatalf("views = %+v", shop.Views)
	}
	v := shop.Views[0]
	if !reflect.DeepEqual(v.PartitionKeys, []string{"email"}) || !reflect.DeepEqual(v.ClusteringKeys, []string{"id"}) || len(v.Columns) != 2 {
		t.Errorf("view columns and keys = %+v", v)
	}
	if len(shop.Indexes) != 1 || shop.Indexes[0].Kind != "COMPOSITES" || shop.Indexes[0].Table != "orders" {
		t.Errorf("indexes = %+v", shop.Indexes)
	}
	if len(shop.Types) != 1 || len(shop.Types[0].FieldNames) != 2 || shop.Types[0].FieldTypes[1] != "int" {
		t.Errorf("types = %+v", shop.Types)
	}
	if len(shop.Functions) != 1 || !shop.Functions[0].CalledOnNullInput || shop.Functions[0].Language != "java" {
		t.Errorf("functions = %+v", shop.Functions)
	}
	if len(shop.Aggregates) != 1 || shop.Aggregates[0].InitialCond != "0" {
		t.Errorf("aggregates = %+v", shop.Aggregates)
	}
	virtual := md.Keyspaces[1]
	if len(virtual.Views)+len(virtual.Indexes)+len(virtual.Types)+len(virtual.Functions)+len(virtual.Aggregates) != 0 {
		t.Errorf("a virtual keyspace has objects: %+v", virtual)
	}
}

func TestMetadata_SessionWithoutObjectReaderHasEmptyLists(t *testing.T) {
	m, id, _ := bulkManager(t, func(context.Context) ([]SchemaColumn, []SchemaColumn, error) {
		return []SchemaColumn{{Keyspace: "shop", Table: "orders", TableOnly: true}}, nil, nil
	})
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	ks := md.Keyspaces[0]
	if ks.Views == nil || ks.Indexes == nil || ks.Types == nil || ks.Functions == nil || ks.Aggregates == nil || md.Roles == nil || md.Nodes == nil {
		t.Errorf("a list is nil, which the page would read as missing: %+v", md)
	}
	if len(ks.Views)+len(md.Roles)+len(md.Nodes) != 0 {
		t.Errorf("objects from nowhere: %+v", md)
	}
}

func TestMetadata_ObjectsWithNamesThatAreNotIdentifiersAreLeftOut(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.objects = func(context.Context) (SchemaObjects, error) {
			return SchemaObjects{
				Types: []TypeMeta{
					{Keyspace: "shop", Name: "good"},
					{Keyspace: "shop", Name: "bad name"},
					{Keyspace: "shop", Name: `"Quoted"`},
					{Keyspace: "no ks", Name: "t"},
				},
				Indexes: []IndexMeta{{Keyspace: "shop", Table: "bad table", Name: "i"}},
			}, nil
		}
	})
	md, _ := m.Metadata(context.Background(), id)
	if got := md.Keyspaces[0].Types; len(got) != 1 || got[0].Name != "good" {
		t.Errorf("types = %+v", got)
	}
	if len(md.Keyspaces[0].Indexes) != 0 {
		t.Errorf("indexes = %+v", md.Keyspaces[0].Indexes)
	}
}

func TestMetadata_ObjectListsAreCapped(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.objects = func(context.Context) (SchemaObjects, error) {
			var s SchemaObjects
			for i := 0; i < 30; i++ {
				s.Types = append(s.Types, TypeMeta{Keyspace: "shop", Name: "t" + string(rune('a'+i%26)) + string(rune('a'+i/26))})
			}
			s.Functions = []FunctionMeta{{Keyspace: "shop", Name: "f", ArgumentNames: make([]string, maxMetaParts+10)}}
			return s, nil
		}
	}, WithLimits(Limits{MaxListItems: 10}))
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(md.Keyspaces[0].Types); n != 10 {
		t.Errorf("%d types, want the cap of 10", n)
	}
	if !md.Truncated {
		t.Error("a cut list is not marked truncated")
	}
	if n := len(md.Keyspaces[0].Functions[0].ArgumentNames); n != maxMetaParts {
		t.Errorf("%d argument names, want %d", n, maxMetaParts)
	}
}

func TestMetadata_TypeFieldsAndTypesStayPaired(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.objects = func(context.Context) (SchemaObjects, error) {
			return SchemaObjects{Types: []TypeMeta{{Keyspace: "shop", Name: "u", FieldNames: []string{"a", "b", "c"}, FieldTypes: []string{"int"}}}}, nil
		}
	})
	md, _ := m.Metadata(context.Background(), id)
	u := md.Keyspaces[0].Types[0]
	if len(u.FieldTypes) != len(u.FieldNames) {
		t.Errorf("fields %v, types %v", u.FieldNames, u.FieldTypes)
	}
}

func TestMetadata_RolesAreSortedCleanedAndCapped(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.roles = func(context.Context) ([]RoleMeta, error) {
			return []RoleMeta{
				{Name: "reader"}, {Name: "cassandra", Superuser: true}, {Name: "reader"}, {Name: ""}, {Name: " \x00\n "},
				{Name: "ev\x1bil‮"}, {Name: strings.Repeat("r", 5000)},
			}, nil
		}
	})
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range md.Roles {
		names = append(names, r.Name)
		if len(r.Name) > maxMetaText {
			t.Errorf("role name of %d bytes", len(r.Name))
		}
		if strings.ContainsAny(r.Name, "\x00\n\x1b") {
			t.Errorf("control characters in %q", r.Name)
		}
	}
	if len(names) != 4 || names[0] != "cassandra" || !md.Roles[0].Superuser || names[1] != "evil" {
		t.Errorf("roles = %q", names)
	}
}

func TestMetadata_TooManyRolesAreCut(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.roles = func(context.Context) ([]RoleMeta, error) {
			var l []RoleMeta
			for i := 0; i < maxMetaRoles+50; i++ {
				l = append(l, RoleMeta{Name: "role" + strings.Repeat("x", i%7) + string(rune('A'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))})
			}
			return l, nil
		}
	})
	md, _ := m.Metadata(context.Background(), id)
	if len(md.Roles) > maxMetaRoles || !md.Truncated {
		t.Errorf("%d roles, truncated %v", len(md.Roles), md.Truncated)
	}
}

func TestMetadata_NodesCarryOnlyDatacenterAndRack(t *testing.T) {
	m, id := objectsManager(t, func(o *objSession) {
		o.nodes = func(context.Context) ([]NodeMeta, error) {
			return []NodeMeta{{Datacenter: "dc1", Rack: "r1"}, {Datacenter: "dc1", Rack: "r1"}, {Datacenter: "dc2", Rack: "r9"}}, nil
		}
	})
	md, _ := m.Metadata(context.Background(), id)
	if len(md.Nodes) != 3 || md.Nodes[2].Datacenter != "dc2" {
		t.Errorf("nodes = %+v", md.Nodes)
	}
	if got := reflect.TypeOf(NodeMeta{}).NumField(); got != 2 {
		t.Errorf("NodeMeta has %d fields; an address must not be added to it", got)
	}
}

func TestMetadata_FailedObjectReadsAreNotFailuresOfTheTree(t *testing.T) {
	errUnauth := errors.New("Unauthorized: User cassandra has no SELECT permission on <table system_auth.roles> 10.1.2.3")
	m, id := objectsManager(t, func(o *objSession) {
		o.objects = func(context.Context) (SchemaObjects, error) { return SchemaObjects{}, errUnauth }
		o.roles = func(context.Context) ([]RoleMeta, error) { return nil, errUnauth }
		o.nodes = func(context.Context) ([]NodeMeta, error) { return nil, errUnauth }
	})
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatalf("tree failed: %v", err)
	}
	if len(md.Keyspaces) != 2 || len(md.Roles)+len(md.Nodes) != 0 || len(md.Keyspaces[0].Tables) == 0 {
		t.Errorf("md = %+v", md)
	}
	// With the object read failed, nothing of the error is in the tree.
	if strings.Contains(asText(md), "10.1.2.3") {
		t.Error("the error text reached the tree")
	}
}

func asText(md ClusterMetadata) string { return strings.TrimSpace(strings.Join(flatten(md), " ")) }

func flatten(md ClusterMetadata) []string {
	out := []string{md.ClusterName, md.Partitioner}
	for _, r := range md.Roles {
		out = append(out, r.Name)
	}
	for _, k := range md.Keyspaces {
		out = append(out, k.Name)
	}
	return out
}

func TestMetadata_ObjectReadsStopWithTheCaller(t *testing.T) {
	for _, which := range []string{"objects", "roles", "nodes"} {
		t.Run(which, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			m, id := objectsManager(t, func(o *objSession) {
				stop := func() { cancel() }
				switch which {
				case "objects":
					o.objects = func(context.Context) (SchemaObjects, error) { stop(); return SchemaObjects{}, context.Canceled }
				case "roles":
					o.roles = func(context.Context) ([]RoleMeta, error) { stop(); return nil, context.Canceled }
				case "nodes":
					o.nodes = func(context.Context) ([]NodeMeta, error) { stop(); return nil, context.Canceled }
				}
			})
			if _, err := m.Metadata(ctx, id); err == nil {
				t.Fatal("a canceled read answered a tree")
			}
		})
	}
}

func TestMetadata_ViewColumnsReadOneByOneWithoutBulk(t *testing.T) {
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		fs := d.add(&fakeSession{version: "5.0.4"})
		schemaFake(fs)
		base := fs.table
		fs.table = func(ctx context.Context, ks, tb string) (TableDetail, error) {
			if tb == "orders_by_email" {
				return TableDetail{Keyspace: ks, Name: tb, Columns: []ColumnInfo{{Name: "email", Type: "text", Kind: "partition_key"}}, PartitionKeys: []string{"email"}}, nil
			}
			return base(ctx, ks, tb)
		}
		return &plainObjSession{fakeSession: fs}, nil
	}
	m := newTestManager(t, d)
	id, _ := connect(t, m, d)
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	v := md.Keyspaces[0].Views
	if len(v) != 1 || len(v[0].Columns) != 1 || v[0].PartitionKeys[0] != "email" {
		t.Errorf("views = %+v", v)
	}
}

type plainObjSession struct{ *fakeSession }

func (*plainObjSession) SchemaObjects(context.Context) (SchemaObjects, error) {
	return SchemaObjects{Views: []ViewMeta{{Keyspace: "shop", Name: "orders_by_email", BaseTable: "orders"}}}, nil
}
func (*plainObjSession) Roles(context.Context) ([]RoleMeta, error)    { return nil, nil }
func (*plainObjSession) Topology(context.Context) ([]NodeMeta, error) { return nil, nil }
