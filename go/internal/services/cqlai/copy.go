package cqlai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// COPY table TO and FROM a CSV file, built on Execute and NextPage because
// cqlai's own is not public. The file is only ever a grant from a dialog: a
// statement names it as 'grant:<token>', and a path in a statement is refused,
// so the page cannot name a file. Memory is bounded: a TO run writes page by
// page into the grant's temp file, a FROM run reads one record at a time and
// sends small batches.

// CopyError is a refusal or failure of a COPY or a file run with a fixed
// text. Nothing in it comes from the cluster or the file's content.
type CopyError struct{ Msg string }

func (e *CopyError) Error() string { return "cqlai: " + e.Msg }

var (
	// ErrCopyType: a column has a type COPY cannot read or write here.
	ErrCopyType = &CopyError{"a column has a type that COPY does not support in this build"}
	// ErrCopyValue: a value does not fit its column's type.
	ErrCopyValue = &CopyError{"a value does not fit the column's type"}
	// ErrCopyPath: a COPY that names a file by path.
	ErrCopyPath = &CopyError{"COPY cannot name a file here: use Copy To/From in the table's menu to choose it"}
	// ErrCopyStdin: COPY FROM STDIN.
	ErrCopyStdin = &CopyError{"COPY FROM STDIN is not available in this build, use a file from the table's Copy To/From menu"}
	// ErrCopySyntax: the statement is not a COPY this build reads.
	ErrCopySyntax = &CopyError{"the COPY statement is not valid"}
)

func copyFail(format string, a ...any) error { return &CopyError{Msg: fmt.Sprintf(format, a...)} }

// MessageOf is the text a failure of Copy or ReadSource is shown with, or ""
// when err is none of this package's fixed ones.
func MessageOf(err error) string {
	var ce *CopyError
	if errors.As(err, &ce) {
		return ce.Msg
	}
	switch {
	case errors.Is(err, ErrGrant):
		return "the selected file can no longer be used, select it again"
	case errors.Is(err, ErrResultTooLarge):
		return "a page of rows is too large, use a smaller PAGESIZE"
	}
	return ""
}

// FileGrants is the part of the files manager COPY and file runs use.
type FileGrants interface {
	OpenGrant(ctx context.Context, token string, limit int64) (io.ReadCloser, int64, error)
	WriteGrantStream(ctx context.Context, token string, src io.Reader, limit int64) error
	ReadGrantLimit(ctx context.Context, token string, limit int64) ([]byte, error)
}

// TransferLimits cap what one COPY or file run may do. Zero fields take the
// defaults.
type TransferLimits struct {
	// MaxRows caps the rows of one COPY; one more is a failure, not a short
	// result.
	MaxRows int
	// MaxFileBytes caps the size of the CSV file read or written.
	MaxFileBytes int64
	// MaxRecordBytes caps one CSV record.
	MaxRecordBytes int
	// MaxStdoutBytes caps COPY TO STDOUT's text.
	MaxStdoutBytes int
	// MaxDuration bounds one COPY.
	MaxDuration time.Duration
	// MaxSourceBytes caps a CQL file.
	MaxSourceBytes int64
	// Split caps a CQL file's statements.
	Split SplitLimits
	// ReportEvery is the pause between progress lines.
	ReportEvery time.Duration
}

// DefaultTransferLimits are the caps used when a field is zero.
var DefaultTransferLimits = TransferLimits{
	MaxRows:        10_000_000,
	MaxFileBytes:   512 << 20,
	MaxRecordBytes: 1 << 20,
	MaxStdoutBytes: 256 << 10,
	MaxDuration:    30 * time.Minute,
	MaxSourceBytes: 32 << 20,
	Split:          DefaultSplitLimits,
	ReportEvery:    time.Second,
}

func (l TransferLimits) withDefaults() TransferLimits {
	d := DefaultTransferLimits
	if l.MaxRows > 0 {
		d.MaxRows = l.MaxRows
	}
	if l.MaxFileBytes > 0 {
		d.MaxFileBytes = l.MaxFileBytes
	}
	if l.MaxRecordBytes > 0 {
		d.MaxRecordBytes = l.MaxRecordBytes
	}
	if l.MaxStdoutBytes > 0 {
		d.MaxStdoutBytes = l.MaxStdoutBytes
	}
	if l.MaxDuration > 0 {
		d.MaxDuration = l.MaxDuration
	}
	if l.MaxSourceBytes > 0 {
		d.MaxSourceBytes = l.MaxSourceBytes
	}
	if l.Split.MaxStatements > 0 {
		d.Split.MaxStatements = l.Split.MaxStatements
	}
	if l.Split.MaxStatementBytes > 0 {
		d.Split.MaxStatementBytes = l.Split.MaxStatementBytes
	}
	if l.ReportEvery > 0 {
		d.ReportEvery = l.ReportEvery
	}
	return d
}

