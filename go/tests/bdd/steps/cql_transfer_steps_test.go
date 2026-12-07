//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// recordingPushes keeps what the ipc layer pushes to a window while a COPY or
// a file run goes on in the background.
type recordingPushes struct {
	mu   sync.Mutex
	list []recordedPush
}

type recordedPush struct {
	window, channel string
	payload         any
}

// recordingHost is a host that is quiet except that it records the pushes.
type recordingHost struct {
	quietHost
	p *recordingPushes
}

func (h *recordingHost) Push(window, channel string, payload any) error {
	h.p.mu.Lock()
	defer h.p.mu.Unlock()
	h.p.list = append(h.p.list, recordedPush{window, channel, payload})
	return nil
}

func (p *recordingPushes) on(channel string) []any {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []any
	for _, r := range p.list {
		if r.channel != channel {
			continue
		}
		b, _ := json.Marshal(r.payload)
		var v any
		_ = json.Unmarshal(b, &v)
		out = append(out, v)
	}
	return out
}

type xferState struct {
	limits cqlai.TransferLimits
	dlg    scriptedPick
	files  *files.Manager
	tr     *cqlai.Transfer
	id     string
	token  string
	save   bool // the grant of the last dialog is a save grant

	table    string
	cols     []cqlai.ColumnInfo
	rows     []map[string]any
	selected []string // the SELECTs the cluster answered

	res cqlai.CopyResult
	err error
	ran bool

	stmts    []cqlai.Statement
	splitErr error

	stopAfter int
	cancel    context.CancelFunc
	queries   int
}

func (w *world) outsideDir() (string, error) {
	if w.dir == "" {
		return "", errors.New("an empty workbench folder is needed first")
	}
	d := filepath.Join(w.dir, "outside")
	return d, os.MkdirAll(d, 0o700)
}

func parseCell(typ, v string) any {
	if v == "<null>" {
		return nil
	}
	switch {
	case typ == "int" || typ == "bigint" || typ == "smallint" || typ == "tinyint":
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	case typ == "boolean":
		return v == "true"
	case strings.HasPrefix(typ, "list<") || strings.HasPrefix(typ, "set<") || strings.HasPrefix(typ, "frozen<list") || strings.HasPrefix(typ, "frozen<set"):
		if v == "" {
			return []any{}
		}
		var out []any
		for _, e := range strings.Split(v, "|") {
			out = append(out, e)
		}
		return out
	case strings.HasPrefix(typ, "map<"):
		out := map[string]any{}
		if v == "" {
			return out
		}
		for _, e := range strings.Split(v, ";") {
			k, val, _ := strings.Cut(e, "=")
			n, err := strconv.ParseInt(val, 10, 64)
			if err == nil {
				out[k] = n
			} else {
				out[k] = val
			}
		}
		return out
	}
	return strings.ReplaceAll(v, `\n`, "\n")
}

func (w *world) copyClusterWithTable(name string, t *godog.Table) error {
	x := &w.xf
	ks, tb, _ := strings.Cut(name, ".")
	x.table = name
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range t.Rows[1:] {
		col := cqlai.ColumnInfo{Name: r.Cells[0].Value, Type: r.Cells[1].Value, Kind: r.Cells[2].Value}
		x.cols = append(x.cols, col)
		c.columns[ks+"."+tb] = append(c.columns[ks+"."+tb], col)
	}
	c.onQuery = x.answer
	return nil
}

func (x *xferState) answer(req cqlai.PageRequest) (cqlai.Page, bool) {
	x.queries++
	if x.stopAfter > 0 && x.queries >= x.stopAfter && x.cancel != nil {
		x.cancel()
	}
	st := req.Statement
	if !strings.HasPrefix(st, "SELECT ") || !strings.Contains(st, ` FROM "shop"."items"`) {
		return cqlai.Page{}, false
	}
	list := strings.TrimPrefix(st[:strings.Index(st, " FROM ")], "SELECT ")
	types := map[string]string{}
	for _, c := range x.cols {
		types[c.Name] = c.Type
	}
	var cols []cqlai.Column
	var names []string
	for _, n := range strings.Split(list, ", ") {
		n = strings.Trim(n, `"`)
		names = append(names, n)
		cols = append(cols, cqlai.Column{Name: n, Type: types[n]})
	}
	start := 0
	if len(req.PageState) > 0 {
		start, _ = strconv.Atoi(string(req.PageState))
	}
	rows := x.rows
	if i := strings.Index(st, " LIMIT "); i > 0 {
		n, _ := strconv.Atoi(st[i+7:])
		rows = rows[:min(n, len(rows))]
	}
	end := min(start+req.PageSize, len(rows))
	p := cqlai.Page{Columns: cols}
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
	return p, true
}

