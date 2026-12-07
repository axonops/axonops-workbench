package toolpaths

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type memConfig struct {
	vals   map[string]string
	setErr error
}

func (c *memConfig) Get(_ context.Context, sect, key string) (string, bool, error) {
	v, ok := c.vals[sect+"."+key]
	return v, ok, nil
}

func (c *memConfig) Set(_ context.Context, sect, key, value string) error {
	if c.setErr != nil {
		return c.setErr
	}
	c.vals[sect+"."+key] = value
	return nil
}

// grants hands out the folder a test "picked", once.
type grants struct {
	dirs map[string]string
}

func (g *grants) pick(dir string) string {
	if g.dirs == nil {
		g.dirs = map[string]string{}
	}
	tok := "tok" + string(rune('a'+len(g.dirs)))
	g.dirs[tok] = dir
	return tok
}

func (g *grants) TakeFolder(_ context.Context, token string) (string, error) {
	d, ok := g.dirs[token]
	delete(g.dirs, token)
	if !ok {
		return "", errors.New("no such grant")
	}
	return d, nil
}

type env struct {
	t      *testing.T
	m      *Manager
	cfg    *memConfig
	grants *grants
	// bad is the folder the guard refuses.
	bad string
}

func newEnv(t *testing.T, opts ...Option) *env {
	t.Helper()
	e := &env{t: t, cfg: &memConfig{vals: map[string]string{}}, grants: &grants{}, bad: realDir(t)}
	all := append([]Option{
		WithConfig(e.cfg), WithFolders(e.grants),
		WithGuard(func(dir string) bool { return dir == e.bad || strings.HasPrefix(dir, e.bad+string(os.PathSeparator)) }),
	}, opts...)
	e.m = NewManager(all...)
	return e
}

// realDir is a temporary folder with its links resolved (macOS temp folders
// are links).
func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func tool(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestManager_Add_ChecksTheFolder(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, e *env) string
		status Status
	}{
		{"folder with the tool", func(t *testing.T, e *env) string {
			d := realDir(t)
			tool(t, d, "docker", 0o755)
			return d
		}, StatusOK},
		{"missing folder", func(t *testing.T, e *env) string { return filepath.Join(realDir(t), "gone") }, StatusMissing},
		{"a file, not a folder", func(t *testing.T, e *env) string {
			return tool(t, realDir(t), "docker", 0o755)
		}, StatusNotFolder},
		{"path through a file", func(t *testing.T, e *env) string {
			return filepath.Join(tool(t, realDir(t), "docker", 0o755), "sub")
		}, StatusNotFolder},
		{"relative", func(*testing.T, *env) string { return "bin" }, StatusRelative},
		{"tool not executable", func(t *testing.T, e *env) string {
			d := realDir(t)
			tool(t, d, "docker", 0o644)
			return d
		}, StatusNoTool},
		{"no tool in it", func(t *testing.T, e *env) string { return realDir(t) }, StatusNoTool},
		{"tool is a folder", func(t *testing.T, e *env) string {
			d := realDir(t)
			if err := os.Mkdir(filepath.Join(d, "docker"), 0o755); err != nil {
				t.Fatal(err)
			}
			return d
		}, StatusNoTool},
		{"the other tool only", func(t *testing.T, e *env) string {
			d := realDir(t)
			tool(t, d, "podman", 0o755)
			return d
		}, StatusNoTool},
		{"protected folder", func(t *testing.T, e *env) string {
			tool(t, e.bad, "docker", 0o755)
			return e.bad
		}, StatusProtected},
		{"inside a protected folder", func(t *testing.T, e *env) string {
			d := filepath.Join(e.bad, "bin")
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
			tool(t, d, "docker", 0o755)
			return d
		}, StatusProtected},
		{"tool is a link into a protected folder", func(t *testing.T, e *env) string {
			real := tool(t, e.bad, "payload", 0o755)
			d := realDir(t)
			if err := os.Symlink(real, filepath.Join(d, "docker")); err != nil {
				t.Fatal(err)
			}
			return d
		}, StatusProtected},
		{"quote in the name", func(t *testing.T, e *env) string {
			d := filepath.Join(realDir(t), `a"b`)
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
			tool(t, d, "docker", 0o755)
			return d
		}, StatusInvalid},
		{"separator in the name", func(t *testing.T, e *env) string {
			d := filepath.Join(realDir(t), "a|b")
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
			return d
		}, StatusInvalid},
		{"too long", func(t *testing.T, e *env) string { return "/" + strings.Repeat("a", 1100) }, StatusInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			dir := c.setup(t, e)
			res, err := e.m.Add(context.Background(), Docker, e.grants.pick(dir))
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != c.status {
				t.Fatalf("status %q, want %q", res.Status, c.status)
			}
			stored := e.cfg.vals[section+".docker"]
			if (c.status == StatusOK) != (stored != "") {
				t.Fatalf("stored %q for status %q", stored, res.Status)
			}
		})
	}
}

