package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain/keychaintest"
)

type importRig struct {
	base string
	src  string
	dlg  *queuedDialogs
	mgr  *files.Manager
	st   *importStore
	main *Service
	kc   *keychaintest.Store
	now  time.Time
}

func newImportRig(t *testing.T) *importRig {
	t.Helper()
	root := t.TempDir()
	r := &importRig{base: filepath.Join(root, "workspaces"), src: filepath.Join(root, "Shared"), dlg: &queuedDialogs{},
		kc: keychaintest.New(), now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: r.base}}, files.WithDialogs(r.dlg))
	if err != nil {
		t.Fatal(err)
	}
	r.mgr = mgr
	f := files.NewService(mgr)
	enc := crypto.NewService(crypto.NewManager(keychaintest.New(), nil))
	cs := &connectionStore{fs: f, ws: newWorkspaceStore(f), kc: keychain.NewService(r.kc), enc: enc}
	r.st = &importStore{fs: f, ws: cs.ws, now: func() time.Time { return r.now }, staged: map[string]*stagedImport{},
		afterImport: func(ctx context.Context, id string) { _, _ = cs.list(ctx, listConnections{WorkspaceID: id}) }}
	entries := append(workspaceEntries(f, mgr), connectionEntries(f, keychain.NewService(r.kc), enc)...)
	entries = append(entries, importEntries(r.st)...)
	r.main = serviceOf(t, WindowMain, entries)
	return r
}

func (r *importRig) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(r.src, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// workspaceFixture is a workspace folder with two connections; the first one's
// info.json still holds a password in the clear, as an old export may.
func (r *importRig) workspaceFixture(t *testing.T) {
	t.Helper()
	r.write(t, "connections.json", `[{"name":"Prod","folder":"Prod"},{"name":"Stage","folder":"Stage"}]`)
	r.write(t, "Prod/info.json", `{"id":"imp-prod-1","datacenter":"dc1","password":"Cleartext-Pw-1"}`)
	r.write(t, "Prod/config/cqlsh.rc", "[connection]\nhostname = 10.1.1.1\nport = 9042\n")
	r.write(t, "Stage/info.json", `{"id":"imp-stage-1","datacenter":"dc2"}`)
	r.write(t, "Stage/config/cqlsh.rc", "[connection]\nhostname = 10.2.2.2\nport = 9042\n")
}

func (r *importRig) grant(t *testing.T, path string) string {
	t.Helper()
	r.dlg.paths = append(r.dlg.paths, path)
	gs, err := r.mgr.ChooseFolder(context.Background(), files.ChooseOptions{})
	if err != nil || len(gs) != 1 {
		t.Fatalf("grant = %v, %v", gs, err)
	}
	return gs[0].Token
}

func (r *importRig) inspect(t *testing.T) inspected {
	t.Helper()
	v, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":"`+r.grant(t, r.src)+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	return v.(inspected)
}

func commitPayload(handle, id, name string, conns ...string) string {
	b, _ := json.Marshal(map[string]any{"handle": handle, "id": id, "name": name, "color": "#0e8cc4", "connections": conns})
	return string(b)
}

func (r *importRig) stages(t *testing.T) []string {
	t.Helper()
	es, err := os.ReadDir(r.base)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		if strings.HasPrefix(e.Name(), importStagePrefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestImport_InspectThenCommitKeepsOnlyTheChosenConnections(t *testing.T) {
	r := newImportRig(t)
	r.workspaceFixture(t)
	in := r.inspect(t)
	if len(in.Handle) != 32 || len(in.Connections) != 2 || in.Connections[0].Folder != "Prod" {
		t.Fatalf("inspected = %+v", in)
	}
	if len(r.stages(t)) != 1 {
		t.Fatal("no staging folder")
	}
	if got := mustInvoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-imported01", "Shared", "Prod")); got != WorkspaceSaved {
		t.Fatalf("import = %v", got)
	}
	if len(r.stages(t)) != 0 {
		t.Fatal("staging folder left behind")
	}
	if _, err := os.Stat(filepath.Join(r.base, "Shared", "Stage")); !os.IsNotExist(err) {
		t.Fatal("an unchosen connection was kept")
	}
	if _, err := os.Stat(filepath.Join(r.src, "Stage")); err != nil {
		t.Fatal("the source folder was changed")
	}
	l := listed(t, r.main)
	if len(l) != 1 || !l[0].DefaultPath || l[0].Folder != "Shared" || string(l[0].Connections) != `[{"folder":"Prod","name":"Prod"}]` {
		t.Fatalf("list = %+v (%s)", l, l[0].Connections)
	}
	// The clear password that came with the files is not left in any file.
	err := filepath.WalkDir(r.base, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), "Cleartext-Pw-1") {
			t.Errorf("%s holds a cleartext password", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The handle is used up.
	if _, err := invoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-imported02", "Again")); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("reused handle: %v", err)
	}
}

func TestImport_DuplicateNameIsAResultAndTheStageSurvivesForARetry(t *testing.T) {
	r := newImportRig(t)
	r.workspaceFixture(t)
	mustInvoke(t, r.main, WorkspacesCreate, `{"id":"workspace-first00001","name":"Shared","color":"#0e8cc4"}`)
	in := r.inspect(t)
	if got := mustInvoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-imported01", "shared", "Prod")); got != WorkspaceDuplicateName {
		t.Fatalf("same name = %v", got)
	}
	if got := mustInvoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-first00001", "Renamed", "Prod")); got != WorkspaceDuplicateID {
		t.Fatalf("same id = %v", got)
	}
	if len(r.stages(t)) != 1 {
		t.Fatal("the staged folder was lost on a duplicate")
	}
	if got := mustInvoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-imported01", "Renamed", "Prod", "Stage")); got != WorkspaceSaved {
		t.Fatalf("retry = %v", got)
	}
	if n := len(listed(t, r.main)); n != 2 {
		t.Fatalf("workspaces = %d", n)
	}
}

func TestImport_RefusesWhatIsNotAWorkspace(t *testing.T) {
	r := newImportRig(t)
	r.write(t, "notes.txt", "hello")
	if _, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":"`+r.grant(t, r.src)+`"}`); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("no connections.json: %v", err)
	}
	if len(r.stages(t)) != 0 {
		t.Fatal("staging folder left behind")
	}
	// A link inside the folder is not followed or copied.
	r.workspaceFixture(t)
	if err := os.Symlink("/etc/passwd", filepath.Join(r.src, "link")); err != nil {
		t.Skip("no symlinks")
	}
	if _, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":"`+r.grant(t, r.src)+`"}`); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("symlink: %v", err)
	}
	if len(r.stages(t)) != 0 {
		t.Fatal("staging folder left behind after a failed copy")
	}
	// Grants that are not usable.
	for _, g := range []string{strings.Repeat("a", 64), "x"} {
		if _, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":"`+g+`"}`); !errors.Is(err, ErrWorkspaceGrant) {
			t.Fatalf("grant %q: %v", g, err)
		}
	}
	if _, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":""}`); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("empty grant: %v", err)
	}
	if _, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":"a","path":"/etc"}`); err == nil {
		t.Fatal("an extra field was accepted")
	}
}

