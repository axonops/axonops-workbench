package ipc

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

// DESCRIBE and USE, the two cqlsh commands that need the schema. They are
// answered here from what the cqlai service can read (the keyspace and object
// lists and the CREATE statements of pty:cql-desc) and never sent to the
// cluster, which has no DESCRIBE grammar in this path. What the service cannot
// produce is answered with a fixed text, not a syntax error from the server.
//
// A statement is one of them only when its first word is: DESCRIBE inside a
// string or after another word is part of a CQL statement. Comments around a
// command are skipped, as cqlsh does.

const (
	maxSchemaTokens = 64
	maxNameLen      = 64
	// maxDescribeBytes bounds one answer; the DDL itself is capped by the service.
	maxDescribeBytes = 1 << 20
	// maxDescribeKeyspaces bounds the per-keyspace reads of a listing across
	// the cluster.
	maxDescribeKeyspaces = 200
	describeTimeout      = 90 * time.Second
	listWidth            = 80
	// invalidCode is the code of an InvalidRequest, which cqlsh's own
	// "not found" answers stand in for.
	invalidCode = 8704

	clusterQuery = "SELECT cluster_name, partitioner FROM system.local"
)

type tokKind int

const (
	tokWord   tokKind = iota // letters, digits, underscore
	tokQuoted                // "identifier"
	tokString                // 'text'
	tokPunct                 // any other single character
)

type cqlTok struct {
	text string
	kind tokKind
}

// lexCQL splits the start of a statement into words, quoted identifiers,
// strings and single characters, dropping comments. It stops after max tokens
// (more is then true) and at an unterminated quote or comment (bad).
func lexCQL(s string, max int) (toks []cqlTok, more, bad bool) {
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
			continue
		case c == '-' && strings.HasPrefix(s[i:], "--"), c == '/' && strings.HasPrefix(s[i:], "//"):
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return toks, false, false
			}
			i += j + 1
			continue
		case c == '/' && strings.HasPrefix(s[i:], "/*"):
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return toks, false, true
			}
			i += j + 4
			continue
		}
		if len(toks) >= max {
			return toks, true, false
		}
		switch {
		case c == '"' || c == '\'':
			var b strings.Builder
			j := i + 1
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
				return toks, false, true
			}
			kind := tokQuoted
			if c == '\'' {
				kind = tokString
			}
			toks = append(toks, cqlTok{b.String(), kind})
			i = j
		case isWordByte(c):
			j := i
			for j < len(s) && isWordByte(s[j]) {
				j++
			}
			toks = append(toks, cqlTok{s[i:j], tokWord})
			i = j
		default:
			_, n := utf8.DecodeRuneInString(s[i:])
			toks = append(toks, cqlTok{s[i : i+n], tokPunct})
			i += n
		}
	}
	return toks, false, false
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

type schemaVerb int

const (
	verbUse schemaVerb = iota
	verbDescribe
)

type descTarget int

const (
	descCluster descTarget = iota
	descSchema
	descKeyspaces
	descKeyspace
	descTables
	descTable
	descTypes
	descType
	descFunctions
	descFunction
	descAggregates
	descAggregate
	descIndexes
	descIndex
	descViews
	descView
	descAny // DESCRIBE name
)

// schemaCommand is a statement read as USE or DESCRIBE. Bad is set when it is
// one but is not formed as cqlsh takes it; Unavailable names what this build
// cannot describe.
type schemaCommand struct {
	verb        schemaVerb
	target      descTarget
	keyspace    string
	name        string
	qualified   bool
	hasName     bool
	bad         bool
	unavailable string
}