func (w *world) theTableHoldsTheRows(t *godog.Table) error {
	x := &w.xf
	types := map[string]string{}
	for _, c := range x.cols {
		types[c.Name] = c.Type
	}
	head := t.Rows[0]
	for _, r := range t.Rows[1:] {
		row := map[string]any{}
		for i, cell := range r.Cells {
			name := head.Cells[i].Value
			row[name] = parseCell(types[name], cell.Value)
		}
		x.rows = append(x.rows, row)
	}
	return nil
}

func (w *world) theTableHasRowsLike(n int, pk string) error {
	for i := 0; i < n; i++ {
		w.xf.rows = append(w.xf.rows, map[string]any{"id": fmt.Sprintf("00000000-0000-0000-0000-%012d", i), "name": "row " + strconv.Itoa(i)})
	}
	return nil
}

func (w *world) aCopySession() error {
	x := &w.xf
	if _, err := w.outsideDir(); err != nil {
		return err
	}
	specs := files.DefaultRoots("linux", true, "", w.dir, "", filepath.Join(w.dir, "temp"))
	fm, err := files.NewManager(specs, files.WithDialogs(&x.dlg))
	if err != nil {
		return err
	}
	x.files = fm
	svc := w.cqService()
	res, err := svc.Connect(context.Background(), cqlai.ConnectRequest{Host: "db.example.com", Username: "u", Password: "p"})
	if err != nil {
		return err
	}
	x.id = res.ID
	x.tr = cqlai.NewTransfer(w.cq.mgr, fm, x.limits)
	return nil
}

func (w *world) outsideFileHolds(name string, doc *godog.DocString) error {
	d, err := w.outsideDir()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, name), []byte(strings.ReplaceAll(doc.Content, `\x00`, "\x00")), 0o600)
}

func (w *world) outsideFileHoldsBytes(name string, n int) error {
	d, err := w.outsideDir()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, name), []byte(strings.Repeat("x", n)), 0o600)
}

func (w *world) outsideFileHoldsQuoted(name string, n int) error {
	d, err := w.outsideDir()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, name), []byte("11111111-2222-3333-4444-555555555555,\""+strings.Repeat("x", n)+"\"\n"), 0o600)
}

func (w *world) userWillPickOutside(name string) error {
	d, err := w.outsideDir()
	if err != nil {
		return err
	}
	w.xf.dlg.next = filepath.Join(d, name)
	w.cu.pick.next = filepath.Join(d, name)
	return nil
}

// grantFor shows the dialog the statement needs and keeps the grant's token.
func (w *world) grantFor(stmt string) (string, error) {
	x := &w.xf
	var gs []files.Grant
	var err error
	switch {
	case strings.Contains(stmt, " FROM FILE") || strings.Contains(stmt, "OPEN FILE"):
		gs, err = x.files.ChooseOpenFile(context.Background(), files.ChooseOptions{})
	case strings.Contains(stmt, " TO FILE"):
		gs, err = x.files.ChooseSaveFile(context.Background(), files.ChooseOptions{})
	default:
		return stmt, nil
	}
	if err != nil || len(gs) != 1 {
		return "", fmt.Errorf("the dialog gave no grant: %v", err)
	}
	x.token = gs[0].Token
	x.save = strings.Contains(stmt, " TO FILE")
	return strings.Replace(stmt, "FILE", "'grant:"+gs[0].Token+"'", 1), nil
}

func (w *world) runCopy(stmt string) error {
	x := &w.xf
	if x.tr == nil {
		if err := w.aCopySession(); err != nil {
			return err
		}
	}
	stmt, err := w.grantFor(stmt)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if x.stopAfter > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		x.cancel = cancel
		defer cancel()
	}
	x.res, x.err = x.tr.Copy(ctx, x.id, cqlai.CopyRequest{Statement: stmt, Keyspace: "shop"})
	x.ran = true
	return nil
}

