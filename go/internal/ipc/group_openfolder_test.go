package ipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/docker"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

type mapRoots map[string]string

func (m mapRoots) RootDir(name string) (string, bool) { d, ok := m[name]; return d, ok }
func (mapRoots) RestoreRoot(string, string) error     { return nil }
func (mapRoots) RemoveRoot(string) error              { return nil }

type fakeProjects []docker.Project

func (f fakeProjects) Projects(context.Context) ([]docker.Project, error) { return f, nil }

type folderRig struct {
	*connRig
	open   *Service
	l      *recLauncher
	o      *opener
	roots  mapRoots
	logs   string
	local  string
	now    time.Time
	folder string
}

func newFolderRig(t *testing.T, window string) *folderRig {
	t.Helper()
	cr := newConnRig(t)
	if _, err := cr.save(t, "Orders", "conn-1", nil, ""); err != nil {
		t.Fatal(err)
	}
	r := &folderRig{connRig: cr, logs: t.TempDir(), local: t.TempDir(), now: time.Unix(1000, 0)}
	r.roots = mapRoots{files.RootWorkspaces: cr.dir, files.RootLogs: r.logs, files.RootLocalClusters: r.local}
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: cr.dir}})
	if err != nil {
		t.Fatal(err)
	}
	r.l = &recLauncher{}
	r.o = newOpener(r.l, r.roots)
	r.o.now = func() time.Time { return r.now }
	r.folder = cr.list(t)[0].Folder
	r.open = serviceOf(t, window, openFolderEntries(r.o, r.roots, files.NewService(mgr), fakeProjects{{Folder: "cluster1"}}))
	return r
}

func (r *folderRig) call(t *testing.T, body string) error {
	t.Helper()
	r.now = r.now.Add(time.Second)
	_, err := invoke(t, r.open, ShellOpenFolder, body)
	return err
}