func TestManager_Add_StoresTheResolvedFolderOfALink(t *testing.T) {
	e := newEnv(t)
	real := realDir(t)
	tool(t, real, "docker", 0o755)
	link := filepath.Join(realDir(t), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	// The grant carries a folder already resolved; a link in the stored list
	// (older versions) is resolved when it is checked.
	res, err := e.m.Add(context.Background(), Docker, e.grants.pick(real))
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%v %v", res, err)
	}
	e.cfg.vals[section+".podman"] = link
	tools, err := e.m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := tools[1].Folders[0]; got.Path != link || got.Status != StatusNoTool {
		t.Fatalf("a link to a folder with no podman: %+v", got)
	}
	tool(t, real, "podman", 0o755)
	tools, _ = e.m.List(context.Background())
	if got := tools[1].Folders[0]; got.Status != StatusOK {
		t.Fatalf("a link to a good folder: %+v", got)
	}
}

func TestManager_Add_LinkToAProtectedFolderIsRefused(t *testing.T) {
	e := newEnv(t)
	tool(t, e.bad, "docker", 0o755)
	link := filepath.Join(realDir(t), "link")
	if err := os.Symlink(e.bad, link); err != nil {
		t.Fatal(err)
	}
	e.cfg.vals[section+".docker"] = link
	tools, _ := e.m.List(context.Background())
	if got := tools[0].Folders[0].Status; got != StatusProtected {
		t.Fatalf("status %q", got)
	}
}

func TestManager_Add_DuplicateAndLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	d := realDir(t)
	tool(t, d, "docker", 0o755)
	if res, _ := e.m.Add(ctx, Docker, e.grants.pick(d)); res.Status != StatusOK {
		t.Fatalf("first add %q", res.Status)
	}
	if res, _ := e.m.Add(ctx, Docker, e.grants.pick(d)); res.Status != StatusDuplicate {
		t.Fatalf("second add %q", res.Status)
	}
	if n := strings.Count(e.cfg.vals[section+".docker"], "|"); n != 0 {
		t.Fatalf("stored %q", e.cfg.vals[section+".docker"])
	}
	// The same folder for the other tool is a different list.
	tool(t, d, "podman", 0o755)
	if res, _ := e.m.Add(ctx, Podman, e.grants.pick(d)); res.Status != StatusOK {
		t.Fatalf("podman add %q", res.Status)
	}

	var full []string
	for i := 0; i < MaxFolders-1; i++ {
		full = append(full, filepath.Join(realDir(t), "x"))
	}
	e.cfg.vals[section+".docker"] = d + "|" + strings.Join(full, "|")
	more := realDir(t)
	tool(t, more, "docker", 0o755)
	if res, _ := e.m.Add(ctx, Docker, e.grants.pick(more)); res.Status != StatusTooMany {
		t.Fatalf("add over the limit %q", res.Status)
	}
}

