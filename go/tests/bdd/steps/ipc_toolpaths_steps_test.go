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

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/config"
	"github.com/axonops/axonops-workbench/go/internal/services/docker"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/toolpaths"
)

// toolPathsState holds the folders a scenario made for the tool-folder
// channels: a folder outside the workbench folder, and the folders by name.
type toolPathsState struct {
	dir     string
	folders map[string]string
}

const toolPathsSection = "containersManagementToolsPaths"

func (w *world) toolPathsLayer() error {
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	if err := writeFile(w.cfgPath, []byte("[containersManagementToolsPaths]\ndocker=\npodman=\n\n")); err != nil {
		return err
	}
	specs := files.DefaultRoots("linux", true, "", w.dir, "", filepath.Join(w.dir, "temp"))
	mgr, err := files.NewManager(specs, files.WithDialogs(&w.cu.pick))
	if err != nil {
		return err
	}
	cfgDir := filepath.Dir(w.cfgPath)
	guard := func(dir string) bool {
		return docker.InsideRoots(runtime.GOOS, append(mgr.RootDirs(), cfgDir), dir)
	}
	deps := &ipc.Deps{
		Host:   quietHost{},
		Files:  files.NewService(mgr),
		Config: config.NewService(w.store()),
		ToolPaths: toolpaths.NewService(toolpaths.NewManager(
			toolpaths.WithConfig(w.store()), toolpaths.WithFolders(mgr), toolpaths.WithGuard(guard),
		)),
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

func (w *world) toolFolder(name string) (string, error) {
	if w.tp.folders == nil {
		d, err := os.MkdirTemp("", "toolfolders-*")
		if err != nil {
			return "", err
		}
		w.onCleanup(func() { _ = os.RemoveAll(d) })
		w.tp.dir, w.tp.folders = d, map[string]string{}
	}
	dir := filepath.Join(w.tp.dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	w.tp.folders[name] = dir
	return dir, nil
}

func (w *world) putTool(dir, tool string, mode os.FileMode) error {
	p := filepath.Join(dir, tool)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		return err
	}
	return os.Chmod(p, mode)
}

func (w *world) aToolFolderHoldingTheExecutable(name, tool string) error {
	dir, err := w.toolFolder(name)
	if err != nil {
		return err
	}
	return w.putTool(dir, tool, 0o755)
}

func (w *world) aToolFolderHoldingTheFile(name, tool string) error {
	dir, err := w.toolFolder(name)
	if err != nil {
		return err
	}
	return w.putTool(dir, tool, 0o644)
}

func (w *world) aToolFolderHoldingNoTool(name string) error {
	_, err := w.toolFolder(name)
	return err
}

func (w *world) aToolFolderIn(name, parent, tool string) error {
	var base string
	switch parent {
	case "files roots":
		roots := w.ip.fileMgr.RootDirs()
		if len(roots) == 0 {
			return errors.New("no files root")
		}
		base = roots[0]
	case "config folder":
		base = filepath.Dir(w.cfgPath)
	}
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if w.tp.folders == nil {
		w.tp.folders = map[string]string{}
	}
	w.tp.folders[name] = dir
	return w.putTool(dir, tool, 0o755)
}

func (w *world) aLinkToTheToolFolder(link, target string) error {
	dir, ok := w.tp.folders[target]
	if !ok {
		return fmt.Errorf("no tool folder %q", target)
	}
	p := filepath.Join(w.tp.dir, link)
	if err := os.Symlink(dir, p); err != nil {
		return err
	}
	w.tp.folders[link] = p
	return nil
}

func (w *world) theFolderDialogWillPickTheToolFolder(name string) error {
	dir, ok := w.tp.folders[name]
	if !ok {
		return fmt.Errorf("no tool folder %q", name)
	}
	w.cu.pick.next, w.cu.chosen = dir, dir
	return nil
}

func (w *world) theToolFolderIsDeleted(name string) error {
	return os.RemoveAll(w.tp.folders[name])
}

func (w *world) theToolIsDeletedFromTheToolFolder(tool, name string) error {
	return os.Remove(filepath.Join(w.tp.folders[name], tool))
}

func (w *world) theConfigListsTheExtraFolders(paths, tool string) error {
	return w.store().Set(context.Background(), toolPathsSection, tool, paths)
}

func (w *world) theMainWindowAddsThePickedFolder(tool string) error {
	p, _ := json.Marshal(map[string]string{"tool": tool, "grant": w.cu.token})
	return w.ipcCall("main", "invokes", ipc.ToolPathsAdd, string(p), false)
}

func (w *world) theMainWindowListsTheToolFolders() error {
	return w.ipcCall("main", "invokes", ipc.ToolPathsGet, "nothing", false)
}

// lastToolLists reads the lists out of the last answer: the list itself, or
// the lists that come with the answer of an add.
func (w *world) lastToolLists() ([]toolpaths.Tool, error) {
	if err := w.theCallSucceeds(); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(w.ip.value)
	var tools []toolpaths.Tool
	if err := json.Unmarshal(b, &tools); err == nil {
		return tools, nil
	}
	var res toolpaths.AddResult
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("the answer is not a list of tools: %s", b)
	}
	return res.Tools, nil
}

func (w *world) toolList(tool string) ([]toolpaths.Entry, error) {
	tools, err := w.lastToolLists()
	if err != nil {
		return nil, err
	}
	for _, t := range tools {
		if t.Tool == tool {
			return t.Folders, nil
		}
	}
	return nil, fmt.Errorf("the answer has no list for %q", tool)
}

func (w *world) theMainWindowRemovesTheFolder(tool, name string) error {
	if err := w.theMainWindowListsTheToolFolders(); err != nil {
		return err
	}
	list, err := w.toolList(tool)
	if err != nil {
		return err
	}
	for _, e := range list {
		if filepath.Base(e.Path) == name {
			p, _ := json.Marshal(map[string]string{"tool": tool, "id": e.ID})
			return w.ipcCall("main", "invokes", ipc.ToolPathsRemove, string(p), false)
		}
	}
	return fmt.Errorf("no folder %q in the %s list", name, tool)
}

func (w *world) theAnswerStatusIs(want string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	b, _ := json.Marshal(w.ip.value)
	var res toolpaths.AddResult
	if err := json.Unmarshal(b, &res); err != nil || string(res.Status) != want {
		return fmt.Errorf("the status is %q, want %q (%s)", res.Status, want, b)
	}
	return nil
}

func (w *world) theListHasTheFolderWithStatus(tool, name, status string) error {
	list, err := w.toolList(tool)
	if err != nil {
		return err
	}
	for _, e := range list {
		if filepath.Base(e.Path) == name {
			if string(e.Status) != status {
				return fmt.Errorf("the status of %q is %q, want %q", name, e.Status, status)
			}
			return nil
		}
	}
	return fmt.Errorf("no folder %q in the %s list: %v", name, tool, list)
}

func (w *world) theListHasFolders(tool string, n int) error {
	list, err := w.toolList(tool)
	if err != nil {
		return err
	}
	if len(list) != n {
		return fmt.Errorf("the %s list has %d folders, want %d", tool, len(list), n)
	}
	return nil
}

func (w *world) theConfigHoldsFolders(n int, tool string) error {
	v, _, err := w.store().Get(context.Background(), toolPathsSection, tool)
	if err != nil {
		return err
	}
	got := 0
	for _, p := range strings.Split(v, "|") {
		if p != "" {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("the config holds %d folders for %s, want %d", got, tool, n)
	}
	return nil
}

func registerIPCToolPaths(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over the real files and tool paths services$`, w.toolPathsLayer)
	sc.Step(`^a tool folder "([^"]*)" holding the executable "([^"]*)"$`, w.aToolFolderHoldingTheExecutable)
	sc.Step(`^a tool folder "([^"]*)" holding the file "([^"]*)"$`, w.aToolFolderHoldingTheFile)
	sc.Step(`^a tool folder "([^"]*)" holding no tool$`, w.aToolFolderHoldingNoTool)
	sc.Step(`^a tool folder "([^"]*)" in the (files roots|config folder) holding the executable "([^"]*)"$`, func(name, parent, tool string) error {
		return w.aToolFolderIn(name, parent, tool)
	})
	sc.Step(`^a link "([^"]*)" to the tool folder "([^"]*)"$`, w.aLinkToTheToolFolder)
	sc.Step(`^the folder dialog will pick the tool folder "([^"]*)"$`, w.theFolderDialogWillPickTheToolFolder)
	sc.Step(`^the tool folder "([^"]*)" is deleted$`, w.theToolFolderIsDeleted)
	sc.Step(`^the tool "([^"]*)" is deleted from the tool folder "([^"]*)"$`, w.theToolIsDeletedFromTheToolFolder)
	sc.Step(`^the config lists the extra folders "([^"]*)" for "(docker|podman)"$`, w.theConfigListsTheExtraFolders)
	sc.Step(`^the main window adds the picked folder to "(docker|podman)"$`, w.theMainWindowAddsThePickedFolder)
	sc.Step(`^the main window lists the tool folders$`, w.theMainWindowListsTheToolFolders)
	sc.Step(`^the main window removes the "(docker|podman)" folder "([^"]*)"$`, w.theMainWindowRemovesTheFolder)
	sc.Step(`^the answer status is "([^"]*)"$`, w.theAnswerStatusIs)
	sc.Step(`^the "(docker|podman)" list has the folder "([^"]*)" with the status "([^"]*)"$`, w.theListHasTheFolderWithStatus)
	sc.Step(`^the "(docker|podman)" list has (\d+) folders?$`, w.theListHasFolders)
	sc.Step(`^the config holds (\d+) folders? for "(docker|podman)"$`, w.theConfigHoldsFolders)
}
