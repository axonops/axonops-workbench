package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

func shopMetadata() cqlai.ClusterMetadata {
	return cqlai.ClusterMetadata{
		ClusterName: "Test Cluster",
		Partitioner: "org.apache.cassandra.dht.Murmur3Partitioner",
		Keyspaces: []cqlai.KeyspaceMeta{{
			Name:        "shop",
			Replication: map[string]string{"class": "SimpleStrategy", "replication_factor": "1"},
			Tables: []cqlai.TableDetail{{
				Keyspace: "shop", Name: "orders",
				Columns: []cqlai.ColumnInfo{
					{Name: "id", Type: "uuid", Kind: "partition_key"},
					{Name: "at", Type: "timestamp", Kind: "clustering", ClusteringOrder: "desc"},
					{Name: "note", Type: "text", Kind: "regular"},
					{Name: "tag", Type: "text", Kind: "static"},
				},
				PartitionKeys: []string{"id"}, ClusteringKeys: []string{"at"},
			}},
		}},
	}
}

// openSession makes the page's session for conn1 through pty:create.
func openMetaSession(t *testing.T, r *cqlRig) {
	t.Helper()
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if _, ok := r.h.session(Call{Window: WindowMain}, "conn1"); !ok {
		t.Fatal("no session")
	}
}