// Transfer runs COPY and reads CQL files for sessions of a Manager. It is not
// part of Service: only Go code that has checked which window a session
// belongs to may use it.
type Transfer struct {
	m   *Manager
	g   FileGrants
	lim TransferLimits
}

// NewTransfer returns a Transfer over m that reads and writes files through g.
func NewTransfer(m *Manager, g FileGrants, lim TransferLimits) *Transfer {
	return &Transfer{m: m, g: g, lim: lim.withDefaults()}
}

// ---- the statement ----

// IsCopy says whether a statement is a COPY command.
func IsCopy(stmt string) bool {
	f := strings.Fields(stmt)
	return len(f) > 0 && strings.EqualFold(strings.TrimRight(f[0], ";"), "COPY")
}

// CopySpec is a parsed COPY statement.
type CopySpec struct {
	Keyspace string // empty when the statement gave none
	Table    string
	Columns  []string // nil for all columns
	From     bool
	Token    string // the grant of the file; empty for STDIN and STDOUT
	Stdio    bool   // STDOUT for a TO, STDIN for a FROM
	options  map[string]string
}

type copyTok struct {
	kind byte // 'w' word, 'q' quoted name, 's' string, or the symbol itself
	text string
}

var grantRef = regexp.MustCompile(`^grant:([0-9a-f]{64})$`)

func lexCopy(s string) ([]copyTok, error) {
	var out []copyTok
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '\'' || c == '"':
			j := i + 1
			var b strings.Builder
			closed := false
			for j < len(s) {
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c {
						b.WriteByte(c)
						j += 2
						continue
					}
					closed = true
					j++
					break
				}
				b.WriteByte(s[j])
				j++
			}
			if !closed {
				return nil, ErrCopySyntax
			}
			kind := byte('s')
			if c == '"' {
				kind = 'q'
			}
			out = append(out, copyTok{kind, b.String()})
			i = j
		case isWordByte(c) || c == '-' || c == '+' || c == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			j := i + 1
			number := !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z')
			for j < len(s) && (isWordByte(s[j]) || number && s[j] == '.') {
				j++
			}
			out = append(out, copyTok{'w', s[i:j]})
			i = j
		case strings.IndexByte("().,=;", c) >= 0:
			out = append(out, copyTok{c, string(c)})
			i++
		default:
			return nil, ErrCopySyntax
		}
		if len(out) > 400 {
			return nil, ErrCopySyntax
		}
	}
	return out, nil
}

type copyParser struct {
	t []copyTok
	i int
}

func (p *copyParser) peek() copyTok {
	if p.i < len(p.t) {
		return p.t[p.i]
	}
	return copyTok{}
}

func (p *copyParser) word(w string) bool {
	if t := p.peek(); t.kind == 'w' && strings.EqualFold(t.text, w) {
		p.i++
		return true
	}
	return false
}

func (p *copyParser) sym(c byte) bool {
	if p.peek().kind == c {
		p.i++
		return true
	}
	return false
}

// name reads a name: unquoted (made lower case) or in double quotes.
func (p *copyParser) name() (string, error) {
	t := p.peek()
	switch t.kind {
	case 'w':
		if !identifier(t.text) || (t.text[0] >= '0' && t.text[0] <= '9') {
			return "", ErrCopySyntax
		}
		p.i++
		return strings.ToLower(t.text), nil
	case 'q':
		if !identifier(t.text) {
			return "", copyFail("a name in the COPY statement is not one this build can use")
		}
		p.i++
		return t.text, nil
	}
	return "", ErrCopySyntax
}

