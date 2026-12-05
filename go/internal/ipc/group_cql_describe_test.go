package ipc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

func TestParseSchema(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		verb schemaVerb
		tgt  descTarget
		ks   string
		name string
		bad  bool
		na   string
	}{
		{"DESCRIBE CLUSTER", true, verbDescribe, descCluster, "", "", false, ""},
		{"desc cluster;", true, verbDescribe, descCluster, "", "", false, ""},
		{"DESCRIBE KEYSPACES ;", true, verbDescribe, descKeyspaces, "", "", false, ""},
		{"DESCRIBE KEYSPACE", true, verbDescribe, descKeyspace, "", "", false, ""},
		{"DESCRIBE KEYSPACE;", true, verbDescribe, descKeyspace, "", "", false, ""},
		{"DESCRIBE KEYSPACE Shop", true, verbDescribe, descKeyspace, "", "shop", false, ""},
		{`DESCRIBE KEYSPACE "Shop"`, true, verbDescribe, descKeyspace, "", "Shop", false, ""},
		{"DESCRIBE TABLE orders", true, verbDescribe, descTable, "", "orders", false, ""},
		{`describe table "Shop"."My_T"`, true, verbDescribe, descTable, "Shop", "My_T", false, ""},
		{"DESCRIBE TABLE shop.orders;", true, verbDescribe, descTable, "shop", "orders", false, ""},
		{"DESCRIBE TABLE", true, verbDescribe, descTable, "", "", true, ""},
		{"DESCRIBE TABLE a.", true, verbDescribe, descTable, "", "", true, ""},
		{"DESCRIBE TABLE a b", true, verbDescribe, descTable, "", "", true, ""},
		{"DESCRIBE TYPE t", true, verbDescribe, descType, "", "t", false, ""},
		{"DESCRIBE FUNCTION ks.f", true, verbDescribe, descFunction, "ks", "f", false, ""},
		{"DESCRIBE AGGREGATE a", true, verbDescribe, descAggregate, "", "a", false, ""},
		{"DESCRIBE INDEX i", true, verbDescribe, descIndex, "", "i", false, ""},
		{"DESCRIBE MATERIALIZED VIEWS", true, verbDescribe, descViews, "", "", false, ""},
		{"DESCRIBE MATERIALIZED VIEW v", true, verbDescribe, descView, "", "v", false, ""},
		{"DESCRIBE MATERIALIZED", true, verbDescribe, descView, "", "", true, ""},
		{"DESCRIBE TABLES", true, verbDescribe, descTables, "", "", false, ""},
		{"DESCRIBE SCHEMA", true, verbDescribe, descSchema, "", "", false, ""},
		{"DESCRIBE FULL SCHEMA", true, verbDescribe, 0, "", "", false, "DESCRIBE FULL"},
		{"DESCRIBE TABLES WITH INTERNALS", true, verbDescribe, descTables, "", "", false, "DESCRIBE WITH"},
		{"DESCRIBE orders", true, verbDescribe, descAny, "", "orders", false, ""},
		{"DESCRIBE shop.orders", true, verbDescribe, descAny, "shop", "orders", false, ""},
		{"DESCRIBE", true, verbDescribe, 0, "", "", true, ""},
		{"DESCRIBE 'x'", true, verbDescribe, 0, "", "", true, ""},
		{"DESCRIBE CLUSTER x", true, verbDescribe, descCluster, "", "", true, ""},
		{"DESCRIBE KEYSPACES; SELECT 1", true, verbDescribe, descKeyspaces, "", "", true, ""},
		{`DESCRIBE TABLE "unterminated`, true, verbDescribe, 0, "", "", true, ""},
		{"DESCRIBE TABLE " + strings.Repeat("a", 65), true, verbDescribe, descTable, "", "", true, ""},
		{"DESCRIBE TABLE \"a\x01b\"", true, verbDescribe, descTable, "", "", true, ""},
		{"-- note\nDESCRIBE CLUSTER", true, verbDescribe, descCluster, "", "", false, ""},
		{"/* x */ describe keyspaces", true, verbDescribe, descKeyspaces, "", "", false, ""},
		{"USE shop", true, verbUse, 0, "", "shop", false, ""},
		{`use "Shop";`, true, verbUse, 0, "", "Shop", false, ""},
		{"USE shop -- now", true, verbUse, 0, "", "shop", false, ""},
		{"USE", true, verbUse, 0, "", "", true, ""},
		{"USE a.b", true, verbUse, 0, "", "", true, ""},
		{"USE a b", true, verbUse, 0, "", "", true, ""},
		{"SELECT 'DESCRIBE KEYSPACES' FROM t", false, 0, 0, "", "", false, ""},
		{"SELECT * FROM t; -- DESCRIBE CLUSTER", false, 0, 0, "", "", false, ""},
		{"INSERT INTO t (a) VALUES ('USE x')", false, 0, 0, "", "", false, ""},
		{"-- DESCRIBE KEYSPACES\nSELECT 1", false, 0, 0, "", "", false, ""},
		{"TRACING ON", false, 0, 0, "", "", false, ""},
		{"DESCRIBED", false, 0, 0, "", "", false, ""},
		{"", false, 0, 0, "", "", false, ""},
	}
	for _, c := range cases {
		got, ok := parseSchema(c.in)
		if ok != c.ok {
			t.Errorf("%q: ok=%v", c.in, ok)
			continue
		}
		if !ok {
			continue
		}
		if got.verb != c.verb || got.bad != c.bad || got.unavailable != c.na {
			t.Errorf("%q: %+v", c.in, got)
			continue
		}
		if c.bad || c.na != "" {
			continue
		}
		if (c.verb == verbDescribe && got.target != c.tgt) || got.keyspace != c.ks || got.name != c.name {
			t.Errorf("%q: %+v", c.in, got)
		}
	}
}