func (w *world) runCopyDoc(doc *godog.DocString) error {
	return w.runCopy(strings.TrimSpace(doc.Content))
}

func (w *world) stopAfterStatements(n int) error {
	w.xf.stopAfter = n
	return nil
}

func (w *world) copySucceeds() error {
	if !w.xf.ran {
		return errors.New("no COPY ran")
	}
	if w.xf.err != nil {
		return fmt.Errorf("the COPY failed: %s", describe(w.xf.err))
	}
	return nil
}

func describe(err error) string {
	if m := cqlai.MessageOf(err); m != "" {
		return m
	}
	return err.Error()
}

func (w *world) copyFailsSaying(text string) error {
	x := &w.xf
	if x.err == nil {
		return fmt.Errorf("the COPY did not fail; result %+v", x.res)
	}
	if !strings.Contains(describe(x.err), text) {
		return fmt.Errorf("the failure is %q, want it to mention %q", describe(x.err), text)
	}
	return nil
}

func (w *world) copyReports(n int, dir string) error {
	if err := w.copySucceeds(); err != nil {
		return err
	}
	if w.xf.res.Rows != n || w.xf.res.Direction != dir {
		return fmt.Errorf("the COPY %s %d rows, want %s %d", w.xf.res.Direction, w.xf.res.Rows, dir, n)
	}
	return nil
}

func (w *world) copySkipped(n int) error {
	if got := w.xf.res.Skipped + w.xf.res.Failed; got != n {
		return fmt.Errorf("%d rows skipped, want %d (%v)", got, n, w.xf.res.Errors)
	}
	return nil
}

func (w *world) copyWasStopped() error {
	if w.xf.err != nil || !w.xf.res.Cancelled {
		return fmt.Errorf("the COPY was not stopped: %+v %v", w.xf.res, w.xf.err)
	}
	return nil
}

func (w *world) copyMessage(neg, text string) error {
	m := w.xf.res.Message()
	if w.xf.err != nil {
		m = describe(w.xf.err)
	}
	if strings.Contains(m, text) != (neg != "") {
		return fmt.Errorf("the message %q %s %q", m, map[bool]string{true: "mentions", false: "does not mention"}[neg != ""], text)
	}
	return nil
}

func (w *world) copyOutputIs(doc *godog.DocString) error {
	if got := w.xf.res.Output; got != doc.Content+"\n" {
		return fmt.Errorf("the output is %q, want %q", got, doc.Content+"\n")
	}
	return nil
}

func (w *world) outsideFileExactly(name string, doc *godog.DocString) error {
	d, _ := w.outsideDir()
	b, err := os.ReadFile(filepath.Join(d, name))
	if err != nil {
		return err
	}
	if string(b) != doc.Content+"\n" {
		return fmt.Errorf("the file holds %q, want %q", b, doc.Content+"\n")
	}
	return nil
}

func (w *world) noOutsideFile(name string) error {
	d, _ := w.outsideDir()
	if _, err := os.Stat(filepath.Join(d, name)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the file exists (%v)", err)
	}
	return nil
}

func (w *world) outsideFileMode(name, mode string) error {
	d, _ := w.outsideDir()
	fi, err := os.Stat(filepath.Join(d, name))
	if err != nil {
		return err
	}
	if got := fmt.Sprintf("%04o", fi.Mode().Perm()); got != mode {
		return fmt.Errorf("mode %s, want %s", got, mode)
	}
	return nil
}

func (w *world) noTempFileLeft() error {
	d, _ := w.outsideDir()
	es, _ := os.ReadDir(d)
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".axtmp") {
			return fmt.Errorf("a temporary file is left: %s", e.Name())
		}
	}
	return nil
}

func (w *world) clusterStatements() []string {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, r := range c.requests {
		out = append(out, r.Statement)
	}
	return out
}

func (w *world) clusterRanInserts(n int) error {
	count := 0
	for _, s := range w.clusterStatements() {
		count += strings.Count(s, "INSERT INTO")
	}
	if count != n {
		return fmt.Errorf("the cluster ran %d INSERTs, want %d: %q", count, n, w.clusterStatements())
	}
	return nil
}