// ParseCopy reads COPY table [(columns)] TO|FROM 'file' [WITH option = value
// [AND ...]]. The file is 'grant:<token>', STDIN or STDOUT; a path is refused.
func ParseCopy(stmt string) (CopySpec, error) {
	toks, err := lexCopy(strings.TrimSpace(stmt))
	if err != nil {
		return CopySpec{}, err
	}
	p := &copyParser{t: toks}
	if !p.word("COPY") {
		return CopySpec{}, ErrCopySyntax
	}
	var spec CopySpec
	first, err := p.name()
	if err != nil {
		return CopySpec{}, err
	}
	if p.sym('.') {
		spec.Keyspace = first
		if spec.Table, err = p.name(); err != nil {
			return CopySpec{}, err
		}
	} else {
		spec.Table = first
	}
	if p.sym('(') {
		for {
			c, err := p.name()
			if err != nil {
				return CopySpec{}, err
			}
			spec.Columns = append(spec.Columns, c)
			if p.sym(',') {
				continue
			}
			if !p.sym(')') {
				return CopySpec{}, ErrCopySyntax
			}
			break
		}
		seen := map[string]bool{}
		for _, c := range spec.Columns {
			if seen[c] {
				return CopySpec{}, copyFail("the column list names a column twice")
			}
			seen[c] = true
		}
	}
	switch {
	case p.word("TO"):
	case p.word("FROM"):
		spec.From = true
	default:
		return CopySpec{}, ErrCopySyntax
	}
	switch t := p.peek(); {
	case t.kind == 's':
		m := grantRef.FindStringSubmatch(t.text)
		if m == nil {
			return CopySpec{}, ErrCopyPath
		}
		spec.Token = m[1]
		p.i++
	case t.kind == 'w' && strings.EqualFold(t.text, "STDOUT") && !spec.From:
		spec.Stdio = true
		p.i++
	case t.kind == 'w' && strings.EqualFold(t.text, "STDIN") && spec.From:
		return CopySpec{}, ErrCopyStdin
	default:
		return CopySpec{}, ErrCopySyntax
	}
	spec.options = map[string]string{}
	if p.word("WITH") {
		for {
			k := p.peek()
			if k.kind != 'w' || !identifier(k.text) {
				return CopySpec{}, ErrCopySyntax
			}
			p.i++
			if !p.sym('=') {
				return CopySpec{}, ErrCopySyntax
			}
			v := p.peek()
			if v.kind != 's' && v.kind != 'w' {
				return CopySpec{}, ErrCopySyntax
			}
			p.i++
			key := strings.ToUpper(k.text)
			if _, dup := spec.options[key]; dup {
				return CopySpec{}, copyFail("the option %s is given twice", safeOpt(key))
			}
			spec.options[key] = v.text
			if !p.word("AND") {
				break
			}
		}
	}
	p.sym(';')
	if p.i != len(p.t) {
		return CopySpec{}, ErrCopySyntax
	}
	return spec, nil
}

// safeOpt is an option name fit for a message.
func safeOpt(s string) string {
	if len(s) > 24 || !identifier(s) {
		return "(unknown)"
	}
	return s
}

// copyOptions are the options of a COPY with their defaults. Those the form of
// the table menu leaves out when they are at their default are these too.
type copyOptions struct {
	header         bool
	delimiter      rune
	quote          rune
	escape         rune
	null           string
	maxRows        int // < 0 is no limit
	skipRows       int
	pageSize       int
	maxBatch       int
	maxParseErrors int
	maxInsertErr   int
	ttl            int // < 0 is none
}

// ignored options are accepted so a statement from cqlsh runs; they tune
// cqlsh's own worker processes.
var ignoredOptions = map[string]bool{
	"CHUNKSIZE": true, "MAXREQUESTS": true, "NUMPROCESSES": true, "REPORTFREQUENCY": true,
	"PAGETIMEOUT": true, "INGESTRATE": true, "MAXATTEMPTS": true, "PREPAREDSTATEMENTS": true,
	"MINBATCHSIZE": true, "MAXOUTPUTSIZE": true, "ERRFILE": true, "RATEFILE": true,
}

var knownOptions = map[string]bool{
	"HEADER": true, "DELIMITER": true, "QUOTE": true, "ESCAPE": true, "NULL": true, "NULLVAL": true,
	"MAXROWS": true, "SKIPROWS": true, "PAGESIZE": true, "MAXBATCHSIZE": true, "MAXPARSEERRORS": true,
	"MAXINSERTERRORS": true, "TTL": true, "ENCODING": true,
}

