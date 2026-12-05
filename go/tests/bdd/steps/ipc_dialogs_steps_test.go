//go:build bdd

package bdd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// theIPCLayerOverTheFilesService serves the dialog channels over the
// scenario's files service and its scripted native dialogs.
func (w *world) theIPCLayerOverTheFilesService() error {
	if w.fl.svc == nil {
		return errors.New("a files service is needed first")
	}
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, Files: w.fl.svc})
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

// theCallerReceivesGrants checks the answer on dialog:<id> and keeps its
// grants for the later steps.
func (w *world) theCallerReceivesGrants(n int, channel, name string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	for _, r := range w.ip.replies {
		if r.Channel != channel {
			continue
		}
		grants, ok := r.Payload.([]files.Grant)
		if !ok {
			return fmt.Errorf("the answer on %q is %T, want a list of grants", channel, r.Payload)
		}
		if len(grants) != n {
			return fmt.Errorf("%d grants on %q, want %d", len(grants), channel, n)
		}
		if n > 0 && grants[0].Name != name {
			return fmt.Errorf("the grant is named %q, want %q", grants[0].Name, name)
		}
		w.fl.grants = grants
		return nil
	}
	return fmt.Errorf("no answer on %q: %v", channel, w.ip.replies)
}

func (w *world) theDialogShownWasA(kind string) error {
	reqs := w.fl.dlg.shown()
	if len(reqs) != 1 {
		return fmt.Errorf("%d dialogs were shown, want 1", len(reqs))
	}
	want := map[string]files.DialogKind{"an open": files.DialogOpenFile, "a save": files.DialogSaveFile, "a folder": files.DialogFolder}[kind]
	if reqs[0].Kind != want {
		return fmt.Errorf("dialog request was %+v", reqs[0])
	}
	return nil
}

func (w *world) theSaveDialogSuggested(name, filters string) error {
	if err := w.theDialogShownWasA("a save"); err != nil {
		return err
	}
	r := w.fl.dlg.shown()[0]
	var names []string
	for _, f := range r.Filters {
		names = append(names, f.Name)
	}
	if r.DefaultName != name || strings.Join(names, ",") != filters {
		return fmt.Errorf("dialog request was %+v", r)
	}
	return nil
}

func (w *world) iWriteTheFirstGrant(encoding, text string) error {
	if len(w.fl.grants) == 0 {
		return errors.New("the scenario holds no grant")
	}
	p := map[string]string{"token": w.fl.grants[0].Token, "text": text}
	if encoding == "base64" {
		p["encoding"] = "base64"
	}
	raw, _ := json.Marshal(p)
	return w.ipcCall("main", "invokes", ipc.GrantWrite, string(raw), false)
}

func (w *world) iStatTheFirstGrant() error {
	if len(w.fl.grants) == 0 {
		return errors.New("the scenario holds no grant")
	}
	return w.iStatToken(w.fl.grants[0].Token)
}

func (w *world) iStatToken(token string) error {
	raw, _ := json.Marshal(map[string]string{"token": token})
	return w.ipcCall("main", "invokes", ipc.GrantStat, string(raw), false)
}

func (w *world) theOutsideFileHolds(name, text string) error {
	b, err := os.ReadFile(filepath.Join(w.fl.outside, name))
	if err != nil {
		return err
	}
	if string(b) != text {
		return fmt.Errorf("file %q holds %q", name, b)
	}
	return nil
}

func (w *world) theOutsideFileHoldsBytes(name, list string) error {
	var want []byte
	for _, f := range strings.Split(list, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			return err
		}
		want = append(want, byte(n))
	}
	b, err := os.ReadFile(filepath.Join(w.fl.outside, name))
	if err != nil {
		return err
	}
	if !bytes.Equal(b, want) {
		return fmt.Errorf("file %q holds %v", name, b)
	}
	return nil
}

func registerIPCDialogs(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over the files service$`, w.theIPCLayerOverTheFilesService)
	sc.Step(`^the caller receives (\d+) grants? on "([^"]*)" named "([^"]*)"$`, w.theCallerReceivesGrants)
	sc.Step(`^the dialog shown was (an open|a save|a folder) dialog$`, w.theDialogShownWasA)
	sc.Step(`^the dialog shown was a save dialog suggesting "([^"]*)" with the filters "([^"]*)"$`, w.theSaveDialogSuggested)
	sc.Step(`^the main window invokes "grant:write" with the token of the first grant and the (text|base64) "(.*)"$`, w.iWriteTheFirstGrant)
	sc.Step(`^the main window invokes "grant:stat" with the token of the first grant$`, w.iStatTheFirstGrant)
	sc.Step(`^the main window invokes "grant:stat" with the token "([^"]*)"$`, w.iStatToken)
	sc.Step(`^the outside file "([^"]*)" holds "([^"]*)"$`, w.theOutsideFileHolds)
	sc.Step(`^the outside file "([^"]*)" holds the bytes ((?:\d+, )*\d+)$`, w.theOutsideFileHoldsBytes)
}
