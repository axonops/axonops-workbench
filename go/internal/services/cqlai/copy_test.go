package cqlai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

type memGrants struct {
	mu    sync.Mutex
	files map[string]string // open grants
	saves map[string]*saveSlot
	reads int
}

type saveSlot struct {
	data    string
	written bool
	exists  bool
}

func newMemGrants() *memGrants {
	return &memGrants{files: map[string]string{}, saves: map[string]*saveSlot{}}
}

var tokenSeq int

func (g *memGrants) open(content string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	tokenSeq++
	tok := fmt.Sprintf("%064x", tokenSeq)
	g.files[tok] = content
	return tok
}

func (g *memGrants) save() (string, *saveSlot) {
	g.mu.Lock()
	defer g.mu.Unlock()
	tokenSeq++
	tok := fmt.Sprintf("%064x", tokenSeq)
	s := &saveSlot{}
	g.saves[tok] = s
	return tok, s
}

func (g *memGrants) OpenGrant(ctx context.Context, token string, limit int64) (io.ReadCloser, int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.files[token]
	delete(g.files, token)
	if !ok {
		return nil, 0, files.ErrGrant
	}
	if int64(len(c)) > limit {
		return nil, 0, files.ErrTooLarge
	}
	return io.NopCloser(strings.NewReader(c)), int64(len(c)), nil
}

func (g *memGrants) ReadGrantLimit(ctx context.Context, token string, limit int64) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.files[token]
	delete(g.files, token)
	if !ok {
		return nil, files.ErrGrant
	}
	if int64(len(c)) > limit {
		return nil, files.ErrTooLarge
	}
	return []byte(c), nil
}

func (g *memGrants) WriteGrantStream(ctx context.Context, token string, src io.Reader, limit int64) error {
	g.mu.Lock()
	s, ok := g.saves[token]
	delete(g.saves, token)
	g.mu.Unlock()
	if !ok {
		return files.ErrGrant
	}
	var b bytes.Buffer
	n, err := io.Copy(&b, io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return files.ErrTooLarge
	}
	s.data, s.written = b.String(), true
	return nil
}

var copyColumns = []ColumnInfo{
	{Name: "id", Type: "uuid", Kind: "partition_key"},
	{Name: "name", Type: "text", Kind: "regular"},
	{Name: "n", Type: "int", Kind: "regular"},
	{Name: "tags", Type: "frozen<list<text>>", Kind: "regular"},
	{Name: "attrs", Type: "map<text, int>", Kind: "regular"},
	{Name: "ts", Type: "timestamp", Kind: "regular"},
	{Name: "flag", Type: "boolean", Kind: "regular"},
	{Name: "b", Type: "blob", Kind: "regular"},
}

type copyEnv struct {
	t      *testing.T
	m      *Manager
	tr     *Transfer
	g      *memGrants
	id     string
	sess   *fakeSession
	rows   []map[string]any // what SELECT serves
	mu     sync.Mutex
	stmts  []string // what the session was sent
	reject func(stmt string) *StatementError
	cols   []ColumnInfo
	selErr *StatementError
	hook   func() // called before each query
}

var selectCols = regexp.MustCompile(`^SELECT (.*) FROM "([a-z_]+)"\."([a-z_]+)"(?: LIMIT ([0-9]+))?$`)

func newCopyEnv(t *testing.T, lim TransferLimits) *copyEnv {
	t.Helper()
	e := &copyEnv{t: t, g: newMemGrants(), cols: copyColumns}
	drv := &fakeDriver{}
	m := newTestManager(t, drv)
	id, sess := connect(t, m, drv)
	e.m, e.id, e.sess = m, id, sess
	sess.table = func(_ context.Context, ks, tb string) (TableDetail, error) {
		if tb != "items" {
			return TableDetail{}, ErrExecute
		}
		return TableDetail{Keyspace: ks, Name: tb, Columns: e.cols}, nil
	}
	sess.query = e.query
	e.tr = NewTransfer(m, e.g, lim)
	return e
}