// parseSchema reads stmt as USE or DESCRIBE. The second result is false for
// anything else, which goes on to the shell commands and to CQL.
func parseSchema(stmt string) (schemaCommand, bool) {
	toks, more, bad := lexCQL(stmt, maxSchemaTokens)
	if len(toks) == 0 || toks[0].kind != tokWord {
		return schemaCommand{}, false
	}
	var c schemaCommand
	switch strings.ToUpper(toks[0].text) {
	case "USE":
		c.verb = verbUse
	case "DESCRIBE", "DESC":
		c.verb = verbDescribe
	default:
		return schemaCommand{}, false
	}
	if bad || more {
		c.bad = true
		return c, true
	}
	p := &schemaParser{toks: toks[1:]}
	if c.verb == verbUse {
		if !p.name(&c) || c.qualified || !p.end() {
			c.bad = true
		}
		return c, true
	}
	p.describe(&c)
	return c, true
}

type schemaParser struct {
	toks []cqlTok
	pos  int
}

func (p *schemaParser) peek() (cqlTok, bool) {
	if p.pos < len(p.toks) {
		return p.toks[p.pos], true
	}
	return cqlTok{}, false
}

func (p *schemaParser) word() string {
	if t, ok := p.peek(); ok && t.kind == tokWord {
		return strings.ToUpper(t.text)
	}
	return ""
}

// end reports whether only an optional semicolon is left.
func (p *schemaParser) end() bool {
	if t, ok := p.peek(); ok && t.kind == tokPunct && t.text == ";" {
		p.pos++
	}
	return p.pos >= len(p.toks)
}

func (p *schemaParser) ident() (string, bool) {
	t, ok := p.peek()
	if !ok || (t.kind != tokWord && t.kind != tokQuoted) {
		return "", false
	}
	p.pos++
	if !printableName(t.text) {
		return "", false
	}
	if t.kind == tokWord {
		return strings.ToLower(t.text), true
	}
	return t.text, true
}

// name reads [keyspace.]name into c.
func (p *schemaParser) name(c *schemaCommand) bool {
	first, ok := p.ident()
	if !ok {
		return false
	}
	c.hasName, c.name = true, first
	if t, ok := p.peek(); ok && t.kind == tokPunct && t.text == "." {
		p.pos++
		second, ok := p.ident()
		if !ok {
			return false
		}
		c.keyspace, c.name, c.qualified = first, second, true
	}
	return true
}