func TestImport_HandlesBelongToTheirWindowAndLapse(t *testing.T) {
	r := newImportRig(t)
	r.workspaceFixture(t)
	in := r.inspect(t)
	// The registry only lets the main window in; the store is what is under test.
	if _, err := r.st.commit(context.Background(), "other", commitImport{Handle: in.Handle, ID: "workspace-x0000001", Name: "X", Color: "#0e8cc4"}); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("another window: %v", err)
	}
	if _, err := invoke(t, r.main, WorkspacesImport, commitPayload("nothex", "workspace-x0000001", "X")); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("bad handle: %v", err)
	}
	if _, err := invoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-x0000001", "X", "NotThere")); !errors.Is(err, ErrWorkspaceInvalid) {
		t.Fatalf("unknown connection: %v", err)
	}
	r.now = r.now.Add(importHandleTTL + time.Minute)
	if _, err := invoke(t, r.main, WorkspacesImport, commitPayload(in.Handle, "workspace-x0000001", "X", "Prod")); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("lapsed handle: %v", err)
	}
	if len(r.stages(t)) != 0 {
		t.Fatal("a lapsed staging folder was kept")
	}
}

func TestImport_CancelRemovesTheStageAndTheNumberOfOpenImportsIsCapped(t *testing.T) {
	r := newImportRig(t)
	r.workspaceFixture(t)
	first := r.inspect(t)
	mustInvoke(t, r.main, WorkspacesImportCancel, `{"handle":"`+first.Handle+`"}`)
	if len(r.stages(t)) != 0 {
		t.Fatal("cancel left the staging folder")
	}
	// Cancelling again, or a handle never issued, says nothing.
	mustInvoke(t, r.main, WorkspacesImportCancel, `{"handle":"`+first.Handle+`"}`)
	for i := 0; i < importMaxPerWin; i++ {
		r.inspect(t)
	}
	if _, err := invoke(t, r.main, WorkspacesImportInspect, `{"grant":"`+r.grant(t, r.src)+`"}`); !errors.Is(err, ErrWorkspaceImport) {
		t.Fatalf("over the cap: %v", err)
	}
}

func TestImport_StagingLeftByAnEarlierRunIsSwept(t *testing.T) {
	r := newImportRig(t)
	stale := filepath.Join(r.base, importStagePrefix+"deadbeef")
	if err := os.MkdirAll(filepath.Join(stale, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(r.base, "Mine")
	if err := os.MkdirAll(keep, 0o700); err != nil {
		t.Fatal(err)
	}
	r.st.sweep(context.Background())
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale staging folder kept")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("a real folder was removed")
	}
}