func (e *copyEnv) query(ctx context.Context, req PageRequest) (Page, error) {
	e.mu.Lock()
	e.stmts = append(e.stmts, req.Statement)
	hook := e.hook
	e.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	if m := selectCols.FindStringSubmatch(req.Statement); m != nil {
		if e.selErr != nil {
			return Page{}, e.selErr
		}
		var names []string
		for _, c := range strings.Split(m[1], ", ") {
			names = append(names, strings.Trim(c, `"`))
		}
		types := map[string]string{}
		for _, c := range e.cols {
			types[c.Name] = c.Type
		}
		var cols []Column
		for _, n := range names {
			cols = append(cols, Column{Name: n, Type: types[n]})
		}
		start := 0
		if len(req.PageState) > 0 {
			start, _ = strconv.Atoi(string(req.PageState))
		}
		rows := e.rows
		if m[4] != "" {
			n, _ := strconv.Atoi(m[4])
			rows = rows[:min(n, len(rows))]
		}
		end := min(start+req.PageSize, len(rows))
		p := Page{Columns: cols}
		for _, r := range rows[start:end] {
			row := make([]any, len(names))
			for i, n := range names {
				row[i] = r[n]
			}
			p.Rows = append(p.Rows, row)
		}
		if end < len(rows) {
			p.PageState = []byte(strconv.Itoa(end))
		}
		return p, nil
	}
	if e.reject != nil {
		if se := e.reject(req.Statement); se != nil {
			return Page{}, se
		}
	}
	return Page{}, nil
}

func (e *copyEnv) sent() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.stmts...)
}

// inserts returns the INSERT statements sent, batches split.
func (e *copyEnv) inserts() []string {
	var out []string
	for _, s := range e.sent() {
		for _, part := range strings.Split(s, ";\n") {
			part = strings.TrimPrefix(part, "BEGIN UNLOGGED BATCH\n")
			part = strings.TrimSuffix(part, "\nAPPLY BATCH")
			part = strings.TrimSuffix(part, ";")
			if strings.HasPrefix(part, "INSERT INTO") {
				out = append(out, part)
			}
		}
	}
	return out
}

func (e *copyEnv) copyTo(stmt string) (CopyResult, string, error) {
	tok, slot := e.g.save()
	res, err := e.tr.Copy(context.Background(), e.id, CopyRequest{Statement: strings.ReplaceAll(stmt, "FILE", "'grant:"+tok+"'"), Keyspace: "shop"})
	return res, slot.data, err
}

func (e *copyEnv) copyFrom(stmt, content string) (CopyResult, error) {
	tok := e.g.open(content)
	return e.tr.Copy(context.Background(), e.id, CopyRequest{Statement: strings.ReplaceAll(stmt, "FILE", "'grant:"+tok+"'"), Keyspace: "shop"})
}

func msg(err error) string {
	if m := MessageOf(err); m != "" {
		return m
	}
	if err == nil {
		return ""
	}
	return "(" + err.Error() + ")"
}