func decodeMeta(t *testing.T, rp Reply) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(asJSON(t, rp.Payload)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPtyMetadata_AnswersWithTheTreeTheRendererBuilds(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.meta = shopMetadata()

	replies := r.send(t, PtyMetadata, `{"id":"conn1","metadataSendID":"abc12"}`)
	if len(replies) != 1 || replies[0].Channel != "connection:metadata:abc12:conn1" {
		t.Fatalf("replies = %+v", replies)
	}
	if len(r.cql.metaIDs) != 1 || r.cql.metaIDs[0] != "sess-b" {
		t.Fatalf("service called with %v, want the cqlai session of the connection", r.cql.metaIDs)
	}
	m := decodeMeta(t, replies[0])
	if m["connectionID"] != "conn1" {
		t.Fatalf("connectionID = %v", m["connectionID"])
	}
	res := m["result"].(map[string]any)
	if res["success"] != true {
		t.Fatalf("result = %v", res)
	}
	data := res["data"].(map[string]any)
	if data["cluster_name"] != "Test Cluster" || data["partitioner"] == "" {
		t.Fatalf("data = %v", data)
	}
	for _, k := range []string{"hosts_info", "roles", "keyspaces"} {
		if _, ok := data[k].([]any); !ok {
			t.Fatalf("%s is %T, the tree needs a list", k, data[k])
		}
	}
	ks := data["keyspaces"].([]any)[0].(map[string]any)
	for _, k := range []string{"views", "indexes", "user_types", "functions", "aggregates", "tables"} {
		if _, ok := ks[k].([]any); !ok {
			t.Fatalf("keyspace %s is %T", k, ks[k])
		}
	}
	if ks["replication_strategy"].(map[string]any)["class"] != "SimpleStrategy" {
		t.Fatalf("keyspace = %v", ks)
	}
	tb := ks["tables"].([]any)[0].(map[string]any)
	names := func(k string) string {
		var out []string
		for _, c := range tb[k].([]any) {
			out = append(out, c.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if names("partition_key") != "id" || names("clustering_key") != "at" || names("primary_key") != "id,at" || names("columns") != "note,tag" {
		t.Fatalf("table = %v", tb)
	}
	if ck := tb["clustering_key"].([]any)[0].(map[string]any); ck["is_reversed"] != true || ck["cql_type"] != "timestamp" {
		t.Fatalf("clustering key = %v", ck)
	}
	if cols := tb["columns"].([]any); cols[1].(map[string]any)["is_static"] != true || cols[0].(map[string]any)["is_static"] != false {
		t.Fatalf("columns = %v", cols)
	}
}

func TestPtyMetadata_FailuresAreAnsweredWithAFixedText(t *testing.T) {
	leaky := errors.New("read from " + cqlHost + " password=" + cqlPass)
	cases := []struct {
		name  string
		setup func(r *cqlRig)
		body  string
		want  string
	}{
		{"unknown session", func(r *cqlRig) {}, `{"id":"nope","metadataSendID":"m1"}`, "no such session [session]"},
		{"driver failure", func(r *cqlRig) { r.cql.metaErr = leaky }, `{"id":"conn1","metadataSendID":"m1"}`, "the request failed [failed]"},
		{"timeout", func(r *cqlRig) { r.cql.metaErr = cqlai.ErrTimeout }, `{"id":"conn1","metadataSendID":"m1"}`, "the request timed out [timeout]"},
		{"busy", func(r *cqlRig) { r.cql.metaErr = cqlai.ErrBusy }, `{"id":"conn1","metadataSendID":"m1"}`, "the session is busy [busy]"},
		{"unknown field", func(r *cqlRig) {}, `{"id":"conn1","metadataSendID":"m1","x":1}`, "not valid [invalid]"},
		{"wrong type", func(r *cqlRig) {}, `{"id":"conn1","metadataSendID":7}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newCQLRig(t, storedSource())
			openMetaSession(t, r)
			c.setup(r)
			if c.want == "" {
				if _, err := r.svc.Send(context.Background(), PtyMetadata, json.RawMessage(c.body)); !errors.Is(err, ErrBadPayload) {
					t.Fatalf("err = %v, want ErrBadPayload", err)
				}
				return
			}
			replies := r.send(t, PtyMetadata, c.body)
			if len(replies) != 1 || !strings.HasPrefix(replies[0].Channel, "connection:metadata:m1:") {
				t.Fatalf("replies = %+v", replies)
			}
			got := asJSON(t, replies[0].Payload)
			res := decodeMeta(t, replies[0])["result"].(map[string]any)
			if res["success"] != false || res["data"] != nil || !strings.Contains(got, c.want) {
				t.Fatalf("answer %s, want failure containing %q", got, c.want)
			}
			for _, secret := range []string{cqlHost, cqlPass, cqlUser} {
				if strings.Contains(got, secret) {
					t.Fatalf("answer echoes %q", secret)
				}
			}
		})
	}
}

func TestPtyMetadata_BadPayloadsAndWindows(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	for _, body := range []string{
		`null`, `{}`, `[]`, `"x"`, `{"id":"conn1"}`, `{"metadataSendID":"m1"}`,
		`{"id":"a:b","metadataSendID":"m1"}`, `{"id":"conn1","metadataSendID":"m:1"}`,
		`{"id":"conn1","metadataSendID":"m*"}`, `{"id":"conn1","metadataSendID":"` + strings.Repeat("a", 65) + `"}`,
		`{"id":"conn1","metadataSendID":"m1"} {"x":1}`,
	} {
		if _, err := r.svc.Send(context.Background(), PtyMetadata, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: err = %v, want ErrBadPayload", body, err)
		}
	}
	if _, err := r.svc.Send(context.Background(), PtyMetadata, json.RawMessage(strings.Repeat("a", metadataPayload+1))); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized: %v", err)
	}
	if len(r.cql.metaIDs) != 0 {
		t.Fatal("a bad payload reached the service")
	}
	intro := serviceOf(t, WindowIntro, r.h.entries())
	for _, ch := range []string{PtyMetadata, PtyCQLDesc} {
		if _, err := intro.Send(context.Background(), ch, json.RawMessage(`{}`)); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s from intro: %v", ch, err)
		}
	}
	if _, err := r.svc.Invoke(context.Background(), PtyMetadata, json.RawMessage(`{}`)); !errors.Is(err, ErrUnknownChannel) {
		t.Fatalf("invoke on a send channel: %v", err)
	}
}

func TestPtyMetadata_AnotherWindowsSessionIsNotReachable(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	// A session is keyed by the window that made it: the same ID asked from
	// another window finds nothing. The intro cannot call the channel at all,
	// so this is checked at the handler.
	_, err := r.h.metadata(context.Background(), Call{Window: "other"}, json.RawMessage(`{"id":"conn1","metadataSendID":"m1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.cql.metaIDs) != 0 {
		t.Fatal("another window reached the session")
	}
}

func TestPtyMetadata_CallerTimeoutEndsTheCall(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.blockMeta = true
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	replies, err := r.svc.Send(ctx, PtyMetadata, json.RawMessage(`{"id":"conn1","metadataSendID":"m1"}`))
	if err == nil && (len(replies) != 1 || !strings.Contains(asJSON(t, replies[0].Payload), `"success":false`)) {
		t.Fatalf("replies = %+v", replies)
	}
}

func TestPtyMetadata_NoServiceIsAnswered(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.h.cql = nil
	replies := r.send(t, PtyMetadata, `{"id":"conn1","metadataSendID":"m1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"success":false`) {
		t.Fatalf("%s", got)
	}
}

func TestDDLTarget(t *testing.T) {
	cases := []struct {
		name         string
		scope        descScope
		kind, ks, nm string
		ok           bool
	}{
		{"cluster", descScope{Cluster: true}, "cluster", "", "", true},
		{"cluster with more", descScope{Cluster: true, Keyspace: "k"}, "", "", "", false},
		{"keyspace", descScope{Keyspace: "k"}, "keyspace", "k", "", true},
		{"table", descScope{Keyspace: "k", Table: "t"}, "tables", "k", "t", true},
		{"index sends its table too", descScope{Keyspace: "k", Table: "k", Index: "i"}, "indexes", "k", "i", true},
		{"index alone", descScope{Keyspace: "k", Index: "i"}, "indexes", "k", "i", true},
		{"type", descScope{Keyspace: "k", Type: "u"}, "types", "k", "u", true},
		{"function", descScope{Keyspace: "k", Function: "f"}, "functions", "k", "f", true},
		{"aggregate", descScope{Keyspace: "k", Aggregate: "a"}, "aggregates", "k", "a", true},
		{"view", descScope{Keyspace: "k", View: "v"}, "views", "k", "v", true},
		{"column has none", descScope{Keyspace: "k", Table: "t", Column: "c"}, "", "", "", false},
		{"no keyspace", descScope{Table: "t"}, "", "", "", false},
		{"empty", descScope{}, "", "", "", false},
		{"two kinds", descScope{Keyspace: "k", Type: "u", View: "v"}, "", "", "", false},
		{"table and type", descScope{Keyspace: "k", Table: "t", Type: "u"}, "", "", "", false},
	}
	for _, c := range cases {
		kind, ks, nm, ok := ddlTarget(c.scope)
		if ok != c.ok || kind != c.kind || ks != c.ks || nm != c.nm {
			t.Errorf("%s: got %q %q %q %v", c.name, kind, ks, nm, ok)
		}
	}
}

func TestPtyCQLDesc_AnswersWithTheDDL(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.ddl = "CREATE TABLE shop.orders (id uuid PRIMARY KEY);"
	replies := r.send(t, PtyCQLDesc, `{"id":"conn1","cqlDescSendID":"d1","scope":{"keyspace":"shop","table":"orders"}}`)
	if len(replies) != 1 || replies[0].Channel != "connection:cql-desc:d1:conn1" {
		t.Fatalf("replies = %+v", replies)
	}
	want := `{"result":{"success":true,"data":{"ddl":"CREATE TABLE shop.orders (id uuid PRIMARY KEY);"}},"connectionID":"conn1"}`
	if got := asJSON(t, replies[0].Payload); got != want {
		t.Fatalf("answer\n got %s\nwant %s", got, want)
	}
	if got := r.cql.ddls[0]; got != [4]string{"sess-b", "tables", "shop", "orders"} {
		t.Fatalf("service got %v", got)
	}
}

func TestPtyCQLDesc_FailuresAreAnswered(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *cqlRig)
		body  string
		want  string
	}{
		{"column scope", func(*cqlRig) {}, `{"id":"conn1","cqlDescSendID":"d1","scope":{"keyspace":"k","table":"t","column":"c"}}`, "not valid [invalid]"},
		{"no scope", func(*cqlRig) {}, `{"id":"conn1","cqlDescSendID":"d1"}`, "not valid [invalid]"},
		{"unknown scope field", func(*cqlRig) {}, `{"id":"conn1","cqlDescSendID":"d1","scope":{"keyspace":"k","evil":1}}`, "not valid [invalid]"},
		{"unknown session", func(*cqlRig) {}, `{"id":"nope","cqlDescSendID":"d1","scope":{"cluster":true}}`, "no such session [session]"},
		{"driver failure", func(r *cqlRig) { r.cql.ddlErr = errors.New("on " + cqlHost + " " + cqlPass) }, `{"id":"conn1","cqlDescSendID":"d1","scope":{"cluster":true}}`, "the request failed [failed]"},
		{"invalid name from service", func(r *cqlRig) { r.cql.ddlErr = cqlai.ErrInvalidRequest }, `{"id":"conn1","cqlDescSendID":"d1","scope":{"keyspace":"bad name"}}`, "not valid [invalid]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newCQLRig(t, storedSource())
			openMetaSession(t, r)
			c.setup(r)
			replies := r.send(t, PtyCQLDesc, c.body)
			got := asJSON(t, replies[0].Payload)
			res := decodeMeta(t, replies[0])["result"].(map[string]any)
			if !strings.HasPrefix(replies[0].Channel, "connection:cql-desc:d1:") || res["success"] != false || !strings.Contains(got, c.want) {
				t.Fatalf("%s %s, want failure containing %q", replies[0].Channel, got, c.want)
			}
			for _, secret := range []string{cqlHost, cqlPass} {
				if strings.Contains(got, secret) {
					t.Fatalf("answer echoes %q", secret)
				}
			}
		})
	}
}

func TestPtyCQLDesc_BadPayloads(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	for _, body := range []string{
		`null`, `{}`, `[]`, `{"id":"conn1"}`, `{"id":"a:b","cqlDescSendID":"d1","scope":{"cluster":true}}`,
		`{"id":"conn1","cqlDescSendID":"d*","scope":{"cluster":true}}`,
		`{"id":"conn1","cqlDescSendID":"d1","scope":"{\"cluster\":true}"}`,
	} {
		if _, err := r.svc.Send(context.Background(), PtyCQLDesc, json.RawMessage(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: err = %v, want ErrBadPayload", body, err)
		}
	}
	if _, err := r.svc.Send(context.Background(), PtyCQLDesc, json.RawMessage(strings.Repeat("a", descPayload+1))); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized: %v", err)
	}
	if len(r.cql.ddls) != 0 {
		t.Fatal("a bad payload reached the service")
	}
}

func objectsMetadata() cqlai.ClusterMetadata {
	md := shopMetadata()
	md.Nodes = []cqlai.NodeMeta{
		{Datacenter: "dc2", Rack: "r1"}, {Datacenter: "dc1", Rack: "r2"}, {Datacenter: "dc1", Rack: "r1"}, {Datacenter: "dc1", Rack: "r1"},
	}
	md.Roles = []cqlai.RoleMeta{{Name: "cassandra", Superuser: true}, {Name: "reader"}}
	ks := &md.Keyspaces[0]
	ks.Tables = append(ks.Tables, cqlai.TableDetail{Keyspace: "shop", Name: "items"})
	ks.Views = []cqlai.ViewMeta{{
		Keyspace: "shop", Name: "orders_by_note", BaseTable: "orders",
		Columns: []cqlai.ColumnInfo{
			{Name: "note", Type: "text", Kind: "partition_key"},
			{Name: "id", Type: "uuid", Kind: "clustering", ClusteringOrder: "desc"},
			{Name: "tag", Type: "text", Kind: "regular"},
		},
		PartitionKeys: []string{"note"}, ClusteringKeys: []string{"id"},
	}}
	ks.Indexes = []cqlai.IndexMeta{
		{Keyspace: "shop", Table: "orders", Name: "orders_note_idx", Kind: "COMPOSITES"},
		{Keyspace: "shop", Table: "ghost", Name: "ghost_idx", Kind: "CUSTOM"},
	}
	ks.Types = []cqlai.TypeMeta{{Keyspace: "shop", Name: "address", FieldNames: []string{"street", "zip"}, FieldTypes: []string{"text", "int"}}}
	ks.Functions = []cqlai.FunctionMeta{{
		Keyspace: "shop", Name: "plus", ArgumentNames: []string{"a"}, ArgumentTypes: []string{"int"},
		ReturnType: "int", Language: "java", CalledOnNullInput: true,
	}}
	ks.Aggregates = []cqlai.AggregateMeta{{
		Keyspace: "shop", Name: "total", ArgumentTypes: []string{"int"}, ReturnType: "int",
		StateFunc: "plus", StateType: "int", InitialCond: "0",
	}}
	return md
}

func TestPtyMetadata_ObjectsAreAnsweredInTheShapeTheTreeReads(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.meta = objectsMetadata()

	replies := r.send(t, PtyMetadata, `{"id":"conn1","metadataSendID":"abc12"}`)
	data := decodeMeta(t, replies[0])["result"].(map[string]any)["data"].(map[string]any)
	ks := data["keyspaces"].([]any)[0].(map[string]any)
	get := func(v any, path ...string) any {
		for _, p := range path {
			v = v.(map[string]any)[p]
		}
		return v
	}

	view := ks["views"].([]any)[0].(map[string]any)
	if view["name"] != "orders_by_note" || view["base_table_name"] != "orders" {
		t.Fatalf("view = %v", view)
	}
	for _, k := range []string{"partition_key", "clustering_key", "columns"} {
		if _, ok := view[k].([]any); !ok {
			t.Fatalf("view %s = %v", k, view[k])
		}
	}
	if get(view["clustering_key"].([]any)[0], "is_reversed") != true || len(view["columns"].([]any)) != 1 {
		t.Fatalf("view = %v", view)
	}

	orders := ks["tables"].([]any)[0].(map[string]any)
	if n := len(orders["views"].([]any)); n != 1 {
		t.Errorf("the base table lists %d views", n)
	}
	idx := orders["indexes"].([]any)
	if len(idx) != 1 || get(idx[0], "name") != "orders_note_idx" || get(idx[0], "kind") != "COMPOSITES" {
		t.Errorf("table indexes = %v", idx)
	}
	items := ks["tables"].([]any)[1].(map[string]any)
	if len(items["views"].([]any))+len(items["indexes"].([]any)) != 0 {
		t.Errorf("a table with none lists some: %v", items)
	}
	// The tree places a keyspace's index under its table; one whose table is
	// not in the answer would stop the tree's loop, so it is left out.
	kidx := ks["indexes"].([]any)
	if len(kidx) != 1 || get(kidx[0], "name") != "orders_note_idx" {
		t.Errorf("keyspace indexes = %v", kidx)
	}

	ut := ks["user_types"].([]any)[0].(map[string]any)
	if ut["name"] != "address" || len(ut["field_names"].([]any)) != 2 || ut["field_types"].([]any)[1] != "int" {
		t.Errorf("user type = %v", ut)
	}
	fn := ks["functions"].([]any)[0].(map[string]any)
	if fn["language"] != "java" || fn["return_type"] != "int" || fn["called_on_null_input"] != true || len(fn["argument_names"].([]any)) != 1 {
		t.Errorf("function = %v", fn)
	}
	for _, k := range []string{"deterministic", "monotonic"} {
		if _, ok := fn[k].(bool); !ok {
			t.Errorf("function %s = %v", k, fn[k])
		}
	}
	ag := ks["aggregates"].([]any)[0].(map[string]any)
	if ag["state_func"] != "plus" || ag["initial_condition"] != "0" || ag["state_type"] != "int" || ag["final_func"] != "" {
		t.Errorf("aggregate = %v", ag)
	}

	roles := data["roles"].([]any)
	if len(roles) != 2 || get(roles[0], "role") != "cassandra" || get(roles[0], "is_superuser") != true || get(roles[1], "is_superuser") != false {
		t.Errorf("roles = %v", roles)
	}
}

func TestPtyMetadata_NodesAreAnsweredWithLabelsAndNoAddress(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.meta = objectsMetadata()
	replies := r.send(t, PtyMetadata, `{"id":"conn1","metadataSendID":"abc12"}`)
	data := decodeMeta(t, replies[0])["result"].(map[string]any)["data"].(map[string]any)
	hosts := data["hosts_info"].([]any)
	if len(hosts) != 4 {
		t.Fatalf("hosts = %v", hosts)
	}
	var got []string
	for _, h := range hosts {
		m := h.(map[string]any)
		got = append(got, m["datacenter"].(string)+"/"+m["rack"].(string)+"/"+m["address"].(string))
		if m["is_up"] != nil {
			t.Errorf("is_up = %v, the status is not known", m["is_up"])
		}
		if m["broadcast_rpc_address"] != m["address"] {
			t.Errorf("the page would add a line for %v", m)
		}
	}
	want := "dc1/r1/Node 1,dc1/r1/Node 2,dc1/r2/Node 1,dc2/r1/Node 1"
	if strings.Join(got, ",") != want {
		t.Errorf("hosts = %v, want %s", got, want)
	}
}

func TestPtyMetadata_ObjectsOfAClusterWithNoneAreEmptyLists(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.meta = shopMetadata()
	replies := r.send(t, PtyMetadata, `{"id":"conn1","metadataSendID":"abc12"}`)
	got := asJSON(t, replies[0].Payload)
	for _, want := range []string{`"hosts_info":[]`, `"roles":[]`, `"views":[]`, `"indexes":[]`, `"user_types":[]`, `"functions":[]`, `"aggregates":[]`} {
		if !strings.Contains(got, want) {
			t.Errorf("answer lacks %s: %s", want, got)
		}
	}
}

func TestPtyMetadata_NoCredentialOrAddressInTheAnswer(t *testing.T) {
	r := newCQLRig(t, storedSource())
	openMetaSession(t, r)
	r.cql.meta = objectsMetadata()
	replies := r.send(t, PtyMetadata, `{"id":"conn1","metadataSendID":"abc12"}`)
	got := asJSON(t, replies[0].Payload)
	for _, leak := range []string{cqlHost, cqlPass} {
		if strings.Contains(got, leak) {
			t.Errorf("the answer holds %q", leak)
		}
	}
}