func (r *folderRig) launched(t *testing.T) string {
	t.Helper()
	if len(r.l.got) == 0 {
		t.Fatal("nothing launched")
	}
	return r.l.got[len(r.l.got)-1]
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestOpenFolder_OpensTheFolderTheKindNames(t *testing.T) {
	r := newFolderRig(t, WindowMain)
	for _, d := range []string{
		filepath.Join(r.base(), r.folder, "snapshots"), r.base("_snippets"), filepath.Join(r.dir, "_snippets"),
		filepath.Join(r.local, "cluster1"), filepath.Join(r.local, "cluster1", "snapshots"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	conn := filepath.Join(r.base(), r.folder)
	for name, c := range map[string]struct{ body, want string }{
		"logs":              {`{"kind":"logs"}`, r.logs},
		"workspace":         {`{"kind":"workspace","workspaceId":"` + testWS + `"}`, r.base()},
		"sandbox workspace": {`{"kind":"workspace","workspaceId":"workspace-sandbox"}`, r.local},
		"connection":        {`{"kind":"connection","workspaceId":"` + testWS + `","folder":"` + r.folder + `"}`, conn},
		"snapshots":         {`{"kind":"snapshots","workspaceId":"` + testWS + `","folder":"` + r.folder + `"}`, filepath.Join(conn, "snapshots")},
		"project":           {`{"kind":"connection","workspaceId":"workspace-sandbox","folder":"cluster1"}`, filepath.Join(r.local, "cluster1")},
		"project snapshots": {`{"kind":"snapshots","workspaceId":"workspace-sandbox","folder":"cluster1"}`, filepath.Join(r.local, "cluster1", "snapshots")},
		"global snippets":   {`{"kind":"snippets","where":"global"}`, filepath.Join(r.dir, "_snippets")},
		"workspace snippet": {`{"kind":"snippets","where":"` + testWS + `"}`, r.base("_snippets")},
	} {
		if err := r.call(t, c.body); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := r.launched(t); got != realPath(t, c.want) {
			t.Errorf("%s: launched %q, want %q", name, got, c.want)
		}
	}
}

func TestOpenFolder_RefusesWhatItDoesNotOwn(t *testing.T) {
	r := newFolderRig(t, WindowMain)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(r.base(), "escape")); err != nil {
		t.Skip("no symlinks")
	}
	if err := os.WriteFile(filepath.Join(r.base(), "plain.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ws := `"workspaceId":"` + testWS + `"`
	for name, body := range map[string]string{
		"no kind":                `{}`,
		"unknown kind":           `{"kind":"home"}`,
		"a path":                 `{"kind":"logs","path":"/etc"}`,
		"path as folder":         `{"kind":"connection",` + ws + `,"folder":"/etc"}`,
		"traversal":              `{"kind":"connection",` + ws + `,"folder":"../.."}`,
		"traversal in snapshots": `{"kind":"snapshots",` + ws + `,"folder":"..\\\\x"}`,
		"unknown workspace":      `{"kind":"workspace","workspaceId":"workspace-nope0000000"}`,
		"workspace as path":      `{"kind":"workspace","workspaceId":"../x"}`,
		"unknown connection":     `{"kind":"connection",` + ws + `,"folder":"Missing"}`,
		"unknown project":        `{"kind":"connection","workspaceId":"workspace-sandbox","folder":"nope"}`,
		"unknown place":          `{"kind":"snippets","where":"workspace-nope0000000"}`,
		"sandbox snippets":       `{"kind":"snippets","where":"workspace-sandbox"}`,
		"extra field for logs":   `{"kind":"logs","where":"global"}`,
		"missing workspace":      `{"kind":"connection","folder":"` + r.folder + `"}`,
		"missing folder":         `{"kind":"connection",` + ws + `}`,
		"extra folder":           `{"kind":"workspace",` + ws + `,"folder":"x"}`,
		"snippets with folder":   `{"kind":"snippets","where":"global","folder":"x"}`,
		"global snippets absent": `{"kind":"snippets","where":"global"}`,
		"snippets of workspace":  `{"kind":"snippets","where":"` + testWS + `"}`,
	} {
		err := r.call(t, body)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), r.dir) || strings.Contains(err.Error(), "/etc") {
			t.Errorf("%s: leaks %v", name, err)
		}
	}
	if len(r.l.got) != 0 {
		t.Fatalf("launched %v", r.l.got)
	}
	// A connection entry whose folder leaves the root through a link, and one that is a file.
	for _, name := range []string{"escape", "plain.txt"} {
		if err := os.WriteFile(filepath.Join(r.base(), connectionsFile), []byte(`[{"name":"X","folder":"`+name+`"}]`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := r.call(t, `{"kind":"connection",`+ws+`,"folder":"`+name+`"}`); !errors.Is(err, ErrOpenInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(r.l.got) != 0 {
		t.Fatalf("launched %v", r.l.got)
	}
}

func TestOpenFolder_FixedErrorsAndPacing(t *testing.T) {
	r := newFolderRig(t, WindowMain)
	if err := r.call(t, `{"kind":"workspace","workspaceId":"workspace-nope0000000"}`); !errors.Is(err, ErrOpenInvalid) {
		t.Errorf("unknown: %v", err)
	}
	r.l.fail = errors.New("exec /usr/bin/xdg-open: boom")
	err := r.call(t, `{"kind":"logs"}`)
	if !errors.Is(err, ErrOpenFailed) || strings.Contains(err.Error(), "xdg-open") {
		t.Errorf("launcher failure: %v", err)
	}
	r.l.fail = nil
	if err := r.call(t, `{"kind":"logs"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, r.open, ShellOpenFolder, `{"kind":"logs"}`); !errors.Is(err, ErrOpenBusy) {
		t.Errorf("too fast: %v", err)
	}
}

func TestOpenFolder_OnlyTheMainWindow(t *testing.T) {
	r := newFolderRig(t, WindowIntro)
	if err := r.call(t, `{"kind":"logs"}`); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("%v", err)
	}
	if len(r.l.got) != 0 {
		t.Fatalf("launched %v", r.l.got)
	}
}

func TestOpenFolder_WithoutServicesNothingOpens(t *testing.T) {
	l := &recLauncher{}
	o := newOpener(l, nil)
	svc := serviceOf(t, WindowMain, openFolderEntries(o, nil, nil, nil))
	for _, body := range []string{`{"kind":"logs"}`, `{"kind":"workspace","workspaceId":"` + testWS + `"}`, `{"kind":"snippets","where":"global"}`} {
		if _, err := invoke(t, svc, ShellOpenFolder, body); !errors.Is(err, ErrOpenInvalid) {
			t.Errorf("%s: %v", body, err)
		}
	}
	svc = serviceOf(t, WindowMain, openFolderEntries(newOpener(nil, mapRoots{files.RootLogs: t.TempDir()}), mapRoots{files.RootLogs: t.TempDir()}, nil, nil))
	if _, err := invoke(t, svc, ShellOpenFolder, `{"kind":"logs"}`); !errors.Is(err, ErrOpenFailed) {
		t.Errorf("no launcher: %v", err)
	}
	if len(l.got) != 0 {
		t.Fatalf("launched %v", l.got)
	}
}