const (
	u1 = "11111111-2222-3333-4444-555555555555"
	u2 = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

func sampleRows() []map[string]any {
	return []map[string]any{
		{"id": u1, "name": "plain", "n": int64(1), "tags": []any{"a", "b c"}, "attrs": map[string]any{"z": int64(1), "a": int64(2)},
			"ts": "2024-03-05T10:20:30.123Z", "flag": true, "b": "0xcafe"},
		{"id": u2, "name": "with,comma \"quote\"\nnewline", "n": nil, "tags": []any{}, "attrs": nil,
			"ts": nil, "flag": false, "b": nil},
		{"id": "33333333-2222-3333-4444-555555555555", "name": "it's; ok", "n": int64(-7), "tags": []any{"it's"}, "attrs": map[string]any{},
			"ts": "2024-03-05T10:20:30Z", "flag": nil, "b": "0x"},
	}
}

func TestCopyTo_WritesCSV(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.rows = sampleRows()
	res, data, err := e.copyTo("COPY items (id, name, n, tags, attrs, ts, flag, b) TO FILE WITH HEADER = true")
	if err != nil {
		t.Fatal(msg(err))
	}
	want := "id,name,n,tags,attrs,ts,flag,b\n" +
		u1 + ",plain,1,\"['a', 'b c']\",\"{'a': 2, 'z': 1}\",2024-03-05 10:20:30.123+0000,True,0xcafe\n" +
		u2 + ",\"with,comma \"\"quote\"\"\nnewline\",null,[],null,null,False,null\n" +
		"33333333-2222-3333-4444-555555555555,it's; ok,-7,['it''s'],{},2024-03-05 10:20:30.000+0000,null,0x\n"
	if data != want {
		t.Fatalf("file:\n%q\nwant:\n%q", data, want)
	}
	if res.Rows != 3 || res.Direction != "exported" || !strings.Contains(res.Message(), "3 rows exported to 1 files") {
		t.Fatalf("result %+v / %q", res, res.Message())
	}
}

func TestCopyTo_ColumnListOptionsAndPaging(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	for i := 0; i < 25; i++ {
		e.rows = append(e.rows, map[string]any{"id": u1, "name": "n" + strconv.Itoa(i), "n": int64(i)})
	}
	res, data, err := e.copyTo("COPY shop.items (name, n) TO FILE WITH DELIMITER = '|' AND NULLVAL = '' AND PAGESIZE = 10 AND MAXROWS = 12 AND CHUNKSIZE = 99")
	if err != nil {
		t.Fatal(msg(err))
	}
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	if len(lines) != 12 || lines[0] != "n0|0" || lines[11] != "n11|11" || res.Rows != 12 {
		t.Fatalf("%d lines, first %q last %q, rows %d", len(lines), lines[0], lines[len(lines)-1], res.Rows)
	}
	var pages int
	for _, s := range e.sent() {
		if strings.HasPrefix(s, "SELECT") {
			pages++
			if s != `SELECT "name", "n" FROM "shop"."items" LIMIT 12` {
				t.Fatalf("select: %s", s)
			}
		}
	}
	if pages != 2 {
		t.Fatalf("pages = %d", pages)
	}
}

func TestCopyTo_Stdout(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.rows = sampleRows()[:1]
	res, err := e.tr.Copy(context.Background(), e.id, CopyRequest{Statement: "COPY shop.items (id, name) TO STDOUT", Keyspace: ""})
	if err != nil {
		t.Fatal(msg(err))
	}
	if res.Output != u1+",plain\n" || !strings.HasPrefix(res.Message(), u1+",plain\n1 rows exported") {
		t.Fatalf("output %q / %q", res.Output, res.Message())
	}
	e2 := newCopyEnv(t, TransferLimits{MaxStdoutBytes: 100})
	for i := 0; i < 20; i++ {
		e2.rows = append(e2.rows, map[string]any{"id": u1, "name": strings.Repeat("x", 30)})
	}
	_, err = e2.tr.Copy(context.Background(), e2.id, CopyRequest{Statement: "COPY shop.items (id, name) TO STDOUT"})
	if !strings.Contains(msg(err), "too large for the terminal") {
		t.Fatalf("cap: %q", msg(err))
	}
}

func TestCopyTo_Refusals(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.rows = sampleRows()
	cases := map[string]string{
		"COPY items TO '/tmp/x.csv'":                               "COPY cannot name a file here",
		"COPY items TO 'grant:abc'":                                "COPY cannot name a file here",
		"COPY items FROM STDIN":                                    "COPY FROM STDIN is not available",
		"COPY items (id, nope) TO FILE":                            "the table has no column \"nope\"",
		"COPY missing TO FILE":                                     "could not be found",
		"COPY items TO FILE WITH DATETIMEFORMAT = 'x'":             "DATETIMEFORMAT is not supported",
		"COPY items TO FILE WITH HEADER = maybe":                   "value of HEADER is not valid",
		"COPY items TO FILE WITH DELIMITER = 'ab'":                 "value of DELIMITER is not valid",
		"COPY items TO FILE WITH HEADER = true AND HEADER = false": "given twice",
		"COPY items (id, id) TO FILE":                              "names a column twice",
		"COPY items TO FILE WITH PAGESIZE = 0":                     "value of PAGESIZE is not valid",
		"COPY items TO":                                            "not valid",
		"COPY items TO FILE extra":                                 "not valid",
		"COPY \"it;ems\" TO FILE":                                  "not one this build can use",
	}
	for stmt, want := range cases {
		tok, slot := e.g.save()
		_, err := e.tr.Copy(context.Background(), e.id, CopyRequest{Statement: strings.ReplaceAll(stmt, "FILE", "'grant:"+tok+"'"), Keyspace: "shop"})
		if err == nil || !strings.Contains(msg(err), want) {
			t.Errorf("%s: %q, want %q", stmt, msg(err), want)
		}
		if slot.written {
			t.Errorf("%s: wrote a file", stmt)
		}
		// A refusal before the file is used leaves the grant to use again.
		e.g.mu.Lock()
		_, kept := e.g.saves[tok]
		e.g.mu.Unlock()
		if !kept && !strings.Contains(stmt, "TO FILE extra") {
			t.Errorf("%s: grant used up by a refusal", stmt)
		}
	}
}

func TestCopyTo_RowCapIsAFailureNotATruncation(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{MaxRows: 5})
	for i := 0; i < 8; i++ {
		e.rows = append(e.rows, map[string]any{"id": u1})
	}
	_, data, err := e.copyTo("COPY items (id) TO FILE")
	if !strings.Contains(msg(err), "row limit of 5") || data != "" {
		t.Fatalf("err %q, data %q", msg(err), data)
	}
	e = newCopyEnv(t, TransferLimits{MaxRows: 8})
	e.rows = []map[string]any{{"id": u1}, {"id": u2}}
	if res, _, err := e.copyTo("COPY items (id) TO FILE"); err != nil || res.Rows != 2 {
		t.Fatalf("under the cap: %v", msg(err))
	}
}

