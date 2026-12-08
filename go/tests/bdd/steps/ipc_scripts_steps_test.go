//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/docker"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/scripts"
)

// scriptsState holds what a scenario made for the program channels.
type scriptsState struct {
	dir      string
	answer   int // the button the confirmation box is answered with
	answered []string
	runs     []json.RawMessage // every answer of a run or a list, as text
	paths    map[string]string // program name to its path
}

// confirmHost answers the native box as the scenario says.
type confirmHost struct {
	quietHost
	st *scriptsState
}

func (h confirmHost) ShowMessageBox(_ string, box ipc.MessageBox, onClose func(int)) error {
	// The safe button comes first; Allow is the second.
	if len(box.Buttons) != 2 || box.Buttons[0] != "Cancel" || box.Buttons[1] != "Allow" {
		return errors.New("the box has unexpected buttons")
	}
	h.st.answered = append(h.st.answered, box.Message)
	onClose(h.st.answer)
	return nil
}

func (w *world) scriptsLayer(limits string) error {
	if runtime.GOOS == "windows" {
		return godog.ErrSkip
	}
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	specs := files.DefaultRoots("linux", true, "", w.dir, "", filepath.Join(w.dir, "temp"))
	mgr, err := files.NewManager(specs, files.WithDialogs(&w.cu.pick))
	if err != nil {
		return err
	}
	cfgDir := filepath.Dir(w.cfgPath)
	opts := []scripts.Option{
		scripts.WithDir(cfgDir),
		scripts.WithFiles(mgr),
		scripts.WithGuard(func(dir string) bool {
			return docker.InsideRoots(runtime.GOOS, append(mgr.RootDirs(), cfgDir), dir)
		}),
		scripts.WithConfirm(ipc.NewConfirmer(confirmHost{st: &w.sx})),
	}
	if limits != "" {
		var ms, n int64
		if _, err := fmt.Sscanf(limits, "%d %d", &ms, &n); err != nil {
			return err
		}
		opts = append(opts, scripts.WithLimits(time.Duration(ms)*time.Millisecond, 0, n))
	}
	w.sx.answer = 1
	deps := &ipc.Deps{
		Host:    confirmHost{st: &w.sx},
		Files:   files.NewService(mgr),
		Scripts: scripts.NewService(scripts.NewManager(opts...)),
	}
	reg, err := ipc.NewRegistry(deps)
	if err != nil {
		return err
	}
	s := &w.ip
	s.fileMgr = mgr
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) programsFolder() (string, error) {
	if w.sx.dir != "" {
		return w.sx.dir, nil
	}
	d, err := os.MkdirTemp("", "programs-*")
	if err != nil {
		return "", err
	}
	if d, err = filepath.EvalSymlinks(d); err != nil {
		return "", err
	}
	w.onCleanup(func() { _ = os.RemoveAll(d) })
	w.sx.dir = d
	return d, nil
}

func (w *world) writeProgram(dir, name, body string, mode os.FileMode) error {
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), mode); err != nil {
		return err
	}
	if w.sx.paths == nil {
		w.sx.paths = map[string]string{}
	}
	w.sx.paths[name] = p
	return os.Chmod(p, mode)
}

func (w *world) aProgramWithTheBody(name string, body *godog.DocString) error {
	d, err := w.programsFolder()
	if err != nil {
		return err
	}
	return w.writeProgram(d, name, body.Content, 0o755)
}

func (w *world) aProgramInTheFilesRoots(name string, body *godog.DocString) error {
	roots := w.ip.fileMgr.RootDirs()
	if len(roots) == 0 {
		return errors.New("no files root")
	}
	if err := os.MkdirAll(roots[0], 0o755); err != nil {
		return err
	}
	d := filepath.Join(roots[0], "programs")
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if _, err := w.programsFolder(); err != nil {
		return err
	}
	if err := w.writeProgram(d, name, body.Content, 0o755); err != nil {
		return err
	}
	return nil
}

func (w *world) theProgramLosesItsExecutePermission(name string) error {
	return os.Chmod(w.sx.paths[name], 0o644)
}

func (w *world) theProgramIsRewritten(name string, body *godog.DocString) error {
	return w.writeProgram(filepath.Dir(w.sx.paths[name]), name, body.Content, 0o755)
}

func (w *world) theMainWindowPicksTheProgram(name string) error {
	p, ok := w.sx.paths[name]
	if !ok {
		return fmt.Errorf("no program %q", name)
	}
	w.cu.pick.next = p
	if err := w.ipcCall("main", "sends", ipc.DialogCreate, `{"id":"pick1","properties":["openFile"]}`, false); err != nil {
		return err
	}
	for _, r := range w.ip.replies {
		if gs, ok := r.Payload.([]files.Grant); ok && len(gs) == 1 {
			w.cu.token = gs[0].Token
			return nil
		}
	}
	return errors.New("the dialog gave no grant")
}

