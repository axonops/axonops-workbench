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
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// workspacesRoot is the folder the files service serves as its "workspaces"
// root, read back from the manager so the steps never build a path by hand.
func (w *world) workspacesRoot() (string, error) {
	s := &w.ip
	if s.fileMgr == nil {
		return "", errors.New("no files service in this scenario")
	}
	dir, ok := s.fileMgr.RootDir(files.RootWorkspaces)
	if !ok {
		return "", errors.New("the workspaces root is missing")
	}
	return dir, nil
}

// startIPCOverFiles builds the registry over a files service on the
// scenario's folder. Calling it again is a restart: the same folder, new
// objects, nothing kept in memory.
func (w *world) startIPCOverFiles() error {
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	specs := files.DefaultRoots("linux", true, "", w.dir, "", filepath.Join(w.dir, "temp"))
	mgr, err := files.NewManager(specs, files.WithDialogs(&w.cu.pick), files.WithProtected(filepath.Join(w.dir, "config")))
	if err != nil {
		return err
	}
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, Files: files.NewService(mgr), Roots: mgr})
	if err != nil {
		return err
	}
	s := &w.ip
	s.fileMgr = mgr
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theAppIsRestarted() error { return w.startIPCOverFiles() }

func (w *world) aWorkspaceManifestHolding(text string) error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	w.ip.manifestSeed = text
	return os.WriteFile(filepath.Join(dir, "workspaces.json"), []byte(text), 0o600)
}

func (w *world) theWorkspaceManifestHolds(n int) error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "workspaces.json"))
	if err != nil {
		return err
	}
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("the manifest is not a list: %w", err)
	}
	if len(list) != n {
		return fmt.Errorf("the manifest holds %d workspaces, want %d", len(list), n)
	}
	return nil
}

func (w *world) theWorkspaceManifestIsUnchanged() error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "workspaces.json"))
	if err != nil {
		return err
	}
	if string(b) != w.ip.manifestSeed {
		return errors.New("the manifest was replaced")
	}
	return nil
}

func (w *world) theWorkspaceFilesArePrivate(folder string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	for rel, want := range map[string]os.FileMode{
		"workspaces.json":            0o600,
		folder:                       0o700,
		folder + "/connections.json": 0o600,
	} {
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if fi.Mode().Perm() != want {
			return fmt.Errorf("%s has mode %v, want %v", rel, fi.Mode().Perm(), want)
		}
	}
	return nil
}

func (w *world) theWorkspaceFolderExists(folder, what string) error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	_, err = os.Stat(filepath.Join(dir, folder))
	switch {
	case what == "exists" && err != nil:
		return fmt.Errorf("the folder %q is missing", folder)
	case what == "does not exist" && err == nil:
		return fmt.Errorf("the folder %q exists", folder)
	}
	return nil
}

func (w *world) nothingIsWrittenOutsideTheWorkspacesRoot() error {
	root, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	var stray []string
	_ = filepath.WalkDir(w.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, root+string(filepath.Separator)) {
			return nil
		}
		stray = append(stray, p)
		return nil
	})
	if len(stray) > 0 {
		return fmt.Errorf("files outside the workspaces root: %d", len(stray))
	}
	return nil
}

func registerIPCWorkspaces(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over the real files service$`, w.startIPCOverFiles)
	sc.Step(`^the app is restarted$`, w.theAppIsRestarted)
	sc.Step(`^a workspace manifest holding (.+)$`, w.aWorkspaceManifestHolding)
	sc.Step(`^the workspace manifest holds (\d+) workspaces?$`, w.theWorkspaceManifestHolds)
	sc.Step(`^the workspace manifest is unchanged$`, w.theWorkspaceManifestIsUnchanged)
	sc.Step(`^the manifest and the folder "([^"]*)" are private to the user$`, w.theWorkspaceFilesArePrivate)
	sc.Step(`^the workspace folder "([^"]*)" (exists|does not exist)$`, w.theWorkspaceFolderExists)
	sc.Step(`^nothing is written outside the workspaces root$`, w.nothingIsWrittenOutsideTheWorkspacesRoot)
}