func (o *copyOptions) parse(m map[string]string, from bool) error {
	*o = copyOptions{
		delimiter: ',', quote: '"', escape: '\\', null: "null", maxRows: -1,
		pageSize: 1000, maxBatch: 20, maxParseErrors: 1000, maxInsertErr: 1000, ttl: -1,
	}
	for k, v := range m {
		if ignoredOptions[k] {
			continue
		}
		if !knownOptions[k] {
			return copyFail("the option %s is not supported in this build", safeOpt(k))
		}
		var err error
		switch k {
		case "HEADER":
			switch strings.ToLower(v) {
			case "true":
				o.header = true
			case "false":
			default:
				err = ErrCopySyntax
			}
		case "DELIMITER":
			o.delimiter, err = oneRune(v)
		case "QUOTE":
			o.quote, err = oneRune(v)
		case "ESCAPE":
			o.escape, err = oneRune(v)
		case "NULL", "NULLVAL":
			if len(v) > 64 || !utf8.ValidString(v) || strings.ContainsAny(v, "\r\n\x00") {
				err = ErrCopySyntax
			}
			o.null = v
		case "ENCODING":
			if !strings.EqualFold(strings.ReplaceAll(v, "-", ""), "utf8") {
				err = copyFail("only the UTF-8 encoding is supported")
			}
		case "MAXROWS":
			o.maxRows, err = intOpt(v, -1, 1<<31-1)
		case "SKIPROWS":
			o.skipRows, err = intOpt(v, 0, 1<<31-1)
		case "PAGESIZE":
			o.pageSize, err = intOpt(v, 1, 1<<20)
		case "MAXBATCHSIZE":
			o.maxBatch, err = intOpt(v, 1, 1<<20)
		case "MAXPARSEERRORS":
			o.maxParseErrors, err = intOpt(v, -1, 1<<31-1)
		case "MAXINSERTERRORS":
			o.maxInsertErr, err = intOpt(v, -1, 1<<31-1)
		case "TTL":
			o.ttl, err = intOpt(v, 0, 630720000)
		}
		if err != nil {
			if _, ok := err.(*CopyError); ok && err != ErrCopySyntax {
				return err
			}
			return copyFail("the value of %s is not valid", k)
		}
	}
	if o.delimiter == o.quote || o.delimiter == '\n' || o.delimiter == '\r' || o.quote == '\n' || o.quote == '\r' {
		return copyFail("DELIMITER and QUOTE must be different characters, not line breaks")
	}
	if o.maxParseErrors < 0 {
		o.maxParseErrors = 1 << 30
	}
	if o.maxInsertErr < 0 {
		o.maxInsertErr = 1 << 30
	}
	o.maxBatch = min(o.maxBatch, 100)
	o.pageSize = min(o.pageSize, 5000)
	return nil
}

func oneRune(v string) (rune, error) {
	r, n := utf8.DecodeRuneInString(v)
	if n == 0 || n != len(v) || r == utf8.RuneError {
		return 0, ErrCopySyntax
	}
	return r, nil
}

func intOpt(v string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, ErrCopySyntax
	}
	return n, nil
}

// ---- running ----

// CopyRequest is one COPY.
type CopyRequest struct {
	Statement string
	// Keyspace is the session's keyspace, for a table named without one.
	Keyspace    string
	Consistency string
	// Progress, when set, is called with a line like cqlsh's "Processed: ..."
	// at most once per ReportEvery, from the goroutine that runs the COPY.
	Progress func(line string)
}

// CopyResult is what a COPY did.
type CopyResult struct {
	Direction string // "exported" or "imported"
	Rows      int
	Skipped   int // rows read and not imported
	Failed    int
	Elapsed   time.Duration
	// Output is the CSV text of a COPY TO STDOUT.
	Output string
	// Errors are the first few reasons rows were not imported, no row content.
	Errors []string
	// Cancelled is set when the run was stopped; an export then wrote no file.
	Cancelled bool
}