func (w *world) clusterRanInsertWith(doc *godog.DocString) error {
	for _, s := range w.clusterStatements() {
		if strings.Contains(s, doc.Content) {
			return nil
		}
	}
	return fmt.Errorf("no statement holds %q: %q", doc.Content, w.clusterStatements())
}

func (w *world) clusterRanBatchOf(n int) error {
	for _, s := range w.clusterStatements() {
		if strings.HasPrefix(s, "BEGIN UNLOGGED BATCH") && strings.Count(s, "INSERT INTO") == n && strings.HasSuffix(s, "APPLY BATCH") {
			return nil
		}
	}
	return fmt.Errorf("no batch of %d INSERTs: %q", n, w.clusterStatements())
}

func (w *world) grantIsUsedUp() error {
	err := w.xf.files.WriteGrantStream(context.Background(), w.xf.token, strings.NewReader("x"), 10)
	if !w.xf.save {
		_, _, err = w.xf.files.OpenGrant(context.Background(), w.xf.token, 1<<20)
	}
	if !errors.Is(err, files.ErrGrant) {
		return fmt.Errorf("the grant can still be used (%v)", err)
	}
	return nil
}

func (w *world) grantIsKept() error {
	if w.xf.save {
		// A save grant cannot be looked at; writing through it is the test.
		if err := w.xf.files.WriteGrantStream(context.Background(), w.xf.token, strings.NewReader("probe"), 10); err != nil {
			return fmt.Errorf("the grant was used up by a refusal: %v", err)
		}
		return nil
	}
	if _, err := w.xf.files.StatGrant(context.Background(), w.xf.token); err != nil {
		return fmt.Errorf("the grant was used up by a refusal: %v", err)
	}
	return nil
}

// ---- limits ----

func (w *world) limitRows(n int) error   { w.xf.limits.MaxRows = n; return nil }
func (w *world) limitFile(n int) error   { w.xf.limits.MaxFileBytes = int64(n); return nil }
func (w *world) limitRecord(n int) error { w.xf.limits.MaxRecordBytes = n; return nil }
func (w *world) limitSource(n int) error { w.xf.limits.MaxSourceBytes = int64(n); return nil }
func (w *world) limitStatements(n int) error {
	w.xf.limits.Split.MaxStatements = n
	return nil
}
func (w *world) limitStatementBytes(n int) error {
	w.xf.limits.Split.MaxStatementBytes = n
	return nil
}
func (w *world) limitStdout(n int) error { w.xf.limits.MaxStdoutBytes = n; return nil }

// ---- the splitter and the file reader ----