func scriptsPayload(m map[string]any) string {
	m["workspaceID"], m["connectionID"] = "w1", "c1"
	b, _ := json.Marshal(m)
	return string(b)
}

func (w *world) remember() {
	if w.ip.err == nil && w.ip.value != nil {
		b, _ := json.Marshal(w.ip.value)
		w.sx.runs = append(w.sx.runs, b)
	}
}

func (w *world) theMainWindowAddsThePickedProgram(phase, conn string) error {
	p := scriptsPayload(map[string]any{"phase": phase, "grant": w.cu.token})
	err := w.ipcCall("main", "invokes", ipc.ScriptsAdd, p, false)
	w.remember()
	return err
}

func (w *world) theConfirmationWillBeAnsweredWith(answer string) error {
	w.sx.answer = map[string]int{"allow": 1, "cancel": 0}[answer]
	return nil
}

func (w *world) theMainWindowEnablesThePrograms(conn string) error {
	p := scriptsPayload(map[string]any{"enabled": true})
	err := w.ipcCall("main", "invokes", ipc.ScriptsEnable, p, false)
	w.remember()
	return err
}

func (w *world) theMainWindowRunsThePrograms(phase, conn string) error {
	p := scriptsPayload(map[string]any{"phase": phase})
	err := w.ipcCall("main", "invokes", ipc.ScriptsRun, p, false)
	w.remember()
	return err
}

func (w *world) theMainWindowListsThePrograms(conn string) error {
	err := w.ipcCall("main", "invokes", ipc.ScriptsList, scriptsPayload(map[string]any{}), false)
	w.remember()
	return err
}

func (w *world) theProgramIsApprovedAndEnabled(name, phase, conn string) error {
	if err := w.theMainWindowPicksTheProgram(name); err != nil {
		return err
	}
	if err := w.theMainWindowAddsThePickedProgram(phase, conn); err != nil {
		return err
	}
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	w.sx.answer = 1
	if err := w.theMainWindowEnablesThePrograms(conn); err != nil {
		return err
	}
	return w.theProgramsAre("enabled")
}

func (w *world) lastValue(into any) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	b, _ := json.Marshal(w.ip.value)
	return json.Unmarshal(b, into)
}

func (w *world) theProgramsAre(state string) error {
	var cfg scripts.Config
	if err := w.lastValue(&cfg); err != nil {
		return err
	}
	if cfg.Enabled != (state == "enabled") {
		return fmt.Errorf("the programs are enabled=%v, want %s", cfg.Enabled, state)
	}
	return nil
}

func (w *world) theConnectionHasNoPrograms() error {
	var cfg scripts.Config
	if err := w.lastValue(&cfg); err != nil {
		return err
	}
	if len(cfg.Pre)+len(cfg.Post) != 0 {
		return fmt.Errorf("the connection has programs: %+v", cfg)
	}
	return nil
}