func printableName(s string) bool {
	if s == "" || len(s) > maxNameLen || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

var (
	listTargets = map[string]descTarget{
		"CLUSTER": descCluster, "SCHEMA": descSchema, "KEYSPACES": descKeyspaces, "TABLES": descTables,
		"TYPES": descTypes, "FUNCTIONS": descFunctions, "AGGREGATES": descAggregates, "INDEXES": descIndexes,
	}
	oneTargets = map[string]descTarget{
		"KEYSPACE": descKeyspace, "TABLE": descTable, "TYPE": descType, "FUNCTION": descFunction,
		"AGGREGATE": descAggregate, "INDEX": descIndex,
	}
	// refusedTargets are what the cqlai API has no way to produce.
	refusedTargets = map[string]bool{
		"FULL": true, "ONLY": true, "TRIGGER": true, "TRIGGERS": true, "COLUMN": true, "COLUMNS": true,
	}
)

func (p *schemaParser) describe(c *schemaCommand) {
	w := p.word()
	if t, ok := listTargets[w]; ok {
		p.pos++
		c.target = t
		p.finish(c)
		return
	}
	if t, ok := oneTargets[w]; ok {
		p.pos++
		c.target = t
		// The keyspace is optional: without it the current one is described.
		if next, more := p.peek(); t == descKeyspace && (!more || (next.kind == tokPunct && next.text == ";")) {
			p.finish(c)
			return
		}
		p.finishNamed(c)
		return
	}
	switch {
	case refusedTargets[w]:
		c.unavailable = "DESCRIBE " + w
	case w == "MATERIALIZED":
		p.pos++
		switch p.word() {
		case "VIEWS":
			p.pos++
			c.target = descViews
			p.finish(c)
		case "VIEW":
			p.pos++
			c.target = descView
			p.finishNamed(c)
		default:
			c.bad = true
		}
	default:
		if !p.bareName(c) {
			c.bad = true
		}
	}
}

// bareName reads DESCRIBE [keyspace.]name, which cqlsh resolves itself.
func (p *schemaParser) bareName(c *schemaCommand) bool {
	c.target = descAny
	if !p.name(c) {
		return false
	}
	p.finish(c)
	return true
}

func (p *schemaParser) finishNamed(c *schemaCommand) {
	if !p.name(c) {
		c.bad = true
		return
	}
	p.finish(c)
}

// finish closes a command. WITH INTERNALS and the like are what this build
// cannot describe; anything else after the command is improper.
func (p *schemaParser) finish(c *schemaCommand) {
	if c.bad || p.end() {
		return
	}
	if p.word() == "WITH" {
		c.unavailable = "DESCRIBE WITH"
		return
	}
	c.bad = true
}

// ---- answers ----

func schemaOutput(stmt string) cqlOutput {
	id, second, third := tokens(stmt)
	return cqlOutput{Identifier: id, SecondToken: second, ThirdToken: third, AllCompleted: true}
}

func messageOutput(stmt, msg string) cqlOutput {
	out := schemaOutput(stmt)
	out.Success = true
	out.Data = &cqlOutData{Rows: []orderedRow{}, Message: capText(msg)}
	return out
}

func notFoundOutput(stmt, msg string) cqlOutput {
	out := schemaOutput(stmt)
	out.Error, out.Code = msg, invalidCode
	return out
}

func capText(s string) string {
	if len(s) <= maxDescribeBytes {
		return s
	}
	s = s[:maxDescribeBytes]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "\n-- output cut off"
}

// columnize lays names out in rows no wider than listWidth, as cqlsh does.
func columnize(names []string) string {
	if len(names) == 0 {
		return ""
	}
	width := 0
	for _, n := range names {
		width = max(width, len(n))
	}
	width += 2
	per := max(1, listWidth/width)
	var b strings.Builder
	for i, n := range names {
		b.WriteString(n)
		switch {
		case i == len(names)-1:
		case (i+1)%per == 0:
			b.WriteByte('\n')
		default:
			b.WriteString(strings.Repeat(" ", width-len(n)))
		}
	}
	return b.String()
}

func quoteName(s string) string { return "'" + s + "'" }

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// schemaCommand answers USE and DESCRIBE.
func (h *cqlHandlers) schemaCommand(ctx context.Context, c Call, p commandPayload, stmt string, sc schemaCommand) (Result, error) {
	reply := func(o cqlOutput) (Result, error) {
		return dataAnswer(p.ID, dataReply{Output: o, BlockID: p.BlockID}), nil
	}
	s, ok := h.session(c, p.ID)
	if !ok {
		return reply(failedOutput(stmt, cqlai.ErrNotFound))
	}
	if sc.bad {
		name := "DESCRIBE"
		if sc.verb == verbUse {
			name = "USE"
		}
		return reply(messageOutput(stmt, "Improper "+name+" command."))
	}
	if sc.unavailable != "" {
		out := schemaOutput(stmt)
		out.SecondToken, out.ThirdToken = "", ""
		out.Error, out.Code = shellText(sc.unavailable), invalidCode
		return reply(out)
	}
	ctx, cancel := context.WithTimeout(ctx, describeTimeout)
	defer cancel()
	d := &describer{h: h, ctx: ctx, id: s.id, stmt: stmt, current: s.keyspace}
	if sc.verb == verbUse {
		out := d.use(sc)
		if out.Success {
			h.mu.Lock()
			if live := h.sessions[cqlKey{c.Window, p.ID}]; live != nil && live.id == s.id {
				live.keyspace = sc.name
			}
			h.mu.Unlock()
		}
		return reply(out)
	}
	return reply(d.describe(sc))
}

// describer holds what one DESCRIBE or USE needs.
type describer struct {
	h       *cqlHandlers
	ctx     context.Context
	id      string
	stmt    string
	current string
}

func (d *describer) fail(err error) cqlOutput { return failedOutput(d.stmt, err) }

func (d *describer) text(msg string) cqlOutput { return messageOutput(d.stmt, msg) }

func (d *describer) missing(msg string) cqlOutput { return notFoundOutput(d.stmt, msg) }

const noKeyspaceText = "No keyspace specified and no current keyspace"

func plainIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isWordByte(s[i]) {
			return false
		}
	}
	return true
}