func TestCopyTo_FileSizeCap(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{MaxFileBytes: 100})
	for i := 0; i < 20; i++ {
		e.rows = append(e.rows, map[string]any{"id": u1})
	}
	_, data, err := e.copyTo("COPY items (id) TO FILE")
	if !strings.Contains(msg(err), "size limit") || data != "" {
		t.Fatalf("err %q data %q", msg(err), data)
	}
}

func TestCopyTo_ServerRefusalAndGrantUsedOnce(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.selErr = &StatementError{Code: 8704, Message: "secret-host-detail"}
	_, data, err := e.copyTo("COPY items (id) TO FILE")
	if m := msg(err); !strings.Contains(m, "[8704]") || strings.Contains(m, "secret") || data != "" {
		t.Fatalf("err %q", m)
	}
}

func TestCopyTo_CancelMidRunWritesNothing(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	for i := 0; i < 50; i++ {
		e.rows = append(e.rows, map[string]any{"id": u1})
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	e.hook = func() {
		if calls++; calls == 3 {
			cancel()
		}
	}
	tok, slot := e.g.save()
	res, err := e.tr.Copy(ctx, e.id, CopyRequest{Statement: "COPY items (id) TO 'grant:" + tok + "' WITH PAGESIZE = 5", Keyspace: "shop"})
	if err != nil || !res.Cancelled || slot.written {
		t.Fatalf("err %v cancelled %v written %v", err, res.Cancelled, slot.written)
	}
	if !strings.Contains(res.Message(), "no file was written") {
		t.Fatalf("message %q", res.Message())
	}
}

func TestCopyTo_ProgressLines(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{ReportEvery: time.Nanosecond})
	for i := 0; i < 30; i++ {
		e.rows = append(e.rows, map[string]any{"id": u1})
	}
	var lines []string
	tok, _ := e.g.save()
	_, err := e.tr.Copy(context.Background(), e.id, CopyRequest{Statement: "COPY items (id) TO 'grant:" + tok + "' WITH PAGESIZE = 10", Keyspace: "shop",
		Progress: func(l string) { lines = append(lines, l) }})
	if err != nil {
		t.Fatal(msg(err))
	}
	if len(lines) < 3 || !strings.HasPrefix(lines[0], "Processed: 10 rows; Rate:") || !strings.HasPrefix(lines[len(lines)-1], "Processed: 30 rows;") {
		t.Fatalf("lines %q", lines)
	}
}