// Message is the text the terminal shows when the run is over, in cqlsh's
// words.
func (r CopyResult) Message() string {
	var b strings.Builder
	if r.Output != "" {
		b.WriteString(r.Output)
		if !strings.HasSuffix(r.Output, "\n") {
			b.WriteByte('\n')
		}
	}
	secs := fmt.Sprintf("%.3f", r.Elapsed.Seconds())
	switch {
	case r.Cancelled && r.Direction == "exported":
		fmt.Fprintf(&b, "COPY stopped after %d rows in %s seconds; no file was written.", r.Rows, secs)
	case r.Cancelled:
		fmt.Fprintf(&b, "COPY stopped after %d rows imported in %s seconds (%d skipped).", r.Rows, secs, r.Skipped+r.Failed)
	case r.Direction == "exported":
		fmt.Fprintf(&b, "%d rows exported to 1 files in %s seconds.", r.Rows, secs)
	default:
		fmt.Fprintf(&b, "%d rows imported from 1 files in %s seconds (%d skipped).", r.Rows, secs, r.Skipped+r.Failed)
	}
	for _, e := range r.Errors {
		b.WriteString("\n" + e)
	}
	return b.String()
}

// Copy runs a COPY statement on a session. The statement, the table and the
// columns are checked before the file's grant is used, so a mistake does not
// cost the grant. The error is a *CopyError, one of the package's sentinels or
// a context error.
func (t *Transfer) Copy(ctx context.Context, id string, req CopyRequest) (CopyResult, error) {
	spec, err := ParseCopy(req.Statement)
	if err != nil {
		return CopyResult{}, err
	}
	var opts copyOptions
	if err := opts.parse(spec.options, spec.From); err != nil {
		return CopyResult{}, err
	}
	ks := spec.Keyspace
	if ks == "" {
		ks = req.Keyspace
	}
	if !identifier(ks) {
		return CopyResult{}, copyFail("no keyspace: name it in the statement or USE one first")
	}
	ctx, cancel := context.WithTimeout(ctx, t.lim.MaxDuration)
	defer cancel()
	detail, err := t.m.Table(ctx, id, ks, spec.Table)
	if err != nil {
		if errors.Is(err, ErrExecute) {
			return CopyResult{}, copyFail("the table could not be found or read")
		}
		return CopyResult{}, err
	}
	cols, err := pickColumns(detail, spec.Columns)
	if err != nil {
		return CopyResult{}, err
	}
	run := &copyRun{runCtx: ctx, t: t, id: id, ks: ks, table: spec.Table, spec: spec, opts: opts, cols: cols, detail: detail, req: req, start: time.Now()}
	if spec.From {
		err = run.from(ctx)
	} else {
		err = run.to(ctx)
	}
	run.res.Elapsed = time.Since(run.start)
	if err != nil {
		if errors.Is(err, ErrCanceled) || errors.Is(err, context.Canceled) {
			run.res.Cancelled = true
			return run.res, nil
		}
		return run.res, err
	}
	return run.res, nil
}

type copyCol struct {
	name string
	typ  *cqlType
	key  bool
}

// pickColumns resolves the column list against the table. Without a list it is
// every column, in the table's order.
func pickColumns(d TableDetail, want []string) ([]copyCol, error) {
	by := map[string]ColumnInfo{}
	for _, c := range d.Columns {
		by[c.Name] = c
	}
	isKey := func(c ColumnInfo) bool { return c.Kind == "partition_key" || c.Kind == "clustering" }
	var out []copyCol
	if want == nil {
		// Partition key, clustering columns, then the rest by name: the order
		// cqlsh uses, whatever order the driver listed them in.
		cols := append([]ColumnInfo(nil), d.Columns...)
		rank := func(c ColumnInfo) int {
			switch c.Kind {
			case "partition_key":
				return 0
			case "clustering":
				return 1
			}
			return 2
		}
		sort.SliceStable(cols, func(i, j int) bool {
			if ri, rj := rank(cols[i]), rank(cols[j]); ri != rj {
				return ri < rj
			}
			if rank(cols[i]) < 2 && cols[i].Position != cols[j].Position {
				return cols[i].Position < cols[j].Position
			}
			return cols[i].Name < cols[j].Name
		})
		for _, c := range cols {
			t, err := parseType(c.Type)
			if err != nil {
				return nil, copyFail("column %s has a type that COPY does not support in this build, name the columns to copy", safeName(c.Name))
			}
			out = append(out, copyCol{c.Name, t, isKey(c)})
		}
	} else {
		for _, name := range want {
			c, ok := by[name]
			if !ok {
				return nil, copyFail("the table has no column %s", safeName(name))
			}
			t, err := parseType(c.Type)
			if err != nil {
				return nil, copyFail("column %s has a type that COPY does not support in this build", safeName(name))
			}
			out = append(out, copyCol{name, t, isKey(c)})
		}
	}
	if len(out) == 0 {
		return nil, copyFail("the table has no columns to copy")
	}
	return out, nil
}

