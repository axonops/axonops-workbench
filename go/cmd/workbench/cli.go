package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"strings"
)

// The Electron build had a command line mode (custom_modules/main/argv.js,
// docs/cli.md). The Go build has none yet, but the program must not open a
// window when a script calls it with one of those arguments and waits for
// text: --version and --help are answered here, and the other commands say
// that they are not available and fail with status 2. Everything is decided
// before any window, service or lock is made, and from the arguments alone:
// nothing is read from a path or from the environment.

const (
	cliOK          = 0
	cliUnsupported = 2
)

// cliCommands are the argument names of argv.js, without the dashes.
var cliCommands = map[string]bool{
	"list-workspaces": true, "list-connections": true, "import-workspace": true, "copy-to-default": true,
	"import-connection": true, "json": true, "delete-file": true, "test-connection": true,
}

const cliHelp = `AxonOps Workbench

Usage: axonops-workbench [-v | --version] [-h | --help]

  -v, --version   print the version
  -h, --help      print this text

Without an argument the window opens. The command line mode of the Electron
build (list-workspaces, list-connections, import-workspace, import-connection,
test-connection) is not available in this build yet.
`

const cliNotAvailable = "axonops-workbench: the command line mode is not available in this build; only --version and --help are.\n"

// cliResult is what to print and the exit status.
type cliResult struct {
	stdout string
	stderr string
	code   int
}

func (r cliResult) write(stdout, stderr io.Writer) {
	_, _ = io.WriteString(stdout, r.stdout)
	_, _ = io.WriteString(stderr, r.stderr)
}

// cliCheck reports whether the arguments are a command line request, and what
// to answer. version is called only for --version.
func cliCheck(args []string, version func() string) (cliResult, bool) {
	var unsupported bool
	for _, a := range args {
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch {
		case name == "h" || name == "help":
			return cliResult{stdout: cliHelp, code: cliOK}, true
		case name == "v" || name == "version":
			return cliResult{stdout: "AxonOps Workbench " + version() + "\n", code: cliOK}, true
		case cliCommands[name]:
			unsupported = true
		}
	}
	if unsupported {
		return cliResult{stderr: cliNotAvailable, code: cliUnsupported}, true
	}
	return cliResult{}, false
}

// packageVersion is the version in the package.json the app serves to its
// pages, or "unknown".
func packageVersion() string {
	src, err := assetSource()
	if err != nil {
		return "unknown"
	}
	return versionFrom(src.fsys)
}

func versionFrom(fsys fs.FS) string {
	b, err := fs.ReadFile(fsys, "package.json")
	if err != nil {
		return "unknown"
	}
	var p struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &p) != nil || len(p.Version) == 0 || len(p.Version) > 64 || strings.ContainsAny(p.Version, "\r\n\x00") {
		return "unknown"
	}
	return p.Version
}