func TestCopyFrom_ImportsRowsByType(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	csv := "id,name,n,tags,attrs,ts,flag,b\n" +
		u1 + ",plain,1,\"['a', 'b c']\",\"{'a': 2, 'z': 1}\",2024-03-05 10:20:30.123+0000,True,0xcafe\n" +
		u2 + ",\"with,comma \"\"quote\"\"\nnewline\",null,[],null,null,False,null\n" +
		"33333333-2222-3333-4444-555555555555,\"it's; ok\",-7,\"['it''s']\",{},1700000000000,null,0x\n"
	res, err := e.copyFrom("COPY items (id, name, n, tags, attrs, ts, flag, b) FROM FILE WITH HEADER = true AND MAXBATCHSIZE = 1", csv)
	if err != nil {
		t.Fatal(msg(err))
	}
	if res.Rows != 3 || res.Failed != 0 || res.Skipped != 0 {
		t.Fatalf("result %+v", res)
	}
	ins := e.inserts()
	want := []string{
		`INSERT INTO "shop"."items" ("id", "name", "n", "tags", "attrs", "ts", "flag", "b") VALUES (` + u1 + `, 'plain', 1, ['a', 'b c'], {'a': 2, 'z': 1}, '2024-03-05 10:20:30.123+0000', true, 0xcafe)`,
		`INSERT INTO "shop"."items" ("id", "name", "tags", "flag") VALUES (` + u2 + `, 'with,comma "quote"` + "\nnewline" + `', [], false)`,
		`INSERT INTO "shop"."items" ("id", "name", "n", "tags", "attrs", "ts", "b") VALUES (33333333-2222-3333-4444-555555555555, 'it''s; ok', -7, ['it''s'], {}, 1700000000000, 0x)`,
	}
	if len(ins) != 3 {
		t.Fatalf("inserts: %q", ins)
	}
	for i := range want {
		if ins[i] != want[i] {
			t.Errorf("insert %d:\n%s\nwant:\n%s", i, ins[i], want[i])
		}
	}
	if !strings.Contains(res.Message(), "3 rows imported from 1 files") {
		t.Fatal(res.Message())
	}
}

func TestCopyFrom_BatchesAndTTL(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	var b strings.Builder
	for i := 0; i < 45; i++ {
		fmt.Fprintf(&b, "%s,n%d\n", u1, i)
	}
	res, err := e.copyFrom("COPY items (id, name) FROM FILE WITH MAXBATCHSIZE = 20 AND TTL = 60", b.String())
	if err != nil || res.Rows != 45 {
		t.Fatalf("%v %+v", msg(err), res)
	}
	var sizes []int
	for _, s := range e.sent() {
		if strings.HasPrefix(s, "BEGIN UNLOGGED BATCH") {
			sizes = append(sizes, strings.Count(s, "INSERT INTO"))
			if !strings.HasSuffix(s, "\nAPPLY BATCH") || !strings.Contains(s, "USING TTL 60;") {
				t.Fatalf("batch: %s", s)
			}
		}
	}
	if fmt.Sprint(sizes) != "[20 20 5]" {
		t.Fatalf("batch sizes %v", sizes)
	}
}

func TestCopyFrom_SkipRowsMaxRowsHeader(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	var b strings.Builder
	b.WriteString("id,name\n")
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, "%s,n%d\n", u1, i)
	}
	res, err := e.copyFrom("COPY items (id, name) FROM FILE WITH HEADER = true AND SKIPROWS = 2 AND MAXROWS = 3 AND MAXBATCHSIZE = 1", b.String())
	if err != nil || res.Rows != 3 {
		t.Fatalf("%v %+v", msg(err), res)
	}
	ins := e.inserts()
	if len(ins) != 3 || !strings.Contains(ins[0], "'n2'") || !strings.Contains(ins[2], "'n4'") {
		t.Fatalf("%q", ins)
	}
}

