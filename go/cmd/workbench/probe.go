//go:build probe

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "embed"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// This file only exists in a binary built with -tags probe. It is the Xvfb
// smoke probe: it injects probe/probe.js into every page, receives what the
// pages observed, adds what only Go can see (the windows, the files the
// round trips left), writes a results JSON and ends the run.

//go:embed probe/probe.js
var probeJS string

// probeBuild is true in a binary made with -tags probe: the shim keeps its
// diagnostics on window, which the probe pages read.
const probeBuild = true

var extraShims = map[string]string{"shim/probe.js": probeJS}

const pageHeadExtra = `<script src="/shim/probe.js"></script>`

var (
	probeResultsPath = flag.String("probe-results", "", "write the probe results JSON here and quit when both windows reported")
	probeTimeout     = flag.Duration("probe-timeout", 90*time.Second, "fail the run after this long")
	probeScenario    = flag.String("probe-scenario", "normal", "normal, logging (the renderer logs itself), fresh (the licence notice is not yet acknowledged) or webview (frames and web windows)")
	probeHold        = flag.Duration("probe-hold", 0, "keep the windows open this long after the results are written (for a screenshot)")
)

// What the first-paint path is known to hit that is not supported yet. The
// probe fails on anything else a page records (an unknown channel, a module
// that cannot be loaded, an unavailable API, an uncaught error), so a
// regression cannot hide inside the renderer's own try/catch blocks. Each
// entry is a recorded blocker; the lists are exact on purpose.
type expectation struct {
	// callErrors are prefixes of the "channel: message" entries the shim
	// records when a call is rejected. None is expected: the probe takes its
	// own refusal checks out of the list, so a real call site rejected by the
	// registry (a payload that does not decode, a window that may not call)
	// fails the run.
	callErrors      []string
	unknownChannels []string
	unresolved      []string
	// unavailable are the Node and OS calls of the renderer that are still
	// reported as unavailable. None is expected on the start-up and connect
	// path: the page asks Go (machine:id), or the Go build skips the feature.
	unavailable []string
	pageErrors  []string
	// pageErrorPrefixes match the start of a recorded page error.
	pageErrorPrefixes []string
}

var expected = map[string]expectation{
	ipc.WindowIntro: {
		// The ldrs spinner package is imported by intro.js but is not a
		// dependency in package.json (the spinner is drawn by CSS); the
		// import fails the same way in Electron.
		pageErrors: []string{"rejection: Importing a module script failed."},
	},
	ipc.WindowMain: {
		// Monaco rejects its own cancelled operations (a CancellationError)
		// when an editor is torn down while loading; nothing waits on them.
		pageErrorPrefixes: []string{"rejection: Canceled [cancel@/node_modules/monaco-editor/"},
		// The probe's own negative call.
		unknownChannels: []string{"probe:no-such-channel"},
	},
}

type check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass, fail
	Detail string `json:"detail,omitempty"`
}

type probeState struct {
	mu      sync.Mutex
	app     *application.App
	reports map[string]json.RawMessage
	checks  []check
	failed  bool
	done    chan struct{}
	once    sync.Once
}

var probe = &probeState{reports: map[string]json.RawMessage{}, done: make(chan struct{})}

// ProbeService is what the probe pages report to. It exists only in the
// probe build, and is the one service bound besides the ipc service: a probe
// binary must never be shipped (it also needs the dev tag, see
// probe_needs_dev.go).
type ProbeService struct{}

// Scenario says which scenario the run is.
func (*ProbeService) Scenario() string { return *probeScenario }

// Log prints a line from a page to the probe's standard error, for finding
// where a page stops.
func (*ProbeService) Log(window, msg string) {
	// The text comes from a page: no line breaks or escapes in the output.
	fmt.Fprintf(os.Stderr, "probe[%s]: %s\n", sanitizeLog(window), sanitizeLog(msg))
}

// Report stores what a window observed.
func (*ProbeService) Report(window, raw string) error {
	if !json.Valid([]byte(raw)) {
		return errors.New("report is not JSON")
	}
	probe.mu.Lock()
	probe.reports[window] = json.RawMessage(raw)
	both := len(probe.reports) >= 2
	probe.mu.Unlock()
	if both {
		probe.finish()
	}
	return nil
}

func installProbe(app *application.App) {
	if !flag.Parsed() {
		flag.Parse()
	}
	probe.app = app
	if *probeScenario == "webview" {
		if err := wvProbe.start(); err != nil {
			probe.add("webview.server", false, err.Error())
		}
	}
	app.RegisterService(application.NewService(&ProbeService{})) // services_test.go skips this file
	time.AfterFunc(*probeTimeout, func() {
		probe.add("probe.completed", false, "timed out waiting for both windows to report")
		probe.finish()
	})
}

