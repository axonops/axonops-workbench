package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain/keychaintest"
)

// queuedDialogs answers a native dialog with the next queued path.
type queuedDialogs struct {
	mu    sync.Mutex
	paths []string
}

func (q *queuedDialogs) Choose(_ context.Context, _ files.DialogRequest) ([]string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.paths) == 0 {
		return nil, nil
	}
	p := q.paths[0]
	q.paths = q.paths[1:]
	return []string{p}, nil
}

type customRig struct {
	base   string // default workspaces folder
	picked string // the folder the "user" chooses
	dlg    *queuedDialogs
	mgr    *files.Manager
	svc    *Service
	kc     *keychaintest.Store
	keys   *keychaintest.Store
}

func newCustomRig(t *testing.T) *customRig {
	t.Helper()
	root := t.TempDir()
	r := &customRig{
		base:   filepath.Join(root, "workspaces"),
		picked: filepath.Join(root, "elsewhere"),
		dlg:    &queuedDialogs{},
		kc:     keychaintest.New(),
		keys:   keychaintest.New(),
	}
	if err := os.MkdirAll(r.picked, 0o700); err != nil {
		t.Fatal(err)
	}
	r.start(t)
	return r
}

// start builds new objects over the same folders, as a restart does.
func (r *customRig) start(t *testing.T) {
	t.Helper()
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: r.base}}, files.WithDialogs(r.dlg))
	if err != nil {
		t.Fatal(err)
	}
	r.mgr = mgr
	f := files.NewService(mgr)
	entries := append(workspaceEntries(f, mgr), connectionEntries(f, keychain.NewService(r.kc), crypto.NewService(crypto.NewManager(r.keys, nil)))...)
	r.svc = serviceOf(t, WindowMain, entries)
}

func (r *customRig) grant(t *testing.T, path string) string {
	t.Helper()
	r.dlg.paths = append(r.dlg.paths, path)
	gs, err := r.mgr.ChooseFolder(context.Background(), files.ChooseOptions{})
	if err != nil || len(gs) != 1 {
		t.Fatalf("grant = %v, %v", gs, err)
	}
	return gs[0].Token
}

func (r *customRig) create(t *testing.T, id, name, token string) (any, error) {
	t.Helper()
	return invoke(t, r.svc, WorkspacesCreate, `{"id":"`+id+`","name":"`+name+`","color":"#0e8cc4","grant":"`+token+`"}`)
}

// Longer than a root name may be, and starting with a digit.
const customID = "9-workspace-custom-with-a-long-identifier-over-thirty-chars"

func TestCustomWorkspace_CreatedInTheChosenFolderAndNeverShowsItsPath(t *testing.T) {
	r := newCustomRig(t)
	got, err := r.create(t, customID, "Team", r.grant(t, r.picked))
	if err != nil || got != WorkspaceSaved {
		t.Fatalf("create = %v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(r.picked, "Team", "connections.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.base, "Team")); !os.IsNotExist(err) {
		t.Fatal("the default location was used")
	}
	l := listed(t, r.svc)
	if len(l) != 1 || l[0].DefaultPath || string(l[0].Connections) != "[]" {
		t.Fatalf("list = %+v", l)
	}
	b, _ := json.Marshal(l)
	if strings.Contains(string(b), r.picked) {
		t.Fatalf("path leaked: %s", b)
	}
	if want := "…" + string(filepath.Separator) + "elsewhere"; l[0].Display != want {
		t.Fatalf("display = %q, want %q", l[0].Display, want)
	}
	if ok := mustInvoke(t, r.svc, WorkspacesAccessible, `{"id":"`+customID+`"}`); ok != true {
		t.Fatalf("accessible = %v", ok)
	}
}

func TestCustomWorkspace_RootIsRegisteredAgainAtStart(t *testing.T) {
	r := newCustomRig(t)
	if _, err := r.create(t, customID, "Team", r.grant(t, r.picked)); err != nil {
		t.Fatal(err)
	}
	r.start(t)
	l := listed(t, r.svc)
	if len(l) != 1 || string(l[0].Connections) != "[]" {
		t.Fatalf("after restart: %+v", l)
	}
	// A connection saved now lands in the chosen folder, and its credentials
	// are not in any file.
	payload := `{"workspaceId":"` + customID + `","connection":` + connPayload("Prod", "conn-1", map[string]string{"password": "Hunter2-secret"}, "") + `}`
	if _, err := invoke(t, r.svc, ConnectionsSave, payload); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.picked, "Team", "Prod", "info.json"))
	if err != nil || strings.Contains(string(b), "Hunter2-secret") {
		t.Fatalf("info.json = %s, %v", b, err)
	}
	v := mustInvoke(t, r.svc, ConnectionsList, `{"workspaceId":"`+customID+`"}`)
	if l, _ := v.([]connectionView); len(l) != 1 || l[0].Name != "Prod" {
		t.Fatalf("connections = %v", v)
	}
	if ok := mustInvoke(t, r.svc, ConnectionsAccessible, `{"workspaceId":"`+customID+`","folder":"Prod"}`); ok != true {
		t.Fatalf("connection accessible = %v", ok)
	}
	mustInvoke(t, r.svc, ConnectionsDelete, `{"workspaceId":"`+customID+`","folder":"Prod"}`)
	if _, err := os.Stat(filepath.Join(r.picked, "Team", "Prod")); !os.IsNotExist(err) {
		t.Fatal("connection folder kept")
	}
}