func TestLexCQL_StopsAtTheLimitAndAtBrokenQuotes(t *testing.T) {
	toks, more, _ := lexCQL(strings.Repeat("a ", 100), 5)
	if len(toks) != 5 || !more {
		t.Fatalf("%d tokens, more=%v", len(toks), more)
	}
	if _, _, bad := lexCQL("'abc", 5); !bad {
		t.Fatal("an open string is not bad")
	}
	if _, _, bad := lexCQL("/* abc", 5); !bad {
		t.Fatal("an open comment is not bad")
	}
	toks, _, _ = lexCQL(`"a""b" 'it''s'`, 5)
	if len(toks) != 2 || toks[0].text != `a"b` || toks[1].text != "it's" {
		t.Fatalf("%+v", toks)
	}
}

func TestColumnize(t *testing.T) {
	if got := columnize([]string{"a", "b"}); got != "a  b" {
		t.Fatalf("%q", got)
	}
	long := strings.Repeat("x", 30)
	if got := columnize([]string{long, long, long, long}); got != long+"  "+long+"\n"+long+"  "+long {
		t.Fatalf("%q", got)
	}
	if columnize(nil) != "" {
		t.Fatal("empty list")
	}
}

func schemaRig(t *testing.T) *cqlRig {
	t.Helper()
	r := newCQLRig(t, storedSource())
	r.cql.keyspaces = []cqlai.KeyspaceInfo{{Name: "system"}, {Name: "shop"}, {Name: "Mixed"}}
	r.cql.tables = map[string][]cqlai.TableSummary{
		"shop": {{Name: "orders"}, {Name: "customers"}}, "system": {{Name: "local"}},
	}
	r.cql.objects = map[string]map[string][]string{
		"shop": {"types": {"address"}, "indexes": {"orders_idx"}, "views": {"by_day"}, "functions": {"f1"}, "aggregates": {"agg"}},
	}
	r.cql.ddl = "CREATE TABLE shop.orders (id int PRIMARY KEY);\n"
	r.cql.execRes = cqlai.ExecuteResult{
		Columns: []cqlai.Column{{Name: "cluster_name"}, {Name: "partitioner"}},
		Rows:    [][]any{{"Shop Cluster", "org.apache.cassandra.dht.Murmur3Partitioner"}},
	}
	openSession(t, r)
	return r
}

// commandOnReply is the payload of the first reply to a command.
func commandOnReply(t *testing.T, r *cqlRig, stmt string) any {
	t.Helper()
	return commandOn(t, r, stmt)[0].Payload
}

// describeOnce runs a statement and returns its output with the message of
// its data lifted next to the other fields.
func describeOnce(t *testing.T, r *cqlRig, stmt string) map[string]any {
	t.Helper()
	var reply struct {
		Output map[string]any `json:"output"`
	}
	if err := json.Unmarshal([]byte(asJSON(t, commandOnReply(t, r, stmt))), &reply); err != nil {
		t.Fatal(err)
	}
	if data, ok := reply.Output["data"].(map[string]any); ok {
		reply.Output["message"] = data["message"]
	}
	return reply.Output
}

