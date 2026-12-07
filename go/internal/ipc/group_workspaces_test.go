package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

func workspaceRig(t *testing.T) (*Service, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "workspaces")
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	return serviceOf(t, WindowMain, workspaceEntries(files.NewService(mgr))), dir
}

func invoke(t *testing.T, svc *Service, channel, payload string) (any, error) {
	t.Helper()
	return svc.Invoke(context.Background(), channel, json.RawMessage(payload))
}

func mustInvoke(t *testing.T, svc *Service, channel, payload string) any {
	t.Helper()
	v, err := invoke(t, svc, channel, payload)
	if err != nil {
		t.Fatalf("%s: %v", channel, err)
	}
	return v
}

func listed(t *testing.T, svc *Service) []workspaceView {
	t.Helper()
	v := mustInvoke(t, svc, WorkspacesList, "null")
	l, ok := v.([]workspaceView)
	if !ok {
		t.Fatalf("list returned %T", v)
	}
	return l
}

const addMain = `{"id":"workspace-abc1234567","name":"Main","color":"#0e8cc4"}`

func TestWorkspaces_CreateListPersist(t *testing.T) {
	svc, dir := workspaceRig(t)
	if l := listed(t, svc); len(l) != 0 {
		t.Fatalf("fresh list = %v", l)
	}
	if got := mustInvoke(t, svc, WorkspacesCreate, addMain); got != WorkspaceSaved {
		t.Fatalf("create = %v", got)
	}
	want := []workspaceView{{
		ID: "workspace-abc1234567", Name: "Main", Color: "#0e8cc4", Folder: "Main", DefaultPath: true,
		Connections: json.RawMessage("[]"),
	}}
	if l := listed(t, svc); !reflect.DeepEqual(l, want) {
		t.Fatalf("list = %+v", l)
	}

	// What the page receives: an empty list is present, not dropped, or the
	// card would show the workspace as inaccessible.
	if b, _ := json.Marshal(listed(t, svc)); !strings.Contains(string(b), `"connections":[]`) {
		t.Fatalf("wire form = %s", b)
	}

	// A second service over the same folder is a restart.
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	again := serviceOf(t, WindowMain, workspaceEntries(files.NewService(mgr)))
	if l := listed(t, again); !reflect.DeepEqual(l, want) {
		t.Fatalf("after restart = %+v", l)
	}

	// The shape on disk is the one Electron wrote, and it is private.
	raw, err := os.ReadFile(filepath.Join(dir, "workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk []map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil || len(disk) != 1 {
		t.Fatalf("manifest = %s, %v", raw, err)
	}
	if disk[0]["folder"] != "Main" || disk[0]["defaultPath"] != true || disk[0]["id"] != "workspace-abc1234567" {
		t.Fatalf("entry = %v", disk[0])
	}
	if runtime.GOOS != "windows" {
		for p, mode := range map[string]os.FileMode{
			filepath.Join(dir, "workspaces.json"):          0o600,
			filepath.Join(dir, "Main"):                     0o700,
			filepath.Join(dir, "Main", "connections.json"): 0o600,
		} {
			fi, err := os.Stat(p)
			if err != nil || fi.Mode().Perm() != mode {
				t.Errorf("%s: mode %v, %v; want %v", filepath.Base(p), fi.Mode().Perm(), err, mode)
			}
		}
	}
}

func TestWorkspaces_ListReadsConnections(t *testing.T) {
	svc, dir := workspaceRig(t)
	mustInvoke(t, svc, WorkspacesCreate, addMain)
	cons := `[{"name":"a","folder":"a"},{"name":"b","folder":"b"}]`
	if err := os.WriteFile(filepath.Join(dir, "Main", "connections.json"), []byte(cons), 0o600); err != nil {
		t.Fatal(err)
	}
	var got []map[string]string
	if err := json.Unmarshal(listed(t, svc)[0].Connections, &got); err != nil || len(got) != 2 {
		t.Fatalf("connections = %v, %v", got, err)
	}
	// Electron created the file empty, or left one it could not parse; both
	// are an empty list, not an inaccessible workspace.
	for _, content := range []string{"", "  \n", "{not json", "null"} {
		if err := os.WriteFile(filepath.Join(dir, "Main", "connections.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		c := listed(t, svc)[0].Connections
		if string(c) != "[]" {
			t.Fatalf("content %q: connections = %#v", content, c)
		}
	}
	// A folder that is gone leaves the connections out: the page shows the
	// workspace as inaccessible.
	if err := os.RemoveAll(filepath.Join(dir, "Main")); err != nil {
		t.Fatal(err)
	}
	if c := listed(t, svc)[0].Connections; c != nil {
		t.Fatalf("connections = %#v", c)
	}
	if ok := mustInvoke(t, svc, WorkspacesAccessible, `{"id":"workspace-abc1234567"}`); ok != false {
		t.Fatalf("accessible = %v", ok)
	}
}

func TestWorkspaces_ElectronManifestIsRead(t *testing.T) {
	svc, dir := workspaceRig(t)
	if err := os.MkdirAll(filepath.Join(dir, "Old"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `[{"id":"workspace-old","name":"Old","color":"#112233","defaultPath":true,"folder":"Old","extra":{"keep":1}},
		{"id":"workspace-far","name":"Far","color":"#445566","defaultPath":false,"path":"/home/u/ws","folder":"Far"}]`
	if err := os.WriteFile(filepath.Join(dir, "workspaces.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Old", "connections.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l := listed(t, svc)
	if len(l) != 2 || l[0].Connections == nil || l[1].Connections != nil || l[1].DefaultPath {
		t.Fatalf("list = %+v", l)
	}
	// The custom location is never handed to the page.
	if b, _ := json.Marshal(l); strings.Contains(string(b), "/home/u") {
		t.Fatalf("path leaked: %s", b)
	}
	// Fields this layer does not know survive an update.
	mustInvoke(t, svc, WorkspacesUpdate, `{"id":"workspace-old","name":"Old","color":"#abcdef"}`)
	raw, _ := os.ReadFile(filepath.Join(dir, "workspaces.json"))
	if !strings.Contains(string(raw), `"keep"`) || !strings.Contains(string(raw), "/home/u/ws") || !strings.Contains(string(raw), "#abcdef") {
		t.Fatalf("manifest = %s", raw)
	}
	// A custom entry keeps its folder on a rename of nothing but its colour.
	mustInvoke(t, svc, WorkspacesUpdate, `{"id":"workspace-far","name":"Far","color":"#445566"}`)
	raw, _ = os.ReadFile(filepath.Join(dir, "workspaces.json"))
	if !strings.Contains(string(raw), "/home/u/ws") {
		t.Fatalf("custom path lost: %s", raw)
	}
}

func TestWorkspaces_DuplicatesAreStatuses(t *testing.T) {
	svc, _ := workspaceRig(t)
	mustInvoke(t, svc, WorkspacesCreate, addMain)
	for name, c := range map[string]struct {
		payload string
		want    int
	}{
		"same name":                   {`{"id":"workspace-other00001","name":"Main","color":"#0e8cc4"}`, WorkspaceDuplicateName},
		"name, other case and spaces": {`{"id":"workspace-other00002","name":" m a i n","color":"#0e8cc4"}`, WorkspaceDuplicateName},
		"same id":                     {`{"id":"workspace-abc1234567","name":"Second","color":"#0e8cc4"}`, WorkspaceDuplicateID},
	} {
		if got := mustInvoke(t, svc, WorkspacesCreate, c.payload); got != c.want {
			t.Errorf("%s: %v, want %d", name, got, c.want)
		}
	}
	if n := len(listed(t, svc)); n != 1 {
		t.Fatalf("workspaces = %d", n)
	}
}

func TestWorkspaces_InvalidInput(t *testing.T) {
	svc, dir := workspaceRig(t)
	long := strings.Repeat("n", 101)
	for name, p := range map[string]string{
		"empty id":        `{"id":"","name":"A","color":"#000000"}`,
		"id with slash":   `{"id":"a/b","name":"A","color":"#000000"}`,
		"id traversal":    `{"id":"..","name":"A","color":"#000000"}`,
		"sandbox id":      `{"id":"workspace-sandbox","name":"A","color":"#000000"}`,
		"empty name":      `{"id":"w1","name":"","color":"#000000"}`,
		"blank name":      `{"id":"w1","name":"   ","color":"#000000"}`,
		"long name":       `{"id":"w1","name":"` + long + `","color":"#000000"}`,
		"markup in name":  `{"id":"w1","name":"<img src=x>","color":"#000000"}`,
		"quote in name":   `{"id":"w1","name":"a\"b","color":"#000000"}`,
		"control in name": `{"id":"w1","name":"a\u0007b","color":"#000000"}`,
		"dots name":       `{"id":"w1","name":"..","color":"#000000"}`,
		"slashes only":    `{"id":"w1","name":"///","color":"#000000"}`,
		"manifest name":   `{"id":"w1","name":"workspaces.json","color":"#000000"}`,
		"bad color":       `{"id":"w1","name":"A","color":"red"}`,
		"css in color":    `{"id":"w1","name":"A","color":"#000000;x:y"}`,
		"missing color":   `{"id":"w1","name":"A"}`,
		"unknown field":   `{"id":"w1","name":"A","color":"#000000","path":"/etc"}`,
		"folder field":    `{"id":"w1","name":"A","color":"#000000","folder":"../x"}`,
		"wrong type":      `{"id":"w1","name":5,"color":"#000000"}`,
		"trailing":        `{"id":"w1","name":"A","color":"#000000"} {}`,
		"not json":        `{`,
	} {
		_, err := invoke(t, svc, WorkspacesCreate, p)
		if !errors.Is(err, ErrWorkspaceInvalid) && !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := invoke(t, svc, WorkspacesCreate, `{"id":"w1","name":"`+strings.Repeat("x", 5000)+`","color":"#000000"}`); !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("large payload: %v", err)
	}
	if n := len(listed(t, svc)); n != 0 {
		t.Fatalf("workspaces = %d", n)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("something was written: %v", es)
	}
}

func TestWorkspaces_NameBecomesOneSafeFolder(t *testing.T) {
	svc, dir := workspaceRig(t)
	mustInvoke(t, svc, WorkspacesCreate, `{"id":"w1","name":"../../etc/passwd","color":"#000000"}`)
	l := listed(t, svc)
	if len(l) != 1 || l[0].Folder != "....etcpasswd" || l[0].Name != "../../etc/passwd" {
		t.Fatalf("list = %+v", l)
	}
	if _, err := os.Stat(filepath.Join(dir, "....etcpasswd", "connections.json")); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaces_DamagedManifestIsNeverReplaced(t *testing.T) {
	svc, dir := workspaceRig(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "workspaces.json")
	if err := os.WriteFile(p, []byte("[{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := listed(t, svc); len(l) != 0 {
		t.Fatalf("list = %v", l)
	}
	if _, err := invoke(t, svc, WorkspacesCreate, addMain); !errors.Is(err, ErrWorkspaceStore) {
		t.Fatalf("create = %v", err)
	}
	if got, _ := os.ReadFile(p); string(got) != "[{broken" {
		t.Fatalf("manifest replaced: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "Main")); err == nil {
		t.Fatal("folder created")
	}
}

func TestWorkspaces_UnrelatedFolderIsNotTakenOver(t *testing.T) {
	svc, dir := workspaceRig(t)
	if err := os.MkdirAll(filepath.Join(dir, "Main"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := mustInvoke(t, svc, WorkspacesCreate, addMain); got != WorkspaceDuplicateName {
		t.Fatalf("create = %v", got)
	}
}

func TestWorkspaces_TamperedManifestFolderIsNotFollowed(t *testing.T) {
	svc, dir := workspaceRig(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(filepath.Dir(dir), "outside")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "connections.json"), []byte(`[{"name":"x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := `[{"id":"w1","name":"X","color":"#000000","defaultPath":true,"folder":"../outside"}]`
	if err := os.WriteFile(filepath.Join(dir, "workspaces.json"), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := listed(t, svc); len(l) != 1 || l[0].Connections != nil || l[0].Folder != "" {
		t.Fatalf("list = %+v", l)
	}
	if _, err := invoke(t, svc, WorkspacesDelete, `{"id":"w1"}`); !errors.Is(err, ErrWorkspaceStore) {
		t.Fatalf("delete = %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("folder outside the root was touched")
	}
}

func TestWorkspaces_UpdateRenamesTheFolder(t *testing.T) {
	svc, dir := workspaceRig(t)
	mustInvoke(t, svc, WorkspacesCreate, addMain)
	mustInvoke(t, svc, WorkspacesCreate, `{"id":"w2","name":"Other","color":"#000000"}`)
	if got := mustInvoke(t, svc, WorkspacesUpdate, `{"id":"workspace-abc1234567","name":"Renamed","color":"#ffffff"}`); got != true {
		t.Fatalf("update = %v", got)
	}
	l := listed(t, svc)
	if l[0].Name != "Renamed" || l[0].Folder != "Renamed" || l[0].Color != "#ffffff" || l[0].Connections == nil {
		t.Fatalf("list = %+v", l[0])
	}
	if _, err := os.Stat(filepath.Join(dir, "Main")); err == nil {
		t.Fatal("old folder is still there")
	}
	// A name another workspace has is refused as a result, not an error.
	if got := mustInvoke(t, svc, WorkspacesUpdate, `{"id":"workspace-abc1234567","name":"other","color":"#ffffff"}`); got != false {
		t.Fatalf("duplicate update = %v", got)
	}
	if _, err := invoke(t, svc, WorkspacesUpdate, `{"id":"nope","name":"A","color":"#ffffff"}`); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("unknown id = %v", err)
	}
	if _, err := invoke(t, svc, WorkspacesUpdate, `{"id":"w2","name":"","color":"#ffffff"}`); !errors.Is(err, ErrWorkspaceInvalid) {
		t.Fatalf("invalid update = %v", err)
	}
}

func TestWorkspaces_Delete(t *testing.T) {
	svc, dir := workspaceRig(t)
	mustInvoke(t, svc, WorkspacesCreate, addMain)
	mustInvoke(t, svc, WorkspacesCreate, `{"id":"w2","name":"Keep","color":"#000000"}`)
	if got := mustInvoke(t, svc, WorkspacesDelete, `{"id":"workspace-abc1234567"}`); got != true {
		t.Fatalf("delete = %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "Main")); err == nil {
		t.Fatal("folder not removed")
	}
	if got := mustInvoke(t, svc, WorkspacesDelete, `{"id":"w2","keepFiles":true}`); got != true {
		t.Fatalf("delete = %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "Keep")); err != nil {
		t.Fatal("folder removed although files are kept")
	}
	if l := listed(t, svc); len(l) != 0 {
		t.Fatalf("list = %+v", l)
	}
	if _, err := invoke(t, svc, WorkspacesDelete, `{"id":"w2"}`); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}

func TestWorkspaces_OnlyTheMainWindow(t *testing.T) {
	entries := workspaceEntries(nil)
	for _, w := range []string{WindowIntro, "", "other"} {
		svc := serviceOf(t, w, entries)
		for _, ch := range []string{WorkspacesList, WorkspacesCreate, WorkspacesUpdate, WorkspacesDelete, WorkspacesAccessible} {
			if _, err := svc.Invoke(context.Background(), ch, nil); !errors.Is(err, ErrForbiddenWindow) {
				t.Errorf("window %q, %s: %v", w, ch, err)
			}
		}
	}
}

func TestWorkspaces_ErrorsCarryNoPathOrContent(t *testing.T) {
	svc, dir := workspaceRig(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspaces.json"), []byte("secret-host.example{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := invoke(t, svc, WorkspacesCreate, addMain)
	if err == nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "secret-host") {
		t.Fatalf("err = %v", err)
	}
}

func TestWorkspaces_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range workspaceEntries(nil) {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"files": reflect.TypeFor[*files.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
}

func TestWorkspaces_ConcurrentCreatesAreAllKept(t *testing.T) {
	svc, _ := workspaceRig(t)
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			p := `{"id":"w` + string(rune('a'+i)) + `","name":"N` + string(rune('a'+i)) + `","color":"#000000"}`
			_, err := invoke(t, svc, WorkspacesCreate, p)
			done <- err
		}(i)
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := len(listed(t, svc)); n != 8 {
		t.Fatalf("workspaces = %d", n)
	}
}
