package ipc

import (
	"strconv"
	"strings"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

// The cqlsh shell commands the Electron app ran through cqlsh. A statement is
// one of them only when its first word is: text inside a string or a comment
// further in is part of a CQL statement and goes to the cluster as it is.
//
// TRACING, CONSISTENCY, SERIAL CONSISTENCY and PAGING change what is sent with
// the statements of the session that follow, and answer in the words of
// cqlsh. The commands that need cqlsh itself (COPY, CAPTURE, SHOW, LOGIN,
// CLEAR, EXPAND, SOURCE, HELP) are answered with a fixed text instead of
// reaching the server as a syntax error. DESCRIBE and USE need the schema and
// are in group_cql_describe.go.

const (
	defaultConsistency = "LOCAL_ONE"
	defaultSerial      = "SERIAL"
	defaultPageSize    = 100

	traceAttempts = 4
	traceWait     = 150 * time.Millisecond
)

var (
	regularLevels = map[string]bool{
		"ANY": true, "ONE": true, "TWO": true, "THREE": true, "QUORUM": true, "ALL": true,
		"LOCAL_QUORUM": true, "EACH_QUORUM": true, "LOCAL_ONE": true,
	}
	serialLevels = map[string]bool{"SERIAL": true, "LOCAL_SERIAL": true}

	// unavailableShell are the commands this build cannot run.
	unavailableShell = map[string]bool{
		"COPY": true, "CAPTURE": true, "SHOW": true, "LOGIN": true, "CLEAR": true, "CLS": true,
		"EXPAND": true, "SOURCE": true, "HELP": true, "?": true,
	}
)

type shellKind int

const (
	shellNone shellKind = iota
	shellTracing
	shellConsistency
	shellSerial
	shellPaging
	shellUnavailable
)

// shellCommand is a statement read as a shell command. Bad is set when it is
// one but its arguments are not what cqlsh takes.
type shellCommand struct {
	kind shellKind
	name string // upper case, from the fixed set above
	args []string
	bad  bool
}

// parseShell reads stmt as a shell command. The second result is false for
// anything else, which is CQL.
func parseShell(stmt string) (shellCommand, bool) {
	f := strings.Fields(strings.TrimRight(strings.TrimSpace(stmt), "; \t\r\n"))
	if len(f) == 0 {
		return shellCommand{}, false
	}
	first := strings.ToUpper(f[0])
	cmd := shellCommand{name: first, args: f[1:]}
	switch {
	case first == "TRACING":
		cmd.kind = shellTracing
	case first == "CONSISTENCY":
		cmd.kind = shellConsistency
	case first == "PAGING":
		cmd.kind = shellPaging
	case first == "SERIAL":
		cmd.kind = shellSerial
		if len(f) < 2 || strings.ToUpper(f[1]) != "CONSISTENCY" {
			cmd.bad = true
			return cmd, true
		}
		cmd.args = f[2:]
	case unavailableShell[first]:
		cmd.kind = shellUnavailable
		return cmd, true
	default:
		return shellCommand{}, false
	}
	if len(cmd.args) > 1 {
		cmd.bad = true
	}
	return cmd, true
}

// shellText is what a refused command says. It carries nothing of the input.
func shellText(name string) string {
	return name + " is not available in this build [unsupported]"
}

// apply runs a command on the session and returns what cqlsh would print.
// The caller holds the lock that guards s.
func (s *cqlSession) apply(c shellCommand) string {
	improper := "Improper " + c.name + " command."
	if c.name == "SERIAL" {
		improper = "Improper SERIAL CONSISTENCY command."
	}
	if c.bad {
		return improper
	}
	arg := ""
	if len(c.args) == 1 {
		arg = strings.ToUpper(c.args[0])
	}
	switch c.kind {
	case shellTracing:
		switch arg {
		case "":
			if s.tracing {
				return "Tracing is currently enabled."
			}
			return "Tracing is currently disabled."
		case "ON":
			s.tracing = true
			return "Now Tracing is enabled"
		case "OFF":
			s.tracing = false
			return "Disabled Tracing."
		}
	case shellConsistency:
		if arg == "" {
			return "Current consistency level is " + orDefault(s.consistency, defaultConsistency) + "."
		}
		if regularLevels[arg] {
			s.consistency = arg
			return "Consistency level set to " + arg + "."
		}
	case shellSerial:
		if arg == "" {
			return "Current serial consistency level is " + orDefault(s.serial, defaultSerial) + "."
		}
		if serialLevels[arg] {
			s.serial = arg
			return "Serial consistency level set to " + arg + "."
		}
	case shellPaging:
		switch arg {
		case "":
			if s.pagingOff {
				return "Query paging is currently disabled."
			}
			return "Query paging is currently enabled.\nPage size: " + strconv.Itoa(s.pageSize)
		case "ON":
			s.pagingOff = false
			if s.pageSize < 1 || s.pageSize >= cqlMaxPageSize {
				s.pageSize = defaultPageSize
			}
			return "Now Query paging is enabled\nPage size: " + strconv.Itoa(s.pageSize)
		case "OFF":
			s.pagingOff, s.pageSize = true, cqlMaxPageSize
			return "Disabled Query paging."
		}
		if n, err := strconv.Atoi(arg); err == nil && n >= 1 && n <= cqlMaxPageSize {
			s.pagingOff, s.pageSize = false, n
			return "Page size: " + strconv.Itoa(n)
		}
	}
	return improper
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

func shellOutput(stmt string, c shellCommand, msg string) cqlOutput {
	id, second, third := tokens(stmt)
	out := cqlOutput{Identifier: id, SecondToken: second, ThirdToken: third, AllCompleted: true}
	if c.kind == shellUnavailable {
		out.SecondToken, out.ThirdToken = "", "" // what follows may be a path or a password
		out.Error = msg
		return out
	}
	out.Success = true
	out.Data = &cqlOutData{Rows: []orderedRow{}, Message: msg}
	return out
}

// traceOutput is the trace of a statement as a table under its result.
func traceOutput(t cqlai.Trace, err error) cqlOutput {
	out := cqlOutput{Success: true, Identifier: "TRACE", AllCompleted: true}
	if err != nil || len(t.Rows) == 0 || len(t.Headers) == 0 {
		out.Data = &cqlOutData{Rows: []orderedRow{}, Message: "No trace was recorded for this statement."}
		return out
	}
	cols := make([]cqlai.Column, len(t.Headers))
	for i, h := range t.Headers {
		cols[i] = cqlai.Column{Name: h}
	}
	rows := make([]orderedRow, 0, len(t.Rows))
	for _, r := range t.Rows {
		if len(r) != len(cols) {
			continue
		}
		vals := make([]any, len(r))
		for i, v := range r {
			vals[i] = v
		}
		rows = append(rows, orderedRow{cols: cols, vals: vals})
	}
	out.Data = &cqlOutData{Rows: rows}
	return out
}