func TestDescribe_Answers(t *testing.T) {
	cases := []struct {
		stmt, want string
		kind, ks   string // the DDL asked for, when it is
	}{
		{"DESCRIBE CLUSTER", "Cluster: Shop Cluster\nPartitioner: Murmur3Partitioner", "", ""},
		{"describe keyspaces;", "Mixed   shop    system", "", ""},
		{"DESCRIBE KEYSPACE shop", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "keyspace", "shop"},
		{`DESCRIBE KEYSPACE "Mixed"`, "CREATE TABLE shop.orders (id int PRIMARY KEY);", "keyspace", "Mixed"},
		{"DESCRIBE SCHEMA", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "cluster", ""},
		{"DESC TABLE shop.orders", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "tables", "shop"},
		{"DESCRIBE TYPE shop.address", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "types", "shop"},
		{"DESCRIBE INDEX shop.orders_idx", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "indexes", "shop"},
		{"DESCRIBE MATERIALIZED VIEW shop.by_day", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "views", "shop"},
		{"DESCRIBE FUNCTION shop.f1", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "functions", "shop"},
		{"DESCRIBE AGGREGATE shop.agg", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "aggregates", "shop"},
		{"DESCRIBE shop", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "keyspace", "shop"},
		{"DESCRIBE shop.orders", "CREATE TABLE shop.orders (id int PRIMARY KEY);", "tables", "shop"},
		{"DESCRIBE TABLES", "Keyspace Mixed\n--------------\n<empty>\n\nKeyspace shop", "", ""},
	}
	for _, c := range cases {
		r := schemaRig(t)
		out := describeOnce(t, r, c.stmt)
		msg := out["message"].(string)
		if !strings.HasPrefix(msg, c.want) {
			t.Errorf("%q: %q", c.stmt, msg)
		}
		if c.kind != "" {
			if len(r.cql.ddls) != 1 || r.cql.ddls[0][1] != c.kind || r.cql.ddls[0][2] != c.ks {
				t.Errorf("%q: ddls %v", c.stmt, r.cql.ddls)
			}
		}
		for _, e := range r.cql.execs {
			if e.Statement != clusterQuery {
				t.Errorf("%q reached the cluster as CQL: %q", c.stmt, e.Statement)
			}
		}
	}
}

func TestDescribe_ListsOfAKeyspaceWhenOneIsCurrent(t *testing.T) {
	r := schemaRig(t)
	if out := describeOnce(t, r, "USE shop"); out["success"] != true {
		t.Fatalf("%v", out)
	}
	for stmt, want := range map[string]string{
		"DESCRIBE TABLES":             "customers  orders",
		"DESCRIBE TYPES":              "address",
		"DESCRIBE INDEXES":            "orders_idx",
		"DESCRIBE MATERIALIZED VIEWS": "by_day",
		"DESCRIBE FUNCTIONS":          "f1",
		"DESCRIBE AGGREGATES":         "agg",
	} {
		if got := describeOnce(t, r, stmt)["message"]; got != want {
			t.Errorf("%q: %q", stmt, got)
		}
	}
	out := describeOnce(t, r, "DESCRIBE TABLE orders")
	if out["success"] != true || r.cql.ddls[len(r.cql.ddls)-1] != [4]string{"sess-b", "tables", "shop", "orders"} {
		t.Fatalf("%v %v", out, r.cql.ddls)
	}
	describeOnce(t, r, "DESCRIBE KEYSPACE")
	if last := r.cql.ddls[len(r.cql.ddls)-1]; last[1] != "keyspace" || last[2] != "shop" {
		t.Fatalf("%v", last)
	}
}

func TestDescribe_NotFoundAndNoKeyspace(t *testing.T) {
	cases := map[string]string{
		"DESCRIBE KEYSPACE nope":      "'nope' not found in keyspaces",
		"DESCRIBE TABLE nope.t":       "'nope' not found in keyspaces",
		"DESCRIBE TABLE shop.missing": "'missing' not found in keyspace 'shop'",
		"DESCRIBE TYPE shop.missing":  "'missing' not found in keyspace 'shop'",
		"DESCRIBE KEYSPACE":           "No keyspace specified and no current keyspace",
		"DESCRIBE TABLE orders":       "No keyspace specified and no current keyspace",
		"DESCRIBE nothing":            "'nothing' not found in keyspaces",
		"DESCRIBE shop.nothing":       "'nothing' not found in keyspace 'shop'",
		`DESCRIBE KEYSPACE "a b"`:     "'a b' not found in keyspaces",
		"USE nope":                    "Keyspace 'nope' does not exist",
	}
	for stmt, want := range cases {
		r := schemaRig(t)
		out := describeOnce(t, r, stmt)
		if out["error"] != want || out["success"] == true || out["code"] != float64(invalidCode) {
			t.Errorf("%q: %v", stmt, out)
		}
		if len(r.cql.ddls) != 0 || len(r.cql.uses) != 0 {
			t.Errorf("%q asked for %v %v", stmt, r.cql.ddls, r.cql.uses)
		}
	}
}