func (p *probeState) add(name string, ok bool, detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := "pass"
	if !ok {
		st = "fail"
		p.failed = true
	}
	p.checks = append(p.checks, check{name, st, detail})
}

func (p *probeState) info(name, detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checks = append(p.checks, check{name, "info", detail})
}

type pageReport struct {
	Window string  `json:"window"`
	Checks []check `json:"checks"`
	Diag   struct {
		UnknownChannels   []string `json:"unknownChannels"`
		UnresolvedModules []string `json:"unresolvedModules"`
		UnavailableAPIs   []string `json:"unavailableApis"`
		ModuleErrors      []string `json:"moduleErrors"`
		PageErrors        []string `json:"pageErrors"`
		CallErrors        []string `json:"callErrors"`
		ListenerErrors    []string `json:"listenerErrors"`
		CSPViolations     []string `json:"cspViolations"`
		BlockedNav        []string `json:"blockedNavigations"`
		Bundle            string   `json:"bundle"`
		NodeCompat        bool     `json:"nodeCompat"`
	} `json:"diag"`
}

// finish runs the Go-side checks, writes the results and quits, once.
func (p *probeState) finish() {
	p.once.Do(func() {
		go func() {
			p.collect()
			p.write()
			time.Sleep(*probeHold)
			p.app.Quit()
		}()
	})
}

func (p *probeState) collect() {
	p.mu.Lock()
	reports := map[string]json.RawMessage{}
	for k, v := range p.reports {
		reports[k] = v
	}
	p.mu.Unlock()

	for _, name := range []string{ipc.WindowIntro, ipc.WindowMain} {
		raw, ok := reports[name]
		if !ok {
			p.add(name+".reported", false, "no report from the "+name+" window")
			continue
		}
		var r pageReport
		if err := json.Unmarshal(raw, &r); err != nil {
			p.add(name+".reported", false, err.Error())
			continue
		}
		p.mu.Lock()
		for _, c := range r.Checks {
			p.checks = append(p.checks, c)
			if c.Status != "pass" && c.Status != "info" {
				p.failed = true
			}
		}
		p.mu.Unlock()
		want := expected[name]
		p.checkLoader(name, r.Diag.Bundle, r.Diag.NodeCompat)
		p.unexpectedPrefix(name, "call-errors", r.Diag.CallErrors, want.callErrors)
		p.unexpected(name, "unknown-channels", r.Diag.UnknownChannels, want.unknownChannels)
		p.unexpected(name, "unresolved-modules", r.Diag.UnresolvedModules, want.unresolved)
		p.unexpected(name, "unavailable-apis", r.Diag.UnavailableAPIs, want.unavailable)
		p.unexpected(name, "module-errors", r.Diag.ModuleErrors, nil)
		var pageExtra []string
		for _, e := range r.Diag.PageErrors {
			ok := contains(want.pageErrors, e)
			for _, pre := range want.pageErrorPrefixes {
				ok = ok || strings.HasPrefix(e, pre)
			}
			if !ok {
				pageExtra = append(pageExtra, e)
			}
		}
		p.add(name+".page-errors", len(pageExtra) == 0, strings.Join(pageExtra, " | "))
		p.unexpected(name, "listener-errors", r.Diag.ListenerErrors, nil)
		// Only what the probe provoked itself may be refused by the policy or
		// the guard; a page that loses a script of its own must fail the run.
		p.onlyContaining(name, "csp-violations", r.Diag.CSPViolations, "probe-csp.invalid", "probe-frame.invalid")
		p.onlyContaining(name, "blocked-navigations", r.Diag.BlockedNav, "probe-nav.invalid")
	}

	if w, ok := probe.app.Window.GetByName(ipc.WindowMain); ok {
		p.add("go.main-window-visible", w.IsVisible(), "")
	} else {
		p.add("go.main-window-visible", false, "no main window")
	}
	_, introOpen := probe.app.Window.GetByName(ipc.WindowIntro)
	p.add("go.intro-window-closed", !introOpen, "")
	p.add("go.forged-push-seen-by-host", forgedPushes.Load() >= 1, "the page's ipc:push reached Go as an event with a sender")
	p.fileChecks()
	p.webviewChecks()
}

