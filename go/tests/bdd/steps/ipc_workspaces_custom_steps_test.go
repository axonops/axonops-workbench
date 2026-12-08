//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// scriptedPick answers the native folder dialog with one chosen path.
type scriptedPick struct {
	mu   sync.Mutex
	next string
}

func (p *scriptedPick) Choose(context.Context, files.DialogRequest) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.next == "" {
		return nil, nil
	}
	n := p.next
	p.next = ""
	return []string{n}, nil
}

type customState struct {
	pick      scriptedPick
	token     string
	chosen    string // the folder the dialog was told to pick
	handle    string
	listed    []string
	inspected bool
}

func (w *world) theFolderDialogWillPick(name string) error {
	dir := filepath.Join(w.dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	w.cu.pick.next, w.cu.chosen = dir, dir
	return nil
}

func (w *world) theFolderDialogWillPickTheDataFolder() error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	w.cu.pick.next, w.cu.chosen = dir, dir
	return nil
}

func (w *world) theMainWindowPicksAFolder() error {
	if err := w.ipcCall("main", "sends", ipc.DialogCreate, `{"id":"pick1","properties":["openDirectory"]}`, false); err != nil {
		return err
	}
	if w.ip.err != nil {
		return w.ip.err
	}
	for _, r := range w.ip.replies {
		if gs, ok := r.Payload.([]files.Grant); ok && len(gs) == 1 {
			w.cu.token = gs[0].Token
			return nil
		}
	}
	return errors.New("the dialog gave no grant")
}

func (w *world) theMainWindowCreatesInThePickedFolder(name, id string) error {
	p, _ := json.Marshal(map[string]string{"id": id, "name": name, "color": "#0e8cc4", "grant": w.cu.token})
	return w.ipcCall("main", "invokes", ipc.WorkspacesCreate, string(p), false)
}

func (w *world) theMainWindowCreatesWithDefaultID(name string) error {
	return w.theMainWindowCreatesInThePickedFolder(name, "workspace-abc1234567")
}

func (w *world) theReturnedValueDoesNotContainTheChosenPath() error {
	b, _ := json.Marshal(w.ip.value)
	if w.cu.chosen == "" || strings.Contains(string(b), w.cu.chosen) {
		return fmt.Errorf("the answer holds the chosen folder's path: %s", b)
	}
	return nil
}

func (w *world) theChosenFolderHoldsTheFile(folder, rel string) error {
	_, err := os.Stat(filepath.Join(w.dir, folder, filepath.FromSlash(rel)))
	return err
}

func (w *world) theSourceFolderStillHolds(folder, rel string) error {
	return w.theChosenFolderHoldsTheFile(folder, rel)
}

func (w *world) aWorkspaceFolderHoldingConnections(name, a, b string) error {
	dir := filepath.Join(w.dir, name)
	for _, c := range []string{a, b} {
		for rel, content := range map[string]string{
			c + "/info.json":              `{"id":"imp-` + strings.ToLower(c) + `","datacenter":"dc1"}`,
			c + "/config/cqlsh.rc":        "[connection]\nhostname = 10.0.0.1\nport = 9042\n",
			c + "/config/ssh-tunnel.json": "",
		} {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				return err
			}
		}
	}
	list := fmt.Sprintf(`[{"name":%q,"folder":%q},{"name":%q,"folder":%q}]`, a, a, b, b)
	return os.WriteFile(filepath.Join(dir, "connections.json"), []byte(list), 0o600)
}

func (w *world) aFolderHoldingTheFile(folder, file string) error {
	dir := filepath.Join(w.dir, folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, file), []byte("text"), 0o600)
}

func (w *world) theMainWindowInspectsThePickedFolder() error {
	p, _ := json.Marshal(map[string]string{"grant": w.cu.token})
	if err := w.ipcCall("main", "invokes", ipc.WorkspacesImportInspect, string(p), false); err != nil {
		return err
	}
	if w.ip.err != nil {
		return nil
	}
	b, _ := json.Marshal(w.ip.value)
	var got struct {
		Handle      string `json:"handle"`
		Connections []struct {
			Folder string `json:"folder"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		return err
	}
	w.cu.handle, w.cu.listed = got.Handle, nil
	for _, c := range got.Connections {
		w.cu.listed = append(w.cu.listed, c.Folder)
	}
	return nil
}

func (w *world) theInspectionListsTheConnections(a, b string) error {
	if strings.Join(w.cu.listed, ",") != a+","+b || len(w.cu.handle) != 32 {
		return fmt.Errorf("inspection = %v handle %q", w.cu.listed, w.cu.handle)
	}
	return nil
}

func (w *world) theMainWindowImportsAs(name, keep string) error {
	p, _ := json.Marshal(map[string]any{"handle": w.cu.handle, "id": "workspace-imported01", "name": name, "color": "#0e8cc4", "connections": []string{keep}})
	return w.ipcCall("main", "invokes", ipc.WorkspacesImport, string(p), false)
}

func (w *world) noStagingFolderIsLeft() error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".tmp-import-") {
			return fmt.Errorf("staging folder %q is left", e.Name())
		}
	}
	return nil
}

func registerIPCWorkspacesCustom(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the folder dialog will pick the folder "([^"]*)"$`, w.theFolderDialogWillPick)
	sc.Step(`^the folder dialog will pick the workbench data folder$`, w.theFolderDialogWillPickTheDataFolder)
	sc.Step(`^the main window picks a folder$`, w.theMainWindowPicksAFolder)
	sc.Step(`^the main window creates the workspace "([^"]*)" in the picked folder$`, w.theMainWindowCreatesWithDefaultID)
	sc.Step(`^the main window creates the workspace "([^"]*)" with id "([^"]*)" in the picked folder$`, w.theMainWindowCreatesInThePickedFolder)
	sc.Step(`^the returned value does not contain the chosen folder's path$`, w.theReturnedValueDoesNotContainTheChosenPath)
	sc.Step(`^the chosen folder "([^"]*)" holds the file "([^"]*)"$`, w.theChosenFolderHoldsTheFile)
	sc.Step(`^the source folder "([^"]*)" still holds the file "([^"]*)"$`, w.theSourceFolderStillHolds)
	sc.Step(`^a workspace folder "([^"]*)" holding the connections "([^"]*)" and "([^"]*)"$`, w.aWorkspaceFolderHoldingConnections)
	sc.Step(`^a folder "([^"]*)" holding the file "([^"]*)"$`, w.aFolderHoldingTheFile)
	sc.Step(`^the main window inspects the picked folder$`, w.theMainWindowInspectsThePickedFolder)
	sc.Step(`^the inspection lists the connections "([^"]*)" and "([^"]*)"$`, w.theInspectionListsTheConnections)
	sc.Step(`^the main window imports the inspected folder as "([^"]*)" keeping "([^"]*)"$`, w.theMainWindowImportsAs)
	sc.Step(`^no staging folder is left in the workspaces root$`, w.noStagingFolderIsLeft)
}