func safeName(s string) string {
	if !identifier(s) {
		return "(unnamed)"
	}
	return `"` + s + `"`
}

func quoteName(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

type copyRun struct {
	runCtx context.Context
	t      *Transfer
	id     string
	ks     string
	table  string
	spec   CopySpec
	opts   copyOptions
	cols   []copyCol
	detail TableDetail
	req    CopyRequest
	start  time.Time
	res    CopyResult

	lastReport time.Time
	lastRows   int
}

// report prints cqlsh's progress line when the pause since the last has passed.
func (r *copyRun) report(rows int, final bool) {
	if r.req.Progress == nil {
		return
	}
	now := time.Now()
	if !final && now.Sub(r.lastReport) < r.t.lim.ReportEvery {
		return
	}
	span := now.Sub(r.lastReport).Seconds()
	if r.lastReport.IsZero() {
		span = now.Sub(r.start).Seconds()
	}
	total := now.Sub(r.start).Seconds()
	rate, avg := 0, 0
	if span > 0 {
		rate = int(float64(rows-r.lastRows) / span)
	}
	if total > 0 {
		avg = int(float64(rows) / total)
	}
	r.lastReport, r.lastRows = now, rows
	r.req.Progress(fmt.Sprintf("Processed: %d rows; Rate: %7d rows/s; Avg. rate: %7d rows/s", rows, rate, avg))
}

// ---- COPY TO ----

func (r *copyRun) to(ctx context.Context) error {
	r.res.Direction = "exported"
	names := make([]string, len(r.cols))
	for i, c := range r.cols {
		names[i] = quoteName(c.name)
	}
	q := "SELECT " + strings.Join(names, ", ") + " FROM " + quoteName(r.ks) + "." + quoteName(r.table)
	if r.opts.maxRows > 0 {
		q += " LIMIT " + strconv.Itoa(r.opts.maxRows)
	}
	first, err := r.t.m.Execute(ctx, r.id, ExecuteRequest{Statement: q, PageSize: r.opts.pageSize, Consistency: r.req.Consistency})
	if err != nil {
		return err
	}
	if first.Error != nil {
		return copyFail("the server refused the read [%d]", first.Error.Code)
	}
	src := &exportReader{r: r, page: first}
	src.w = csvWriter{comma: r.opts.delimiter, quote: r.opts.quote}
	if r.opts.header {
		src.w.record(names0(r.cols))
	}
	if r.spec.Stdio {
		var out bytes.Buffer
		if _, err := io.Copy(&out, &stdoutCap{limit: r.t.lim.MaxStdoutBytes, src: src}); err != nil {
			return src.fail(err)
		}
		r.report(r.res.Rows, true)
		r.res.Output = out.String()
		return nil
	}
	err = r.t.g.WriteGrantStream(ctx, r.spec.Token, src, r.t.lim.MaxFileBytes)
	if src.err != nil {
		return src.err
	}
	if err != nil {
		return grantError(err)
	}
	r.report(r.res.Rows, true)
	return nil
}

func names0(cols []copyCol) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.name
	}
	return out
}

// grantError turns what the files manager answers into the texts shown.
func grantError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, files.ErrTooLarge):
		return copyFail("the file is over the size limit")
	case errors.Is(err, files.ErrExists):
		return copyFail("the file already exists: choose it again and confirm replacing it")
	}
	return ErrGrant
}

// exportReader reads a table as CSV, one page at a time, as the io.Reader the
// file write pulls from.
type exportReader struct {
	r    *copyRun
	page ExecuteResult
	next bool // page is consumed, ask for the one its cursor names
	w    csvWriter
	done bool
	err  error // why the read failed, in this package's words
	rows int
}

// fail records the reason a read stopped and returns it.
func (e *exportReader) fail(err error) error {
	if e.err == nil {
		e.err = err
	}
	return e.err
}

func (e *exportReader) Read(p []byte) (int, error) {
	for e.w.buf.Len() == 0 {
		if e.done {
			return 0, io.EOF
		}
		if err := e.fill(); err != nil {
			return 0, e.fail(err)
		}
	}
	return e.w.buf.Read(p)
}