func TestCustomWorkspace_MissingFolderIsInaccessibleNotRecreated(t *testing.T) {
	r := newCustomRig(t)
	if _, err := r.create(t, customID, "Team", r.grant(t, r.picked)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(r.picked); err != nil {
		t.Fatal(err)
	}
	r.start(t)
	if ok := mustInvoke(t, r.svc, WorkspacesAccessible, `{"id":"`+customID+`"}`); ok != false {
		t.Fatalf("accessible = %v", ok)
	}
	if l := listed(t, r.svc); len(l) != 1 || l[0].Connections != nil {
		t.Fatalf("list = %+v", l)
	}
	payload := `{"workspaceId":"` + customID + `","connection":` + connPayload("Prod", "conn-1", nil, "") + `}`
	if _, err := invoke(t, r.svc, ConnectionsSave, payload); err == nil {
		t.Fatal("a connection was saved into a missing folder")
	}
	if _, err := os.Stat(r.picked); !os.IsNotExist(err) {
		t.Fatal("the missing folder was created again")
	}
}

func TestCustomWorkspace_GrantsAreChecked(t *testing.T) {
	r := newCustomRig(t)
	tok := r.grant(t, r.picked)
	if got, err := r.create(t, customID, "Team", tok); err != nil || got != WorkspaceSaved {
		t.Fatalf("create = %v, %v", got, err)
	}
	// Used up.
	if _, err := r.create(t, "workspace-two", "Two", tok); !errors.Is(err, ErrWorkspaceGrant) {
		t.Fatalf("reused token: %v", err)
	}
	// Never issued.
	if _, err := r.create(t, "workspace-two", "Two", strings.Repeat("a", 64)); !errors.Is(err, ErrWorkspaceGrant) {
		t.Fatalf("unknown token: %v", err)
	}
	// A file grant is not a folder grant.
	f := filepath.Join(r.picked, "key.pem")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.dlg.paths = append(r.dlg.paths, f)
	gs, err := r.mgr.ChooseOpenFile(context.Background(), files.ChooseOptions{})
	if err != nil || len(gs) != 1 {
		t.Fatal(gs, err)
	}
	if _, err := r.create(t, "workspace-two", "Two", gs[0].Token); !errors.Is(err, ErrWorkspaceGrant) {
		t.Fatalf("file grant: %v", err)
	}
	if n := len(listed(t, r.svc)); n != 1 {
		t.Fatalf("workspaces = %d", n)
	}
	// The error says nothing about where.
	if _, err := r.create(t, "workspace-two", "Two", tok); err != nil && strings.Contains(err.Error(), r.picked) {
		t.Fatalf("error leaks a path: %v", err)
	}
}

func TestCustomWorkspace_DuplicateNameLeavesNoRoot(t *testing.T) {
	r := newCustomRig(t)
	if err := os.MkdirAll(filepath.Join(r.picked, "Team"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A folder that is already there is not taken over.
	if got, err := r.create(t, customID, "Team", r.grant(t, r.picked)); err != nil || got != WorkspaceDuplicateName {
		t.Fatalf("create = %v, %v", got, err)
	}
	// The same ID can be used again: no root was left behind.
	if got, err := r.create(t, customID, "Other", r.grant(t, r.picked)); err != nil || got != WorkspaceSaved {
		t.Fatalf("second create = %v, %v", got, err)
	}
}

func TestCustomWorkspace_DeleteDropsTheRootSoTheIDCanBeUsedAgain(t *testing.T) {
	r := newCustomRig(t)
	if _, err := r.create(t, customID, "Team", r.grant(t, r.picked)); err != nil {
		t.Fatal(err)
	}
	if ok := mustInvoke(t, r.svc, WorkspacesDelete, `{"id":"`+customID+`","keepFiles":true}`); ok != true {
		t.Fatalf("delete = %v", ok)
	}
	if _, err := os.Stat(filepath.Join(r.picked, "Team", "connections.json")); err != nil {
		t.Fatalf("files were removed with keepFiles: %v", err)
	}
	other := filepath.Join(t.TempDir(), "second")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := r.create(t, customID, "Again", r.grant(t, other)); err != nil || got != WorkspaceSaved {
		t.Fatalf("create after delete = %v, %v", got, err)
	}
	if ok := mustInvoke(t, r.svc, WorkspacesDelete, `{"id":"`+customID+`"}`); ok != true {
		t.Fatalf("delete = %v", ok)
	}
	if _, err := os.Stat(filepath.Join(other, "Again")); !os.IsNotExist(err) {
		t.Fatal("the workspace folder was kept")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("the chosen folder itself was removed")
	}
}

func TestCustomWorkspace_RenameMovesTheFolderInsideTheChosenOne(t *testing.T) {
	r := newCustomRig(t)
	if _, err := r.create(t, customID, "Team", r.grant(t, r.picked)); err != nil {
		t.Fatal(err)
	}
	if ok := mustInvoke(t, r.svc, WorkspacesUpdate, `{"id":"`+customID+`","name":"Squad","color":"#112233"}`); ok != true {
		t.Fatalf("update = %v", ok)
	}
	if _, err := os.Stat(filepath.Join(r.picked, "Squad", "connections.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.picked, "Team")); !os.IsNotExist(err) {
		t.Fatal("the old folder is still there")
	}
}
