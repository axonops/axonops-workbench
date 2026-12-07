package cqlai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func schemaFake(fs *fakeSession) {
	fs.query = func(_ context.Context, req PageRequest) (Page, error) {
		if !strings.Contains(req.Statement, "system.local") {
			return Page{}, errors.New("unexpected statement")
		}
		return Page{
			Columns: []Column{{Name: "cluster_name"}, {Name: "partitioner"}},
			Rows:    [][]any{{"Test Cluster", "org.apache.cassandra.dht.Murmur3Partitioner"}},
		}, nil
	}
	fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) {
		return []KeyspaceInfo{
			{Name: "shop", Replication: map[string]string{"class": "SimpleStrategy", "replication_factor": "1"}},
			{Name: "system_views", Virtual: true},
		}, nil
	}
	fs.tables = func(_ context.Context, ks string) ([]TableSummary, error) {
		if ks == "shop" {
			return []TableSummary{{Name: "orders"}, {Name: "items"}}, nil
		}
		return []TableSummary{{Name: "clients", Virtual: true}}, nil
	}
	fs.table = func(_ context.Context, ks, tb string) (TableDetail, error) {
		return TableDetail{
			Keyspace: ks, Name: tb,
			Columns:       []ColumnInfo{{Name: "id", Type: "uuid", Kind: "partition_key"}, {Name: "note", Type: "text", Kind: "regular"}},
			PartitionKeys: []string{"id"},
		}, nil
	}
}

func TestMetadataTree_HappyPath(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	schemaFake(fs)

	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatalf("Metadata: %v", err)
	}
	if md.ClusterName != "Test Cluster" || !strings.HasSuffix(md.Partitioner, "Murmur3Partitioner") || md.Truncated {
		t.Fatalf("identity = %+v", md)
	}
	if len(md.Keyspaces) != 2 || md.Keyspaces[0].Name != "shop" || !md.Keyspaces[1].Virtual {
		t.Fatalf("keyspaces = %+v", md.Keyspaces)
	}
	shop := md.Keyspaces[0]
	if len(shop.Tables) != 2 || shop.Tables[0].Name != "orders" || shop.Tables[0].Keyspace != "shop" || len(shop.Tables[0].Columns) != 2 {
		t.Fatalf("tables = %+v", shop.Tables)
	}
	if shop.Replication["class"] != "SimpleStrategy" {
		t.Fatalf("replication = %v", shop.Replication)
	}
	if fs.overlap.Load() {
		t.Fatal("calls overlapped on one session")
	}
	// The same through the bound facade.
	if _, err := NewService(m).Metadata(context.Background(), id); err != nil {
		t.Fatalf("Service.Metadata: %v", err)
	}
}

func TestMetadataTree_NeverNilLists(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { return []KeyspaceInfo{{Name: "empty"}}, nil }
	fs.tables = func(context.Context, string) ([]TableSummary, error) { return []TableSummary{{Name: "t"}}, nil }
	fs.table = func(context.Context, string, string) (TableDetail, error) { return TableDetail{}, nil }
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	tb := md.Keyspaces[0].Tables[0]
	if tb.Columns == nil || tb.PartitionKeys == nil || tb.ClusteringKeys == nil {
		t.Fatalf("a list is nil: %+v", tb)
	}
}