// fill turns the current page into CSV, then moves to the next.
func (e *exportReader) fill() error {
	r := e.r
	ctx := r.ctx()
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.next {
		if e.page.Cursor == "" {
			e.done = true
			return nil
		}
		p, err := r.t.m.NextPage(ctx, r.id, e.page.Cursor, 0)
		if err != nil {
			return err
		}
		if p.Error != nil {
			return copyFail("the server refused the read [%d]", p.Error.Code)
		}
		e.page = p
	}
	e.next = true
	if len(e.page.Columns) != len(r.cols) {
		return copyFail("the server answered with other columns than asked for")
	}
	for _, row := range e.page.Rows {
		if len(row) != len(r.cols) {
			return copyFail("the server answered with a row of another width")
		}
		if e.rows >= r.t.lim.MaxRows {
			return copyFail("the row limit of %d rows is reached, use MAXROWS or export in parts", r.t.lim.MaxRows)
		}
		fields := make([]string, len(row))
		for i, v := range row {
			if v == nil {
				fields[i] = r.opts.null
				continue
			}
			s, err := fieldText(r.cols[i].typ, v)
			if err != nil {
				return copyFail("a value of column %s could not be written", safeName(r.cols[i].name))
			}
			fields[i] = s
		}
		e.w.record(fields)
		e.rows++
		r.res.Rows = e.rows
	}
	r.report(e.rows, false)
	if e.page.Cursor == "" {
		e.done = true
	}
	return nil
}

// stdoutCap stops an STDOUT run at its size cap, with a message, instead of
// cutting the text short.
type stdoutCap struct {
	limit int
	src   io.Reader
	read  int
}

func (s *stdoutCap) Read(p []byte) (int, error) {
	n, err := s.src.Read(p)
	if s.read += n; s.read > s.limit {
		return 0, copyFail("the output is too large for the terminal, copy to a file instead")
	}
	return n, err
}

// ---- COPY FROM ----

// batchBytes keeps a batch well under the statement size cap.
const batchBytes = 96 << 10