func TestDescribe_RefusedAndImproper(t *testing.T) {
	r := schemaRig(t)
	for stmt, want := range map[string]string{
		"DESCRIBE FULL SCHEMA":                      "DESCRIBE FULL is not available in this build [unsupported]",
		"DESCRIBE TABLE shop.orders WITH INTERNALS": "DESCRIBE WITH is not available in this build [unsupported]",
		"DESCRIBE TRIGGER x":                        "DESCRIBE TRIGGER is not available in this build [unsupported]",
	} {
		out := describeOnce(t, r, stmt)
		if out["error"] != want || out["success"] == true {
			t.Errorf("%q: %v", stmt, out)
		}
	}
	for _, stmt := range []string{"DESCRIBE", "DESCRIBE TABLE", "DESCRIBE CLUSTER now", "DESCRIBE TABLE " + strings.Repeat("a", 200), `DESCRIBE "open`} {
		out := describeOnce(t, r, stmt)
		if out["message"] != "Improper DESCRIBE command." || out["success"] != true {
			t.Errorf("%q: %v", stmt, out)
		}
	}
	if out := describeOnce(t, r, "USE"); out["message"] != "Improper USE command." {
		t.Errorf("%v", out)
	}
	if len(r.cql.execs) != 0 || len(r.cql.ddls) != 0 {
		t.Fatal("a refused statement reached the service")
	}
}

func TestDescribe_ErrorsAreSanitized(t *testing.T) {
	r := schemaRig(t)
	r.cql.listErr = errors2("connection to 10.9.8.7 failed for cass-user-77")
	got := asJSON(t, commandOnReply(t, r, "DESCRIBE KEYSPACES"))
	for _, leak := range []string{"10.9.8.7", "cass-user-77"} {
		if strings.Contains(got, leak) {
			t.Fatalf("%s repeats %q", got, leak)
		}
	}
	r.cql.listErr = nil
	r.cql.ddlErr = errors2("host db-secret.internal.example refused " + cqlPass)
	got = asJSON(t, commandOnReply(t, r, "DESCRIBE SCHEMA"))
	if strings.Contains(got, "db-secret") || strings.Contains(got, cqlPass) || !strings.Contains(got, `"error"`) {
		t.Fatal(got)
	}
}

func TestDescribe_OutputIsBounded(t *testing.T) {
	r := schemaRig(t)
	r.cql.ddl = strings.Repeat("x", 3<<20)
	out := describeOnce(t, r, "DESCRIBE SCHEMA")
	if msg := out["message"].(string); len(msg) > maxDescribeBytes+64 || !strings.HasSuffix(msg, "-- output cut off") {
		t.Fatalf("%d bytes", len(msg))
	}
}

func TestUse_SwitchesTheSessionAndRemembersIt(t *testing.T) {
	r := schemaRig(t)
	for _, stmt := range []string{"USE shop;", `use "Mixed" -- later`} {
		out := describeOnce(t, r, stmt)
		if out["success"] != true || out["identifier"] != "USE" {
			t.Fatalf("%q: %v", stmt, out)
		}
	}
	if len(r.cql.uses) != 2 || r.cql.uses[0] != "shop" || r.cql.uses[1] != "Mixed" {
		t.Fatalf("uses %v", r.cql.uses)
	}
	if len(r.cql.execs) != 0 {
		t.Fatal("USE reached the cluster as CQL")
	}
	s, _ := r.h.session(Call{Window: WindowMain}, "conn1")
	if s.keyspace != "Mixed" {
		t.Fatalf("keyspace %q", s.keyspace)
	}
}

func TestUse_AFailedSwitchKeepsTheKeyspace(t *testing.T) {
	r := schemaRig(t)
	describeOnce(t, r, "USE shop")
	r.cql.useErr = cqlai.ErrConnect
	out := describeOnce(t, r, "USE system")
	if out["success"] == true || out["error"] == nil {
		t.Fatalf("%v", out)
	}
	if s, _ := r.h.session(Call{Window: WindowMain}, "conn1"); s.keyspace != "shop" {
		t.Fatalf("keyspace %q", s.keyspace)
	}
}

func TestSelectWithTrailingSemicolonOrCommentGoesToTheClusterAsItIs(t *testing.T) {
	r := schemaRig(t)
	for _, stmt := range []string{
		"SELECT * FROM shop.orders;",
		"SELECT * FROM shop.orders -- all rows",
		"SELECT * FROM shop.orders; -- all rows",
		"SELECT * FROM shop.orders /* all */ ;",
		"-- first\nSELECT * FROM shop.orders",
	} {
		before := len(r.cql.execs)
		commandOnReply(t, r, stmt)
		if len(r.cql.execs) != before+1 || r.cql.execs[before].Statement != stmt {
			t.Fatalf("%q: %+v", stmt, r.cql.execs)
		}
	}
}