func TestCopyFrom_BadRowsAreCountedAndTheRestGoOn(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	csv := u1 + ",ok,1\n" +
		"not-a-uuid,x,2\n" + // bad uuid
		u1 + ",x,notanumber\n" + // bad int
		u1 + ",x\n" + // too few fields
		u1 + ",x,3,extra\n" + // too many
		",x,5\n" + // null key
		u2 + ",last,9\n" +
		u1 + ",\"unterminated,4\n" // an open quote reads on to the end of the file
	res, err := e.copyFrom("COPY items (id, name, n) FROM FILE WITH MAXBATCHSIZE = 1", csv)
	if err != nil {
		t.Fatal(msg(err))
	}
	if res.Rows != 2 || res.Skipped != 6 {
		t.Fatalf("rows %d skipped %d: %v", res.Rows, res.Skipped, res.Errors)
	}
	if len(e.inserts()) != 2 {
		t.Fatalf("inserts %q", e.inserts())
	}
	m := res.Message()
	if !strings.Contains(m, "line 2") || strings.Contains(m, "not-a-uuid") || strings.Contains(m, "notanumber") {
		t.Fatalf("message %q", m)
	}
}

func TestCopyFrom_Refusals(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	cases := map[string]string{
		"COPY items (name, n) FROM FILE":     "must include every column of the primary key",
		"COPY items (id, tags2) FROM FILE":   "no column",
		"COPY items FROM '/etc/passwd'":      "COPY cannot name a file here",
		"COPY items FROM STDIN":              "STDIN",
		"COPY items FROM FILE WITH TTL = -1": "value of TTL is not valid",
	}
	for stmt, want := range cases {
		tok := e.g.open("x\n")
		_, err := e.tr.Copy(context.Background(), e.id, CopyRequest{Statement: strings.ReplaceAll(stmt, "FILE", "'grant:"+tok+"'"), Keyspace: "shop"})
		if err == nil || !strings.Contains(msg(err), want) {
			t.Errorf("%s: %q want %q", stmt, msg(err), want)
		}
		e.g.mu.Lock()
		_, kept := e.g.files[tok]
		e.g.mu.Unlock()
		if !kept {
			t.Errorf("%s: grant used up by a refusal", stmt)
		}
	}
	if len(e.inserts()) != 0 {
		t.Fatal("something was inserted")
	}
	// A table with a counter column, or a type COPY cannot read.
	e.cols = append(append([]ColumnInfo(nil), copyColumns...), ColumnInfo{Name: "hits", Type: "counter"})
	if _, err := e.copyFrom("COPY items (id) FROM FILE", ""); !strings.Contains(msg(err), "counter") {
		t.Fatalf("counter: %q", msg(err))
	}
	e.cols = append(append([]ColumnInfo(nil), copyColumns...), ColumnInfo{Name: "addr", Type: "address_udt"})
	if _, err := e.copyFrom("COPY items FROM FILE", ""); !strings.Contains(msg(err), `column "addr" has a type`) {
		t.Fatalf("udt: %q", msg(err))
	}
	if _, err := e.copyFrom("COPY items (id, name) FROM FILE", u1+",x\n"); err != nil {
		t.Fatalf("a table with an unsupported column but a list without it: %v", msg(err))
	}
}

func TestCopyFrom_EmptyFileAndHeaderOnly(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	for _, content := range []string{"", "\n\n", "id,name\n"} {
		res, err := e.copyFrom("COPY items (id, name) FROM FILE WITH HEADER = true", content)
		if err != nil || res.Rows != 0 {
			t.Fatalf("%q: %v %+v", content, msg(err), res)
		}
	}
	if len(e.sent()) != 0 {
		t.Fatalf("sent %q", e.sent())
	}
}