// keyspaceExists reads the keyspace list. A name the service would refuse is
// not asked for.
func (d *describer) keyspaceExists(name string) (bool, error) {
	if !plainIdent(name) {
		return false, nil
	}
	kss, err := d.h.cql.Keyspaces(d.ctx, d.id)
	if err != nil {
		return false, err
	}
	for _, k := range kss {
		if k.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (d *describer) use(sc schemaCommand) cqlOutput {
	ok, err := d.keyspaceExists(sc.name)
	if err != nil {
		return d.fail(err)
	}
	if !ok {
		return d.missing("Keyspace " + quoteName(sc.name) + " does not exist")
	}
	if err := d.h.cql.UseKeyspace(d.ctx, d.id, sc.name); err != nil {
		return d.fail(err)
	}
	out := schemaOutput(d.stmt)
	out.Success = true
	out.Data = &cqlOutData{Rows: []orderedRow{}}
	return out
}

// kindOf is the service's name for what a target lists or describes.
var kindOf = map[descTarget]string{
	descTables: "tables", descTable: "tables",
	descTypes: "types", descType: "types",
	descFunctions: "functions", descFunction: "functions",
	descAggregates: "aggregates", descAggregate: "aggregates",
	descIndexes: "indexes", descIndex: "indexes",
	descViews: "views", descView: "views",
}

func (d *describer) describe(sc schemaCommand) cqlOutput {
	switch sc.target {
	case descCluster:
		return d.cluster()
	case descSchema:
		return d.ddl("cluster", "", "")
	case descKeyspaces:
		kss, err := d.h.cql.Keyspaces(d.ctx, d.id)
		if err != nil {
			return d.fail(err)
		}
		names := make([]string, 0, len(kss))
		for _, k := range kss {
			names = append(names, k.Name)
		}
		return d.text(columnize(sortedCopy(names)))
	case descKeyspace:
		ks := sc.name
		if !sc.hasName {
			if d.current == "" {
				return d.missing(noKeyspaceText)
			}
			ks = d.current
		}
		return d.keyspace(ks)
	case descTables, descTypes, descFunctions, descAggregates, descIndexes, descViews:
		return d.list(sc.target)
	case descAny:
		return d.any(sc)
	}
	return d.object(sc)
}

func (d *describer) cluster() cqlOutput {
	res, err := d.h.cql.Execute(d.ctx, d.id, cqlai.ExecuteRequest{Statement: clusterQuery, PageSize: 1})
	if err != nil {
		return d.fail(err)
	}
	if res.Error != nil || len(res.Rows) == 0 || len(res.Rows[0]) != len(res.Columns) {
		return d.fail(cqlai.ErrExecute)
	}
	var name, partitioner string
	for i, col := range res.Columns {
		v, _ := res.Rows[0][i].(string)
		switch col.Name {
		case "cluster_name":
			name = v
		case "partitioner":
			partitioner = v
		}
	}
	if i := strings.LastIndexByte(partitioner, '.'); i >= 0 {
		partitioner = partitioner[i+1:]
	}
	if len(name) > 256 || !utf8.ValidString(name) {
		name = ""
	}
	return d.text("Cluster: " + name + "\nPartitioner: " + partitioner)
}

func (d *describer) ddl(kind, ks, name string) cqlOutput {
	text, err := d.h.cql.DDL(d.ctx, d.id, kind, ks, name)
	if err != nil {
		return d.fail(err)
	}
	return d.text(strings.TrimRight(text, "\n"))
}

func (d *describer) keyspace(ks string) cqlOutput {
	ok, err := d.keyspaceExists(ks)
	if err != nil {
		return d.fail(err)
	}
	if !ok {
		return d.missing(quoteName(ks) + " not found in keyspaces")
	}
	return d.ddl("keyspace", ks, "")
}

// names reads what a keyspace holds of one kind.
func (d *describer) names(kind, ks string) ([]string, error) {
	if kind == "tables" {
		ts, err := d.h.cql.Tables(d.ctx, d.id, ks)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(ts))
		for _, t := range ts {
			out = append(out, t.Name)
		}
		return sortedCopy(out), nil
	}
	objs, err := d.h.cql.Objects(d.ctx, d.id, ks)
	if err != nil {
		return nil, err
	}
	return sortedCopy(objs[kind]), nil
}

// list answers the plural forms: one keyspace's names when a keyspace is
// current, every keyspace's under its own heading otherwise.
func (d *describer) list(target descTarget) cqlOutput {
	kind := kindOf[target]
	if d.current != "" {
		names, err := d.names(kind, d.current)
		if err != nil {
			return d.fail(err)
		}
		return d.text(columnize(names))
	}
	kss, err := d.h.cql.Keyspaces(d.ctx, d.id)
	if err != nil {
		return d.fail(err)
	}
	all := make([]string, 0, len(kss))
	for _, k := range kss {
		if plainIdent(k.Name) {
			all = append(all, k.Name)
		}
	}
	sort.Strings(all)
	var b strings.Builder
	for i, ks := range all {
		if i >= maxDescribeKeyspaces {
			b.WriteString("\n-- more keyspaces than are listed here")
			break
		}
		names, err := d.names(kind, ks)
		if err != nil {
			return d.fail(err)
		}
		body := columnize(names)
		if body == "" {
			body = "<empty>"
		}
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Keyspace " + ks + "\n" + strings.Repeat("-", len("Keyspace "+ks)) + "\n" + body)
		if b.Len() > maxDescribeBytes {
			break
		}
	}
	return d.text(b.String())
}

// resolve gives the keyspace an object name is looked up in.
func (d *describer) resolve(sc schemaCommand) (string, *cqlOutput) {
	if sc.qualified {
		ok, err := d.keyspaceExists(sc.keyspace)
		if err != nil {
			o := d.fail(err)
			return "", &o
		}
		if !ok {
			o := d.missing(quoteName(sc.keyspace) + " not found in keyspaces")
			return "", &o
		}
		return sc.keyspace, nil
	}
	if d.current == "" {
		o := d.missing(noKeyspaceText)
		return "", &o
	}
	return d.current, nil
}

func (d *describer) has(kind, ks, name string) (bool, error) {
	if !plainIdent(name) {
		return false, nil
	}
	names, err := d.names(kind, ks)
	if err != nil {
		return false, err
	}
	for _, n := range names {
		if n == name {
			return true, nil
		}
	}
	return false, nil
}

func (d *describer) object(sc schemaCommand) cqlOutput {
	ks, out := d.resolve(sc)
	if out != nil {
		return *out
	}
	kind := kindOf[sc.target]
	ok, err := d.has(kind, ks, sc.name)
	if err != nil {
		return d.fail(err)
	}
	if !ok {
		return d.missing(quoteName(sc.name) + " not found in keyspace " + quoteName(ks))
	}
	return d.ddl(kind, ks, sc.name)
}

// any is DESCRIBE name: a keyspace, or a table, index or view of the current
// or the named keyspace.
func (d *describer) any(sc schemaCommand) cqlOutput {
	if !sc.qualified {
		ok, err := d.keyspaceExists(sc.name)
		if err != nil {
			return d.fail(err)
		}
		if ok {
			return d.ddl("keyspace", sc.name, "")
		}
	}
	ks, out := d.resolve(sc)
	if out != nil {
		if !sc.qualified {
			return d.missing(quoteName(sc.name) + " not found in keyspaces")
		}
		return *out
	}
	for _, kind := range []string{"tables", "indexes", "views"} {
		ok, err := d.has(kind, ks, sc.name)
		if err != nil {
			return d.fail(err)
		}
		if ok {
			return d.ddl(kind, ks, sc.name)
		}
	}
	return d.missing(quoteName(sc.name) + " not found in keyspace " + quoteName(ks))
}