func (w *world) runReply() (map[string]any, error) {
	var m map[string]any
	if err := w.lastValue(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func (w *world) theRunSucceeded(n int) error {
	m, err := w.runReply()
	if err != nil {
		return err
	}
	if m["ok"] != true || int(m["ran"].(float64)) != n {
		return fmt.Errorf("the run answer is %v, want ok with %d", m, n)
	}
	return nil
}

func (w *world) theRunFailedWithTheCode(code string) error {
	m, err := w.runReply()
	if err != nil {
		return err
	}
	if m["ok"] == true || m["code"] != code {
		return fmt.Errorf("the run answer is %v, want the code %q", m, code)
	}
	return nil
}

func (w *world) theRunFailedAt(i, n, status int) error {
	m, err := w.runReply()
	if err != nil {
		return err
	}
	get := func(k string) int { f, _ := m[k].(float64); return int(f) }
	if get("index") != i || get("count") != n || get("status") != status {
		return fmt.Errorf("the run answer is %v", m)
	}
	return nil
}

func (w *world) theMarker(name, state string) error {
	_, err := os.Stat(filepath.Join(w.sx.dir, name))
	if (err == nil) != (state == "exists") {
		return fmt.Errorf("the marker %q: %s is not true (%v)", name, state, err)
	}
	return nil
}

func (w *world) theAnswersHoldNeitherAPathNorOutput() error {
	if len(w.sx.runs) == 0 {
		return errors.New("no answer was kept")
	}
	for _, r := range w.sx.runs {
		for _, bad := range []string{w.sx.dir, w.dir, "secret-output", string(filepath.Separator) + "tmp"} {
			if bad != "" && strings.Contains(string(r), bad) {
				return fmt.Errorf("an answer holds %q: %s", bad, r)
			}
		}
	}
	// What the person was asked names programs, not folders.
	for _, m := range w.sx.answered {
		if strings.Contains(m, w.sx.dir) {
			return errors.New("the confirmation text holds a path")
		}
	}
	return nil
}

func (w *world) theEnvironmentVariableIsSet(name string) error {
	old, had := os.LookupEnv(name)
	if err := os.Setenv(name, "hunter2"); err != nil {
		return err
	}
	w.onCleanup(func() {
		if had {
			_ = os.Setenv(name, old)
		} else {
			_ = os.Unsetenv(name)
		}
	})
	return nil
}

func (w *world) theProgramsEnvironmentLacks(name string) error {
	b, err := os.ReadFile(filepath.Join(w.sx.dir, "environment.txt"))
	if err != nil {
		return err
	}
	if strings.Contains(string(b), name) || strings.Contains(string(b), "hunter2") {
		return fmt.Errorf("the program saw %s", name)
	}
	if !strings.Contains(string(b), "PATH=") {
		return errors.New("the program has no PATH")
	}
	return nil
}

func (w *world) theCallIsRefusedWithTheText(text string) error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if w.ip.err == nil || !strings.Contains(w.ip.err.Error(), text) {
		return fmt.Errorf("expected a refusal with %q, got %v", text, w.ip.err)
	}
	if w.sx.dir != "" && strings.Contains(w.ip.err.Error(), w.sx.dir) {
		return errors.New("the refusal holds a path")
	}
	return nil
}

func registerIPCScripts(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over the real files and scripts services(?: with a time limit of (\d+) milliseconds and an output limit of (\d+) bytes)?$`, func(ms, n string) error {
		if ms == "" {
			return w.scriptsLayer("")
		}
		return w.scriptsLayer(ms + " " + n)
	})
	sc.Step(`^a program "([^"]*)" with the body:$`, w.aProgramWithTheBody)
	sc.Step(`^a program "([^"]*)" in the files roots with the body:$`, w.aProgramInTheFilesRoots)
	sc.Step(`^the program "([^"]*)" loses its execute permission$`, w.theProgramLosesItsExecutePermission)
	sc.Step(`^the program "([^"]*)" is rewritten with the body:$`, w.theProgramIsRewritten)
	sc.Step(`^the main window picks the program "([^"]*)"$`, w.theMainWindowPicksTheProgram)
	sc.Step(`^the main window adds the picked program to the "(pre|post)" phase of connection "([^"]*)"$`, w.theMainWindowAddsThePickedProgram)
	sc.Step(`^the confirmation box will be answered with "(allow|cancel)"$`, w.theConfirmationWillBeAnsweredWith)
	sc.Step(`^the main window enables the programs of connection "([^"]*)"$`, w.theMainWindowEnablesThePrograms)
	sc.Step(`^the main window runs the "(pre|post)" programs of connection "([^"]*)"$`, w.theMainWindowRunsThePrograms)
	sc.Step(`^the main window lists the programs of connection "([^"]*)"$`, w.theMainWindowListsThePrograms)
	sc.Step(`^the program "([^"]*)" is approved and enabled for the "(pre|post)" phase of connection "([^"]*)"$`, w.theProgramIsApprovedAndEnabled)
	sc.Step(`^the programs are (enabled|not enabled)$`, w.theProgramsAre)
	sc.Step(`^the connection has no programs$`, w.theConnectionHasNoPrograms)
	sc.Step(`^the run succeeded with (\d+) programs?$`, w.theRunSucceeded)
	sc.Step(`^the run failed with the code "([^"]*)"$`, w.theRunFailedWithTheCode)
	sc.Step(`^the run failed at program (\d+) of (\d+) with the exit status (\d+)$`, w.theRunFailedAt)
	sc.Step(`^the marker "([^"]*)" (exists|does not exist)$`, w.theMarker)
	sc.Step(`^the answers hold neither a path nor program output$`, w.theAnswersHoldNeitherAPathNorOutput)
	sc.Step(`^the environment variable "([^"]*)" is set$`, w.theEnvironmentVariableIsSet)
	sc.Step(`^the program's environment lacks "([^"]*)"$`, w.theProgramsEnvironmentLacks)
	sc.Step(`^the call is refused with the text "([^"]*)"$`, w.theCallIsRefusedWithTheText)
}