func TestCopyFrom_HugeFieldAndRecordCap(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{MaxRecordBytes: 1000})
	_, err := e.copyFrom("COPY items (id, name) FROM FILE", u1+","+strings.Repeat("x", 5000)+"\n")
	if !strings.Contains(msg(err), "longer than 1000 bytes") {
		t.Fatalf("%q", msg(err))
	}
	// An unterminated quote does not read the whole file.
	_, err = e.copyFrom("COPY items (id, name) FROM FILE", u1+",\""+strings.Repeat("x\n", 5000))
	if !strings.Contains(msg(err), "longer than 1000 bytes") {
		t.Fatalf("open quote: %q", msg(err))
	}
	if len(e.inserts()) != 0 {
		t.Fatal("inserted")
	}
}

func TestCopyFrom_FileSizeAndRowCaps(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{MaxFileBytes: 50})
	_, err := e.copyFrom("COPY items (id, name) FROM FILE", strings.Repeat(u1+",x\n", 5))
	if !strings.Contains(msg(err), "size limit") {
		t.Fatalf("%q", msg(err))
	}
	e = newCopyEnv(t, TransferLimits{MaxRows: 3})
	_, err = e.copyFrom("COPY items (id, name) FROM FILE WITH MAXBATCHSIZE = 1", strings.Repeat(u1+",x\n", 5))
	if !strings.Contains(msg(err), "row limit of 3") {
		t.Fatalf("%q", msg(err))
	}
}

func TestCopyFrom_ServerRefusesInserts(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.reject = func(s string) *StatementError {
		if strings.Contains(s, "'bad'") {
			return &StatementError{Code: 8704, Message: "Invalid secret-detail 'bad'"}
		}
		return nil
	}
	res, err := e.copyFrom("COPY items (id, name) FROM FILE WITH MAXBATCHSIZE = 1", u1+",ok\n"+u1+",bad\n"+u1+",ok2\n")
	if err != nil || res.Rows != 2 || res.Failed != 1 {
		t.Fatalf("%v %+v", msg(err), res)
	}
	if m := res.Message(); !strings.Contains(m, "[8704]") || strings.Contains(m, "secret") || strings.Contains(m, "bad") {
		t.Fatalf("message %q", m)
	}
	e = newCopyEnv(t, TransferLimits{})
	e.reject = func(string) *StatementError { return &StatementError{Code: 1, Message: "x"} }
	_, err = e.copyFrom("COPY items (id, name) FROM FILE WITH MAXBATCHSIZE = 1 AND MAXINSERTERRORS = 2", strings.Repeat(u1+",x\n", 6))
	if !strings.Contains(msg(err), "too many rows were refused") {
		t.Fatalf("%q", msg(err))
	}
}

func TestCopyFrom_CancelMidRun(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	e.hook = func() {
		if n++; n == 4 {
			cancel()
		}
	}
	tok := e.g.open(strings.Repeat(u1+",x\n", 50))
	res, err := e.tr.Copy(ctx, e.id, CopyRequest{Statement: "COPY items (id, name) FROM 'grant:" + tok + "' WITH MAXBATCHSIZE = 1", Keyspace: "shop"})
	if err != nil || !res.Cancelled || res.Rows < 2 || res.Rows > 5 {
		t.Fatalf("err %v %+v", err, res)
	}
	if !strings.Contains(res.Message(), "COPY stopped after") {
		t.Fatalf("%q", res.Message())
	}
}

func TestCopyFrom_CustomQuoteDelimiterEscape(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	csv := u1 + ";|a;b|\n" + u2 + ";|say \\|hi\\| ||there|||\n"
	res, err := e.copyFrom("COPY items (id, name) FROM FILE WITH DELIMITER = ';' AND QUOTE = '|' AND ESCAPE = '\\' AND MAXBATCHSIZE = 1", csv)
	if err != nil || res.Rows != 2 {
		t.Fatalf("%v %+v", msg(err), res)
	}
	ins := e.inserts()
	if !strings.Contains(ins[0], "'a;b'") || !strings.Contains(ins[1], "'say |hi| |there|'") {
		t.Fatalf("%q", ins)
	}
}

func TestCopy_RoundTripThroughTheFakeTable(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.rows = sampleRows()
	_, data, err := e.copyTo("COPY items TO FILE WITH HEADER = true")
	if err != nil {
		t.Fatal(msg(err))
	}
	res, err := e.copyFrom("COPY items FROM FILE WITH HEADER = true AND MAXBATCHSIZE = 1", data)
	if err != nil || res.Rows != 3 || res.Skipped != 0 {
		t.Fatalf("%v %+v", msg(err), res)
	}
}

