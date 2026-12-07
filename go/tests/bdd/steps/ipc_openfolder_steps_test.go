//go:build bdd

package bdd_test

import (
	"errors"
	"fmt"
	"path/filepath"
)

func (w *world) theOpenerLaunchedTheFolderOfTheWorkspacesRoot(rel string) error {
	root, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	want, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	t := w.ip.launch.targets()
	if len(t) == 0 {
		return errors.New("the opener launched nothing")
	}
	if got := t[len(t)-1]; got != want {
		return fmt.Errorf("the opener launched %q, want %q", got, want)
	}
	return nil
}