func TestMetadataTree_SessionErrors(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	ctx := context.Background()
	for _, id := range []string{"", "nope", strings.Repeat("x", 500)} {
		if _, err := m.Metadata(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Metadata(%q) = %v, want ErrNotFound", id, err)
		}
	}
	id, _ := connect(t, m, d)
	if err := m.Close(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Metadata(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after close = %v", err)
	}
}

func TestMetadataTree_DriverFailures(t *testing.T) {
	secret := "read from " + testHost + ": " + testPass
	tests := []struct {
		name    string
		setup   func(fs *fakeSession)
		wantErr error
		check   func(t *testing.T, md ClusterMetadata)
	}{
		{"keyspace list fails", func(fs *fakeSession) {
			fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { return nil, ErrExecute }
		}, ErrExecute, nil},
		{"identity unreadable is not fatal", func(fs *fakeSession) {
			schemaFake(fs)
			fs.query = func(context.Context, PageRequest) (Page, error) { return Page{}, errors.New(secret) }
		}, nil, func(t *testing.T, md ClusterMetadata) {
			if md.ClusterName != "" || len(md.Keyspaces) != 2 {
				t.Fatalf("md = %+v", md)
			}
		}},
		{"table list fails: keyspace kept without tables", func(fs *fakeSession) {
			schemaFake(fs)
			fs.tables = func(context.Context, string) ([]TableSummary, error) { return nil, errors.New(secret) }
		}, nil, func(t *testing.T, md ClusterMetadata) {
			if len(md.Keyspaces) != 2 || len(md.Keyspaces[0].Tables) != 0 {
				t.Fatalf("md = %+v", md)
			}
		}},
		{"one table fails: listed by name", func(fs *fakeSession) {
			schemaFake(fs)
			fs.table = func(_ context.Context, ks, tb string) (TableDetail, error) {
				if tb == "orders" {
					return TableDetail{}, errors.New(secret)
				}
				return TableDetail{Columns: []ColumnInfo{{Name: "id"}}}, nil
			}
		}, nil, func(t *testing.T, md ClusterMetadata) {
			orders := md.Keyspaces[0].Tables[0]
			if orders.Name != "orders" || len(orders.Columns) != 0 || len(md.Keyspaces[0].Tables[1].Columns) != 1 {
				t.Fatalf("tables = %+v", md.Keyspaces[0].Tables)
			}
		}},
		{"panic in the driver", func(fs *fakeSession) {
			fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { panic(secret) }
		}, ErrExecute, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := &fakeDriver{}
			m := newTestManager(t, d)
			id, fs := connect(t, m, d)
			tc.setup(fs)
			md, err := NewService(m).Metadata(context.Background(), id)
			if tc.wantErr != nil {
				if err != tc.wantErr {
					t.Fatalf("err = %v, want the bare %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			tc.check(t, md)
		})
	}
}

func TestMetadataTree_UnsafeNamesAreLeftOut(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d)
	id, fs := connect(t, m, d)
	fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) {
		return []KeyspaceInfo{{Name: "ok"}, {Name: "bad;drop"}, {Name: ""}, {Name: strings.Repeat("k", 300)}}, nil
	}
	fs.tables = func(context.Context, string) ([]TableSummary, error) {
		return []TableSummary{{Name: "t"}, {Name: "a b"}, {Name: "x\ny"}}, nil
	}
	md, err := m.Metadata(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(md.Keyspaces) != 1 || md.Keyspaces[0].Name != "ok" || len(md.Keyspaces[0].Tables) != 1 {
		t.Fatalf("md = %+v", md)
	}
}

func TestMetadataTree_Caps(t *testing.T) {
	t.Run("keyspaces", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d)
		id, fs := connect(t, m, d)
		fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) {
			l := make([]KeyspaceInfo, maxMetaKeyspaces+20)
			for i := range l {
				l[i].Name = fmt.Sprintf("ks%d", i)
			}
			return l, nil
		}
		md, err := m.Metadata(context.Background(), id)
		if err != nil || len(md.Keyspaces) != maxMetaKeyspaces || !md.Truncated {
			t.Fatalf("len=%d truncated=%v err=%v", len(md.Keyspaces), md.Truncated, err)
		}
	})
	t.Run("tables", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d, WithLimits(Limits{MaxListItems: 100000}))
		id, fs := connect(t, m, d)
		fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { return []KeyspaceInfo{{Name: "ks"}}, nil }
		fs.tables = func(context.Context, string) ([]TableSummary, error) {
			l := make([]TableSummary, maxMetaTables+10)
			for i := range l {
				l[i].Name = fmt.Sprintf("t%d", i)
			}
			return l, nil
		}
		md, err := m.Metadata(context.Background(), id)
		if err != nil || len(md.Keyspaces[0].Tables) != maxMetaTables || !md.Truncated {
			t.Fatalf("tables=%d truncated=%v err=%v", len(md.Keyspaces[0].Tables), md.Truncated, err)
		}
	})
	t.Run("columns", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d, WithLimits(Limits{MaxListItems: 100000}))
		id, fs := connect(t, m, d)
		fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { return []KeyspaceInfo{{Name: "ks"}}, nil }
		fs.tables = func(context.Context, string) ([]TableSummary, error) {
			return []TableSummary{{Name: "a"}, {Name: "b"}}, nil
		}
		fs.table = func(context.Context, string, string) (TableDetail, error) {
			return TableDetail{Columns: make([]ColumnInfo, maxMetaColumns/2+1)}, nil
		}
		md, err := m.Metadata(context.Background(), id)
		if err != nil || !md.Truncated || len(md.Keyspaces[0].Tables[0].Columns) == 0 || len(md.Keyspaces[0].Tables[1].Columns) != 0 {
			t.Fatalf("truncated=%v err=%v tables=%d", md.Truncated, err, len(md.Keyspaces[0].Tables))
		}
	})
}

func TestMetadataTree_TimeoutAndCancel(t *testing.T) {
	t.Run("whole read has one timeout", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d, WithLimits(Limits{MetadataTimeout: 60 * time.Millisecond}))
		id, fs := connect(t, m, d)
		fs.keyspaces = func(context.Context) ([]KeyspaceInfo, error) { return []KeyspaceInfo{{Name: "ks"}}, nil }
		fs.tables = func(context.Context, string) ([]TableSummary, error) {
			l := make([]TableSummary, 50)
			for i := range l {
				l[i].Name = fmt.Sprintf("t%d", i)
			}
			return l, nil
		}
		fs.table = func(ctx context.Context, _, _ string) (TableDetail, error) {
			select {
			case <-time.After(20 * time.Millisecond):
			case <-ctx.Done():
			}
			return TableDetail{}, nil
		}
		start := time.Now()
		_, err := m.Metadata(context.Background(), id)
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", err)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("took %v", time.Since(start))
		}
	})
	t.Run("caller gives up", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d)
		id, fs := connect(t, m, d)
		release := make(chan struct{})
		fs.keyspaces = func(ctx context.Context) ([]KeyspaceInfo, error) {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, ctx.Err()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		defer close(release)
		if _, err := NewService(m).Metadata(ctx, id); err != ErrTimeout && err != ErrCanceled {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("busy session", func(t *testing.T) {
		d := &fakeDriver{}
		m := newTestManager(t, d)
		id, fs := connect(t, m, d)
		started, release := make(chan struct{}), make(chan struct{})
		fs.query = func(ctx context.Context, _ PageRequest) (Page, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return Page{}, nil
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT 1"})
		}()
		<-started
		if _, err := m.Metadata(context.Background(), id); !errors.Is(err, ErrBusy) {
			t.Fatalf("err = %v, want ErrBusy", err)
		}
		close(release)
		<-done
	})
}