func TestCopy_NoSession(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	_, err := e.tr.Copy(context.Background(), "nope", CopyRequest{Statement: "COPY shop.items TO STDOUT"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

func TestReadSource(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{MaxSourceBytes: 200, Split: SplitLimits{MaxStatements: 3, MaxStatementBytes: 60}})
	tok := e.g.open("\ufeffSELECT 1;\n-- c\nSELECT 2;")
	st, err := e.tr.ReadSource(context.Background(), tok)
	if err != nil || len(st) != 2 || st[1].Text != "SELECT 2" {
		t.Fatalf("%v %+v", msg(err), st)
	}
	if _, err := e.tr.ReadSource(context.Background(), tok); !errors.Is(err, ErrGrant) {
		t.Fatalf("second use: %v", err)
	}
	for content, want := range map[string]string{
		strings.Repeat("SELECT 1;", 30):            "size limit",
		"SELECT 1;SELECT 1;SELECT 1;SELECT 1;":     "more than 3 statements",
		"SELECT '" + strings.Repeat("x", 80) + "'": "longer than 60 bytes",
		"SELECT '\xff';":                           "not UTF-8",
		"SELECT '\x00';":                           "not UTF-8",
	} {
		if _, err := e.tr.ReadSource(context.Background(), e.g.open(content)); !strings.Contains(msg(err), want) {
			t.Errorf("%.20q: %q, want %q", content, msg(err), want)
		}
	}
	if tok, ok := GrantRef("grant:" + strings.Repeat("ab", 32)); !ok || tok != strings.Repeat("ab", 32) {
		t.Fatal("GrantRef")
	}
	for _, s := range []string{"/etc/passwd", "grant:abc", "grant:" + strings.Repeat("AB", 32), "GRANT:" + strings.Repeat("ab", 32), " grant:" + strings.Repeat("ab", 32)} {
		if _, ok := GrantRef(s); ok {
			t.Errorf("GrantRef(%q) accepted", s)
		}
	}
}

func TestCopyFrom_RowTooLargeForOneStatementIsSkipped(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	csv := u1 + ",ok\n" +
		u1 + "," + strings.Repeat("x", 300<<10) + "\n" + // under the record cap, over the statement cap
		u1 + ",a\x00b\n" + // a NUL cannot be sent
		u2 + ",last\n"
	res, err := e.copyFrom("COPY shop.items (id, name) FROM FILE WITH MAXBATCHSIZE = 1", csv)
	if err != nil {
		t.Fatal(msg(err))
	}
	if res.Rows != 2 || res.Skipped != 2 {
		t.Fatalf("rows %d skipped %d: %v", res.Rows, res.Skipped, res.Errors)
	}
	if m := res.Message(); !strings.Contains(m, "line 2: the row is too large") || !strings.Contains(m, `line 3: a value of column "name"`) {
		t.Fatalf("message %q", m)
	}
}

func TestCopy_ColumnsWithoutAListAreInTheOrderOfCqlsh(t *testing.T) {
	e := newCopyEnv(t, TransferLimits{})
	e.cols = []ColumnInfo{
		{Name: "zeta", Type: "text", Kind: "regular"},
		{Name: "ck2", Type: "int", Kind: "clustering", Position: 1},
		{Name: "alpha", Type: "text", Kind: "static"},
		{Name: "pk2", Type: "int", Kind: "partition_key", Position: 1},
		{Name: "ck1", Type: "int", Kind: "clustering", Position: 0},
		{Name: "pk1", Type: "int", Kind: "partition_key", Position: 0},
	}
	_, data, err := e.copyTo("COPY shop.items TO FILE WITH HEADER = true")
	if err != nil {
		t.Fatal(msg(err))
	}
	if want := "pk1,pk2,ck1,ck2,alpha,zeta\n"; data != want {
		t.Fatalf("header %q, want %q", data, want)
	}
}