// checkLoader says how the page was loaded. A page that has a bundle in this
// build must have run it and must not have been given the node-compat loader;
// a build made without the bundles (no esbuild) keeps the loader and says so.
func (p *probeState) checkLoader(window, bundle string, nodeCompat bool) {
	page := map[string]string{ipc.WindowIntro: "intro.js", ipc.WindowMain: "main.js"}[window]
	if _, err := fs.Stat(bundlesFS, "bundles/"+page); err != nil {
		p.mu.Lock()
		p.checks = append(p.checks, check{window + ".loader", "info", "no bundle in this build; node-compat=" + strconv.FormatBool(nodeCompat)})
		p.mu.Unlock()
		return
	}
	p.add(window+".bundled-without-node-compat", bundle == strings.TrimSuffix(page, ".js") && !nodeCompat, "bundle="+bundle+" node-compat="+strconv.FormatBool(nodeCompat))
}

// onlyContaining fails the run on an entry that does not contain the marker
// of the probe's own request.
func (p *probeState) onlyContaining(window, what string, got []string, markers ...string) {
	var extra []string
	for _, g := range got {
		ok := false
		for _, m := range markers {
			ok = ok || strings.Contains(g, m)
		}
		if !ok {
			extra = append(extra, g)
		}
	}
	p.add(window+"."+what, len(extra) == 0, strings.Join(extra, " | "))
}

// unexpected fails the run on anything a page recorded that is not expected.
func (p *probeState) unexpected(window, what string, got, want []string) {
	var extra []string
	for _, g := range got {
		if !contains(want, g) {
			extra = append(extra, g)
		}
	}
	p.add(window+"."+what, len(extra) == 0, strings.Join(extra, " | "))
}

// unexpectedPrefix is unexpected for entries matched by prefix.
func (p *probeState) unexpectedPrefix(window, what string, got, prefixes []string) {
	var extra []string
	for _, g := range got {
		ok := false
		for _, pre := range prefixes {
			ok = ok || strings.HasPrefix(g, pre)
		}
		if !ok {
			extra = append(extra, g)
		}
	}
	p.add(window+"."+what, len(extra) == 0, strings.Join(extra, " | "))
}

// expectedErrorLine is true for a logged error that is one of the recorded
// blockers.
func expectedErrorLine(line string) bool {
	// The probe emits the push event itself to prove a page cannot forge it.
	return strings.Contains(line, "A page emitted the ipc:push event; it was ignored.")
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s || strings.HasPrefix(s, x+" (from ") {
			return true
		}
	}
	return false
}

// fileChecks looks at what the round trips left on disk.
func (p *probeState) fileChecks() {
	root := devRoot()
	logs, _ := filepath.Glob(filepath.Join(root, "data", "logging", "*"))
	found := false
	for _, f := range logs {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "probe-log-line") {
			found = true
		}
	}
	// A session log with an ERROR line means something the renderer swallowed.
	// Only meaningful when the renderer logs itself (the "logging" scenario),
	// but an error is never expected.
	var errLines []string
	rendererLogged := false
	for _, f := range logs {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, " ERROR] ") {
				errLines = append(errLines, line)
			}
			if strings.Contains(line, "Retrieve the app's configuration") {
				rendererLogged = true
			}
		}
	}
	var unexpectedErrLines []string
	for _, l := range errLines {
		if !expectedErrorLine(l) {
			unexpectedErrLines = append(unexpectedErrLines, l)
		}
	}
	p.add("go.log-has-no-error-lines", len(unexpectedErrLines) == 0, strings.Join(unexpectedErrLines, " | "))
	if *probeScenario == "logging" {
		p.add("go.renderer-logged-through-logging-channels", rendererLogged, "the renderer's own logging:init and logging:add reached the service")
	}
	if cfg, err := os.ReadFile(filepath.Join(root, "config", "app-config.cfg")); err == nil {
		p.add("go.copyright-acknowledged-persisted", strings.Contains(string(cfg), "cassandraCopyrightAcknowledged=true"), "scenario "+*probeScenario)
	}
	p.add("go.log-line-written", found, fmt.Sprintf("%d file(s) in the log folder", len(logs)))

	blobs, _ := filepath.Glob(filepath.Join(root, "internal_data", "*.blob"))
	ok := len(blobs) > 0
	for _, f := range blobs {
		if b, err := os.ReadFile(f); err != nil || strings.Contains(string(b), "probe-secret-text") {
			ok = false
		}
	}
	p.add("go.metadata-blob-is-encrypted", ok, fmt.Sprintf("%d blob(s)", len(blobs)))
}

func (p *probeState) write() {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]any{
		"result":  map[bool]string{true: "fail", false: "pass"}[p.failed],
		"checks":  p.checks,
		"reports": p.reports,
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	if *probeResultsPath != "" {
		_ = os.WriteFile(*probeResultsPath, b, 0o644)
	}
}

func probeResult() error {
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if probe.failed {
		return errors.New("probe failed; see the results file")
	}
	return nil
}