func (r *copyRun) from(ctx context.Context) error {
	r.res.Direction = "imported"
	for _, c := range r.detail.Columns {
		if t, err := parseType(c.Type); err == nil && t.base == "counter" {
			return copyFail("COPY FROM does not support a table with counter columns")
		}
	}
	for _, c := range r.cols {
		if c.typ.base == "counter" {
			return copyFail("COPY FROM does not support counter columns")
		}
	}
	inList := map[string]bool{}
	for _, c := range r.cols {
		inList[c.name] = true
	}
	for _, c := range r.detail.Columns {
		if (c.Kind == "partition_key" || c.Kind == "clustering") && !inList[c.Name] {
			return copyFail("the column list must include every column of the primary key")
		}
	}
	rc, _, err := r.t.g.OpenGrant(ctx, r.spec.Token, r.t.lim.MaxFileBytes)
	if err != nil {
		return grantError(err)
	}
	defer rc.Close()
	rd := newCSVReader(rc, r.opts.delimiter, r.opts.quote, r.opts.escape, r.t.lim.MaxRecordBytes)
	head := "INSERT INTO " + quoteName(r.ks) + "." + quoteName(r.table) + " ("
	colList := func(used []int) string {
		parts := make([]string, len(used))
		for i, ci := range used {
			parts[i] = quoteName(r.cols[ci].name)
		}
		return strings.Join(parts, ", ")
	}
	var (
		batch      []string
		batchSize  int
		parseErrs  int
		insertErrs int
		dataRows   int // data rows read, after the header
		seenHeader = !r.opts.header
	)
	note := func(msg string) {
		if len(r.res.Errors) < 5 {
			r.res.Errors = append(r.res.Errors, msg)
		}
	}
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		stmt := batch[0]
		if len(batch) > 1 {
			stmt = "BEGIN UNLOGGED BATCH\n" + strings.Join(batch, ";\n") + ";\nAPPLY BATCH"
		}
		n := len(batch)
		batch, batchSize = batch[:0], 0
		res, err := r.t.m.Execute(ctx, r.id, ExecuteRequest{Statement: stmt, PageSize: 1, Consistency: r.req.Consistency, TimeoutSeconds: 60})
		if err != nil {
			return err
		}
		if res.Error != nil {
			r.res.Failed += n
			insertErrs += n
			note(fmt.Sprintf("Failed to import %d rows: the server refused the insert [%d]", n, res.Error.Code))
			if insertErrs > r.opts.maxInsertErr {
				return copyFail("too many rows were refused by the server, stopped")
			}
			return nil
		}
		r.res.Rows += n
		r.report(r.res.Rows, false)
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fields, line, err := rd.next()
		if err == io.EOF {
			break
		}
		if err == errCSVMalformed {
			parseErrs++
			r.res.Skipped++
			note(fmt.Sprintf("Failed to import 1 rows: ParseError - the row at line %d is not valid CSV", line))
			if parseErrs > r.opts.maxParseErrors {
				return copyFail("too many rows could not be read, stopped")
			}
			continue
		}
		if err == errCSVRecordTooLong {
			return copyFail("a row is longer than %d bytes (line %d), the file is not a CSV this build can read", r.t.lim.MaxRecordBytes, line)
		}
		if err != nil {
			if ce := ctx.Err(); ce != nil {
				return ce
			}
			return copyFail("the file could not be read")
		}
		if !seenHeader {
			seenHeader = true
			continue
		}
		dataRows++
		if dataRows <= r.opts.skipRows {
			r.res.Skipped++
			continue
		}
		if r.opts.maxRows >= 0 && r.res.Rows+r.res.Failed+len(batch) >= r.opts.maxRows {
			break
		}
		if r.res.Rows+len(batch) >= r.t.lim.MaxRows {
			return copyFail("the row limit of %d rows is reached, use MAXROWS or import in parts", r.t.lim.MaxRows)
		}
		if len(fields) != len(r.cols) {
			parseErrs++
			r.res.Skipped++
			note(fmt.Sprintf("Failed to import 1 rows: ParseError - line %d has %d fields, expected %d", line, len(fields), len(r.cols)))
			if parseErrs > r.opts.maxParseErrors {
				return copyFail("too many rows could not be read, stopped")
			}
			continue
		}
		used := make([]int, 0, len(fields))
		vals := make([]string, 0, len(fields))
		var rowErr string
		for i, f := range fields {
			c := r.cols[i]
			if f == r.opts.null || (f == "" && !c.typ.isText()) {
				if c.key {
					rowErr = fmt.Sprintf("column %s is part of the primary key and cannot be null", safeName(c.name))
					break
				}
				continue
			}
			lit, err := fieldLiteral(c.typ, f)
			if err != nil {
				rowErr = fmt.Sprintf("a value of column %s does not fit its type", safeName(c.name))
				break
			}
			used = append(used, i)
			vals = append(vals, lit)
		}
		if rowErr == "" && len(used) == 0 {
			rowErr = "the row has no values"
		}
		if rowErr != "" {
			parseErrs++
			r.res.Skipped++
			note(fmt.Sprintf("Failed to import 1 rows: ParseError - line %d: %s", line, rowErr))
			if parseErrs > r.opts.maxParseErrors {
				return copyFail("too many rows could not be read, stopped")
			}
			continue
		}
		stmt := head + colList(used) + ") VALUES (" + strings.Join(vals, ", ") + ")"
		if r.opts.ttl >= 0 {
			stmt += " USING TTL " + strconv.Itoa(r.opts.ttl)
		}
		if len(stmt) > r.t.m.limits.MaxStatementBytes {
			// A row that cannot go in one statement is a bad row, not the end
			// of the run.
			parseErrs++
			r.res.Skipped++
			note(fmt.Sprintf("Failed to import 1 rows: ParseError - line %d: the row is too large to send as one statement", line))
			if parseErrs > r.opts.maxParseErrors {
				return copyFail("too many rows could not be read, stopped")
			}
			continue
		}
		if len(stmt) > batchBytes {
			// Too big to share a batch: send it alone.
			if err := flush(); err != nil {
				return err
			}
			batch = append(batch, stmt)
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if batchSize+len(stmt) > batchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, stmt)
		batchSize += len(stmt)
		if len(batch) >= r.opts.maxBatch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	r.report(r.res.Rows, true)
	return nil
}

// ctx is the context of the run; the exportReader reads it through the run
// because io.Reader has none of its own.
func (r *copyRun) ctx() context.Context { return r.runCtx }