func unescapeCQL(s string) string {
	r := strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\r`, "\r")
	return r.Replace(s)
}

func (w *world) splitText(text string) error {
	w.xf.stmts, w.xf.splitErr = cqlai.SplitStatements(unescapeCQL(text), w.xf.limits.Split)
	w.xf.ran = true
	return nil
}

func (w *world) splitDoc(doc *godog.DocString) error { return w.splitText(doc.Content) }

func (w *world) thereAreStatements(n int) error {
	if w.xf.splitErr != nil {
		return w.xf.splitErr
	}
	if len(w.xf.stmts) != n {
		var got []string
		for _, s := range w.xf.stmts {
			got = append(got, s.Text)
		}
		return fmt.Errorf("%d statements, want %d: %q", len(w.xf.stmts), n, got)
	}
	return nil
}

func (w *world) statementIs(i int, text string) error {
	if i < 1 || i > len(w.xf.stmts) {
		return fmt.Errorf("no statement %d of %d", i, len(w.xf.stmts))
	}
	if got := w.xf.stmts[i-1].Text; got != unescapeCQL(text) {
		return fmt.Errorf("statement %d is %q, want %q", i, got, unescapeCQL(text))
	}
	return nil
}

func (w *world) statementIsIncomplete(i int) error {
	if i < 1 || i > len(w.xf.stmts) || !w.xf.stmts[i-1].Incomplete {
		return fmt.Errorf("statement %d is not incomplete: %+v", i, w.xf.stmts)
	}
	return nil
}

func (w *world) statementLine(i, line int) error {
	if i < 1 || i > len(w.xf.stmts) || w.xf.stmts[i-1].Line != line {
		return fmt.Errorf("statement %d does not start on line %d: %+v", i, line, w.xf.stmts)
	}
	return nil
}

func (w *world) splitFailsWith(kind string) error {
	want := map[string]error{"too many statements": cqlai.ErrTooManyStatements, "a statement that is too long": cqlai.ErrStatementTooLong}[kind]
	if !errors.Is(w.xf.splitErr, want) {
		return fmt.Errorf("the split gave %v, want %v", w.xf.splitErr, want)
	}
	return nil
}

func (w *world) readCQLFile(name string) error {
	x := &w.xf
	if x.tr == nil {
		if err := w.aCopySession(); err != nil {
			return err
		}
	}
	d, err := w.outsideDir()
	if err != nil {
		return err
	}
	x.dlg.next = filepath.Join(d, name)
	gs, err := x.files.ChooseOpenFile(context.Background(), files.ChooseOptions{})
	if err != nil || len(gs) != 1 {
		return fmt.Errorf("no grant: %v", err)
	}
	x.token = gs[0].Token
	x.stmts, x.err = x.tr.ReadSource(context.Background(), gs[0].Token)
	x.ran = true
	return nil
}

func (w *world) readingFailsSaying(text string) error { return w.copyFailsSaying(text) }

func (w *world) readingGivesStatements(n int) error {
	if w.xf.err != nil {
		return fmt.Errorf("reading failed: %s", describe(w.xf.err))
	}
	return w.thereAreStatements(n)
}

// ---- through the ipc layer ----

func (w *world) ipcServesTransfer() error {
	w.ip.cqlOn, w.ip.xferOn = true, true
	return w.startConnections(nil)
}

func (w *world) userPicksFileHolding(name string, doc *godog.DocString) error {
	if err := w.outsideFileHolds(name, doc); err != nil {
		return err
	}
	return w.pickThroughDialog(name, `{"id":"dlg1","title":"Select","properties":["openFile"]}`)
}

func (w *world) userPicksNewFile(name string) error {
	return w.pickThroughDialog(name, `{"id":"dlg1","title":"Save","type":"showSaveDialog","defaultPath":"export.csv","properties":["createDirectory"]}`)
}

func (w *world) pickThroughDialog(name, payload string) error {
	if err := w.userWillPickOutside(name); err != nil {
		return err
	}
	if err := w.ipcCall("main", "sends", ipc.DialogCreate, payload, false); err != nil {
		return err
	}
	if w.ip.err != nil {
		return w.ip.err
	}
	for _, r := range w.ip.replies {
		b, _ := json.Marshal(r.Payload)
		var gs []struct{ Token string }
		if json.Unmarshal(b, &gs) == nil && len(gs) == 1 {
			w.xf.token = gs[0].Token
			return nil
		}
	}
	return errors.New("the dialog answered no grant")
}

func (w *world) mainRunsFile(stop string) error {
	payload := `{"id":"connection-aaaa111111","cmd":"grant:{{grant}}","blockID":"blk1","isSourceCommand":true,"stopOnError":` + stop + `}`
	return w.ipcCall("main", "sends", ipc.PtyCommand, payload, false)
}

func (w *world) mainRunsFileNamed(cmd string) error {
	b, _ := json.Marshal(map[string]any{"id": "connection-aaaa111111", "cmd": cmd, "blockID": "blk1", "isSourceCommand": true, "stopOnError": false})
	return w.ipcCall("main", "sends", ipc.PtyCommand, string(b), false)
}

func (w *world) mainRunsCopy(stmt string) error {
	stmt = strings.Replace(stmt, "FILE", "'grant:{{grant}}'", 1)
	b, _ := json.Marshal(map[string]any{"id": "connection-aaaa111111", "cmd": stmt, "blockID": "blk1"})
	// The token is put in after the JSON is made so that it is not escaped.
	return w.ipcCall("main", "sends", ipc.PtyCommand, string(b), false)
}

func (w *world) pushesEventually(channel string, secs int, ok func(pushes []any) bool) ([]any, error) {
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	for {
		p := w.ip.pushes.on(channel)
		if ok(p) {
			return p, nil
		}
		if time.Now().After(deadline) {
			return p, fmt.Errorf("after %d seconds the pushes on %q are %v", secs, channel, p)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func jsonLiteral(s string) any {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	return v
}

func (w *world) lastPushHas(secs int, channel, path, want string) error {
	wantV := jsonLiteral(want)
	_, err := w.pushesEventually(channel, secs, func(ps []any) bool {
		if len(ps) == 0 {
			return false
		}
		got, ok := lookup(ps[len(ps)-1], path)
		return ok && reflect.DeepEqual(got, wantV)
	})
	return err
}

func (w *world) someOutputContains(secs int, channel, path, text string) error {
	_, err := w.pushesEventually(channel, secs, func(ps []any) bool {
		for _, p := range ps {
			if got, ok := lookup(p, path); ok && strings.Contains(fmt.Sprint(got), text) {
				return true
			}
		}
		return false
	})
	return err
}

func (w *world) fileRunErrors(text string) error {
	for _, p := range w.ip.pushes.on("cql:file:execute:data:connection-aaaa111111") {
		errs, _ := lookup(p, "output.errors")
		for _, e := range errs.([]any) {
			if strings.Contains(fmt.Sprint(e), text) {
				return nil
			}
		}
	}
	return fmt.Errorf("no error mentions %q in %v", text, w.ip.pushes.on("cql:file:execute:data:connection-aaaa111111"))
}

func (w *world) fileRunErrorsNot(text string) error {
	if w.fileRunErrors(text) == nil {
		return fmt.Errorf("an error mentions %q", text)
	}
	return nil
}

func (w *world) nothingPushedOn(channel string) error {
	if p := w.ip.pushes.on(channel); len(p) != 0 {
		return fmt.Errorf("pushes on %q: %v", channel, p)
	}
	return nil
}

func (w *world) pushesNeverMention(text string) error {
	w.ip.pushes.mu.Lock()
	defer w.ip.pushes.mu.Unlock()
	for _, r := range w.ip.pushes.list {
		b, _ := json.Marshal(r.payload)
		if strings.Contains(string(b), text) {
			return fmt.Errorf("a push on %q mentions %q: %s", r.channel, text, b)
		}
	}
	return nil
}

func (w *world) pushesWentToWindow(window string) error {
	w.ip.pushes.mu.Lock()
	defer w.ip.pushes.mu.Unlock()
	if len(w.ip.pushes.list) == 0 {
		return errors.New("nothing was pushed")
	}
	for _, r := range w.ip.pushes.list {
		if r.window != window {
			return fmt.Errorf("a push went to %q, want %q", r.window, window)
		}
	}
	return nil
}

func (w *world) clusterIsWorking() error {
	select {
	case <-w.cqc().started:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("the cluster was never asked for the blocked statement")
	}
}

func registerCQLTransfer(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a COPY cluster with the table "([^"]*)" with the columns:$`, w.copyClusterWithTable)
	sc.Step(`^the table holds the rows:$`, w.theTableHoldsTheRows)
	sc.Step(`^the table holds (\d+) rows of an id and a name$`, func(n int) error { return w.theTableHasRowsLike(n, "") })
	sc.Step(`^the COPY row limit is (\d+)$`, w.limitRows)
	sc.Step(`^the COPY file size limit is (\d+) bytes$`, w.limitFile)
	sc.Step(`^the COPY record limit is (\d+) bytes$`, w.limitRecord)
	sc.Step(`^the COPY terminal output limit is (\d+) bytes$`, w.limitStdout)
	sc.Step(`^the CQL file size limit is (\d+) bytes$`, w.limitSource)
	sc.Step(`^the file run holds at most (\d+) statements$`, w.limitStatements)
	sc.Step(`^a statement of a file run is at most (\d+) bytes$`, w.limitStatementBytes)
	sc.Step(`^a COPY session$`, w.aCopySession)
	sc.Step(`^the outside file "([^"]*)" holds:$`, w.outsideFileHolds)
	sc.Step(`^the outside file "([^"]*)" holds (\d+) bytes of text$`, w.outsideFileHoldsBytes)
	sc.Step(`^the outside file "([^"]*)" holds a quoted field of (\d+) bytes$`, w.outsideFileHoldsQuoted)
	sc.Step(`^the user will choose the outside file "([^"]*)"$`, func(n string) error { return w.userWillPickOutside(n) })
	sc.Step(`^the user will save to the new outside file "([^"]*)"$`, w.userWillPickOutside)
	sc.Step(`^I run the COPY "(.*)"$`, w.runCopy)
	sc.Step(`^I run the COPY:$`, w.runCopyDoc)
	sc.Step(`^the COPY will be stopped after (\d+) statements$`, w.stopAfterStatements)
	sc.Step(`^the COPY succeeds$`, w.copySucceeds)
	sc.Step(`^the COPY fails saying "(.*)"$`, w.copyFailsSaying)
	sc.Step(`^the COPY (exported|imported) (\d+) rows$`, func(dir string, n int) error { return w.copyReports(n, dir) })
	sc.Step(`^the COPY skipped (\d+) rows$`, w.copySkipped)
	sc.Step(`^the COPY was stopped$`, w.copyWasStopped)
	sc.Step(`^the COPY message (does not mention|mentions) "(.*)"$`, func(kind, text string) error {
		neg := ""
		if kind == "mentions" {
			neg = "x"
		}
		return w.copyMessage(neg, text)
	})
	sc.Step(`^the COPY output is:$`, w.copyOutputIs)
	sc.Step(`^the outside file "([^"]*)" holds exactly:$`, w.outsideFileExactly)
	sc.Step(`^no outside file "([^"]*)" exists$`, w.noOutsideFile)
	sc.Step(`^the outside file "([^"]*)" has the mode (\d+)$`, w.outsideFileMode)
	sc.Step(`^no temporary file is left behind$`, w.noTempFileLeft)
	sc.Step(`^the cluster ran (\d+) INSERT statements?$`, w.clusterRanInserts)
	sc.Step(`^the cluster ran a statement holding:$`, w.clusterRanInsertWith)
	sc.Step(`^the cluster ran a batch of (\d+) INSERT statements$`, w.clusterRanBatchOf)
	sc.Step(`^the grant is used up$`, w.grantIsUsedUp)
	sc.Step(`^the grant is still good$`, w.grantIsKept)
	sc.Step(`^I split the CQL text "((?s).*)"$`, w.splitText)
	sc.Step(`^I split the CQL text:$`, w.splitDoc)
	sc.Step(`^there (?:is|are) (\d+) statements?$`, w.thereAreStatements)
	sc.Step(`^statement (\d+) is "((?s).*)"$`, w.statementIs)
	sc.Step(`^statement (\d+) is incomplete$`, w.statementIsIncomplete)
	sc.Step(`^statement (\d+) starts on line (\d+)$`, w.statementLine)
	sc.Step(`^the split fails with (too many statements|a statement that is too long)$`, w.splitFailsWith)
	sc.Step(`^I read the CQL file "([^"]*)" through a grant$`, w.readCQLFile)
	sc.Step(`^reading the file fails saying "([^"]*)"$`, w.readingFailsSaying)
	sc.Step(`^reading the file gives (\d+) statements?$`, w.readingGivesStatements)

	sc.Step(`^the ipc layer serves COPY and file runs over that cluster$`, w.ipcServesTransfer)
	sc.Step(`^the user picks the file "([^"]*)" holding:$`, w.userPicksFileHolding)
	sc.Step(`^the user picks the new file "([^"]*)" to save to$`, w.userPicksNewFile)
	sc.Step(`^the main window runs the chosen file with stopOnError (true|false)$`, w.mainRunsFile)
	sc.Step(`^the main window runs the file command "([^"]*)"$`, w.mainRunsFileNamed)
	sc.Step(`^the main window runs the COPY "(.*)"$`, w.mainRunsCopy)
	sc.Step(`^within (\d+) seconds the last push on "([^"]*)" has "([^"]*)" equal to (.+)$`, w.lastPushHas)
	sc.Step(`^within (\d+) seconds a push on "([^"]*)" has "([^"]*)" containing "([^"]*)"$`, w.someOutputContains)
	sc.Step(`^the file run reported an error containing "([^"]*)"$`, w.fileRunErrors)
	sc.Step(`^the file run reported no error containing "([^"]*)"$`, w.fileRunErrorsNot)
	sc.Step(`^the cluster is working on a blocked statement$`, w.clusterIsWorking)
	sc.Step(`^nothing was pushed on "([^"]*)"$`, w.nothingPushedOn)
	sc.Step(`^no push mentions "([^"]*)"$`, w.pushesNeverMention)
	sc.Step(`^every push went to the window "([^"]*)"$`, w.pushesWentToWindow)
}