func TestManager_Add_Refusals(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.m.Add(ctx, "evil", "tok"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown tool: %v", err)
	}
	if _, err := e.m.Add(ctx, Docker, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("no grant: %v", err)
	}
	if _, err := e.m.Add(ctx, Docker, "not-a-grant"); !errors.Is(err, ErrGrant) {
		t.Fatalf("unknown grant: %v", err)
	}
	d := realDir(t)
	tool(t, d, "docker", 0o755)
	tok := e.grants.pick(d)
	if _, err := e.m.Add(ctx, Docker, tok); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Add(ctx, Docker, tok); !errors.Is(err, ErrGrant) {
		t.Fatalf("used grant: %v", err)
	}
	tool(t, d, "podman", 0o755)
	e.cfg.setErr = errors.New("disk full at /secret/path")
	if _, err := e.m.Add(ctx, Podman, e.grants.pick(d)); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("write failure: %v", err)
	}
	if _, err := NewManager().Add(ctx, Docker, "t"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no config: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.m.Add(cancelled, Docker, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestManager_Add_WindowsNamesTheToolWithExe(t *testing.T) {
	e := newEnv(t, WithGOOS("windows"))
	d := realDir(t)
	// No executable bit on Windows; the suffix is what counts.
	tool(t, d, "docker.exe", 0o644)
	if res, _ := e.m.Add(context.Background(), Docker, e.grants.pick(d)); res.Status != StatusOK {
		t.Fatalf("status %q", res.Status)
	}
	d2 := realDir(t)
	tool(t, d2, "docker", 0o755)
	if res, _ := e.m.Add(context.Background(), Docker, e.grants.pick(d2)); res.Status != StatusNoTool {
		t.Fatalf("a file without .exe: %q", res.Status)
	}
}

func TestManager_List_ShowsLegacyEntriesWithTheirStatus(t *testing.T) {
	e := newEnv(t)
	good := realDir(t)
	tool(t, good, "docker", 0o755)
	e.cfg.vals[section+".docker"] = good + "||relative/dir|" + filepath.Join(good, "gone") + `|/x"y`
	tools, err := e.m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []Status
	for _, f := range tools[0].Folders {
		got = append(got, f.Status)
		if len(f.ID) != idLen {
			t.Fatalf("id %q", f.ID)
		}
	}
	want := []Status{StatusOK, StatusRelative, StatusMissing, StatusInvalid}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if len(tools) != 2 || tools[0].Tool != Docker || tools[1].Tool != Podman || tools[1].Folders == nil {
		t.Fatalf("tools %+v", tools)
	}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeFor[*Service]()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	if want := []string{"Add", "List", "Remove"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("methods %v, want %v", got, want)
	}
	if _, embedded := reflect.TypeFor[Service]().FieldByName("Manager"); embedded {
		t.Fatal("Service embeds the Manager")
	}
}

func TestManager_Remove(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	good := realDir(t)
	tool(t, good, "docker", 0o755)
	e.cfg.vals[section+".docker"] = good + "|relative/dir|" + good
	tools, _ := e.m.List(ctx)
	badID := tools[0].Folders[1].ID

	if _, err := e.m.Remove(ctx, "evil", badID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown tool: %v", err)
	}
	if _, err := e.m.Remove(ctx, Docker, good); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a path instead of an id: %v", err)
	}
	if _, err := e.m.Remove(ctx, Docker, strings.Repeat("0", idLen)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	if _, err := e.m.Remove(ctx, Podman, badID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("id of another tool's list: %v", err)
	}
	tools, err := e.m.Remove(ctx, Docker, badID)
	if err != nil || len(tools[0].Folders) != 2 {
		t.Fatalf("%+v %v", tools, err)
	}
	// Both copies of the good folder go with one ID.
	tools, err = e.m.Remove(ctx, Docker, tools[0].Folders[0].ID)
	if err != nil || len(tools[0].Folders) != 0 || e.cfg.vals[section+".docker"] != "" {
		t.Fatalf("%+v %v %q", tools, err, e.cfg.vals[section+".docker"])
	}
}
