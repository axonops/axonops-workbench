package cqlai

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
)

// bulkSession is a fakeSession that can also read the schema in bulk.
type bulkSession struct {
	*fakeSession
	schema func(ctx context.Context) ([]SchemaColumn, []SchemaColumn, error)
}

func (b *bulkSession) Schema(ctx context.Context) ([]SchemaColumn, []SchemaColumn, error) {
	return b.schema(ctx)
}

func col(ks, t, name, typ, kind string, pos int, order string) SchemaColumn {
	return SchemaColumn{Keyspace: ks, Table: t, Column: ColumnInfo{Name: name, Type: typ, Kind: kind, Position: pos, ClusteringOrder: order}}
}

func bulkManager(t *testing.T, schema func(context.Context) ([]SchemaColumn, []SchemaColumn, error)) (*Manager, string, *atomic.Int32) {
	t.Helper()
	var perTable atomic.Int32
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		fs := d.add(&fakeSession{version: "5.0.4"})
		schemaFake(fs)
		inner := fs.table
		fs.table = func(ctx context.Context, ks, tb string) (TableDetail, error) {
			perTable.Add(1)
			return inner(ctx, ks, tb)
		}
		return &bulkSession{fakeSession: fs, schema: schema}, nil
	}
	m := newTestManager(t, d)
	id, _ := connect(t, m, d)
	return m, id, &perTable
}

func TestMetadata_BulkSchemaReadsNoTableOneByOne(t *testing.T) {
	regular := []SchemaColumn{
		{Keyspace: "shop", Table: "orders", TableOnly: true},
		{Keyspace: "shop", Table: "items", TableOnly: true},
		{Keyspace: "shop", Table: "empty", TableOnly: true},
		// system_schema.columns comes back by column name, not key order.
		col("shop", "orders", "amount", "decimal", "regular", -1, "none"),
		col("shop", "orders", "b_day", "date", "partition_key", 1, "none"),
		col("shop", "orders", "a_shop", "text", "partition_key", 0, "none"),
		col("shop", "orders", "z_time", "timestamp", "clustering", 0, "desc"),
		col("shop", "orders", "y_id", "uuid", "clustering", 1, "asc"),
		col("shop", "orders", "note", "text", "static", -1, "none"),
		col("shop", "items", "id", "uuid", "partition_key", 0, "none"),
	}
	virtual := []SchemaColumn{
		{Keyspace: "system_views", Table: "clients", TableOnly: true},
		col("system_views", "clients", "address", "inet", "partition_key", 0, "none"),
	}
	m, id, perTable := bulkManager(t, func(context.Context) ([]SchemaColumn, []SchemaColumn, error) {
		return regular, virtual, nil
	})

	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n := perTable.Load(); n != 0 {
		t.Errorf("%d tables were read one by one", n)
	}
	shop := md.Keyspaces[0]
	var names []string
	for _, tb := range shop.Tables {
		names = append(names, tb.Name)
	}
	if !reflect.DeepEqual(names, []string{"empty", "items", "orders"}) {
		t.Fatalf("tables = %v", names)
	}
	orders := shop.Tables[2]
	if orders.Keyspace != "shop" {
		t.Errorf("keyspace = %q", orders.Keyspace)
	}
	if !reflect.DeepEqual(orders.PartitionKeys, []string{"a_shop", "b_day"}) || !reflect.DeepEqual(orders.ClusteringKeys, []string{"z_time", "y_id"}) {
		t.Errorf("keys = %v / %v", orders.PartitionKeys, orders.ClusteringKeys)
	}
	var order []string
	for _, c := range orders.Columns {
		order = append(order, c.Name)
	}
	if !reflect.DeepEqual(order, []string{"a_shop", "b_day", "z_time", "y_id", "amount", "note"}) {
		t.Errorf("columns = %v", order)
	}
	if orders.Columns[2].ClusteringOrder != "desc" || orders.Columns[2].Type != "timestamp" {
		t.Errorf("clustering column = %+v", orders.Columns[2])
	}
	if len(shop.Tables[0].Columns) != 0 || shop.Tables[0].PartitionKeys == nil {
		t.Errorf("a table with no column = %+v", shop.Tables[0])
	}
	views := md.Keyspaces[1]
	if len(views.Tables) != 1 || views.Tables[0].Name != "clients" || views.Tables[0].PartitionKeys[0] != "address" {
		t.Errorf("virtual keyspace = %+v", views)
	}
}

func TestMetadata_VirtualSchemaUnreadableIsReadOneByOne(t *testing.T) {
	m, id, perTable := bulkManager(t, func(context.Context) ([]SchemaColumn, []SchemaColumn, error) {
		return []SchemaColumn{{Keyspace: "shop", Table: "orders", TableOnly: true}}, nil, nil
	})
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n := perTable.Load(); n != 1 {
		t.Errorf("%d tables read one by one, want only the virtual one", n)
	}
	if len(md.Keyspaces[0].Tables) != 1 || len(md.Keyspaces[1].Tables) != 1 || md.Keyspaces[1].Tables[0].Name != "clients" {
		t.Errorf("keyspaces = %+v", md.Keyspaces)
	}
}

func TestMetadata_BulkFailureFallsBackToOneByOne(t *testing.T) {
	m, id, perTable := bulkManager(t, func(context.Context) ([]SchemaColumn, []SchemaColumn, error) {
		return nil, nil, errors.New("unauthorized")
	})
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n := perTable.Load(); n != 3 {
		t.Errorf("%d tables read one by one, want 3", n)
	}
	if len(md.Keyspaces[0].Tables) != 2 || len(md.Keyspaces[0].Tables[0].Columns) != 2 {
		t.Errorf("shop = %+v", md.Keyspaces[0])
	}
}

func TestMetadata_BulkReadStopsWithTheCaller(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m, id, _ := bulkManager(t, func(context.Context) ([]SchemaColumn, []SchemaColumn, error) {
		cancel()
		return nil, nil, context.Canceled
	})
	if _, err := m.Metadata(ctx, id); err == nil {
		t.Fatal("a canceled read answered a schema")
	}
}
