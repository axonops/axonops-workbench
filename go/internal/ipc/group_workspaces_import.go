package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// Importing a workspace has two steps because the page shows what is in the
// folder before the user decides. The Electron renderer read the folder
// itself; here the folder grant is used up once, by workspaces:import-inspect,
// which copies the folder into a staging folder of the workspaces root and
// answers with an opaque handle and the names of its connections. The page
// then sends the handle with the choices to workspaces:import, which moves the
// staged folder into place, drops the connections that were not chosen and
// adds the workspace to the list. A handle belongs to the window that got it,
// is used once, and lapses; a staged folder that is not imported is removed
// when it lapses or when the app next starts. The folder is always copied into
// the default location; a workspace cannot be imported in place.
const (
	WorkspacesImportInspect = "workspaces:import-inspect"
	WorkspacesImport        = "workspaces:import"
	WorkspacesImportCancel  = "workspaces:import-cancel"
)

// ErrWorkspaceImport is returned when a folder cannot be imported as a
// workspace: it holds no connections.json, is too large or holds a link or
// special file, or the handle is unknown, used or lapsed.
var ErrWorkspaceImport = errors.New("ipc: workspace cannot be imported")

const (
	importStagePrefix = ".tmp-import-"
	importHandleTTL   = 15 * time.Minute
	importMaxPerWin   = 4
	importMaxPayload  = 8 << 10
	importTimeout     = 5 * time.Minute
)

// importFiles is the part of files.Service the import channels use.
type importFiles interface {
	workspaceFiles
	ImportTree(ctx context.Context, token, root, rel string) error
	List(ctx context.Context, root, rel string) ([]files.Info, error)
}

type inspectImport struct {
	Grant string `json:"grant"`
}

type commitImport struct {
	Handle string `json:"handle"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Color  string `json:"color"`
	// Connections are the folders of the connections to keep.
	Connections []string `json:"connections"`
}

type cancelImport struct {
	Handle string `json:"handle"`
}

type stagedImport struct {
	window  string
	stage   string
	folders map[string]bool
	expires time.Time
}

type importStore struct {
	fs  importFiles
	ws  *workspaceStore
	now func() time.Time
	// afterImport runs once the workspace is listed, to bring the credentials
	// the files may hold under the app's key before the page reads them.
	afterImport func(ctx context.Context, workspaceID string)

	mu     sync.Mutex
	staged map[string]*stagedImport
}

func init() { RegisterGroup("workspace-import", importGroup) }

func importGroup(d *Deps) []Entry {
	if d.Files == nil {
		return nil
	}
	st := &importStore{fs: d.Files, ws: newWorkspaceStore(d.Files), now: time.Now, staged: map[string]*stagedImport{}}
	if d.Keychain != nil && d.Crypto != nil {
		cs := &connectionStore{fs: d.Files, ws: st.ws, kc: d.Keychain, enc: d.Crypto}
		st.afterImport = func(ctx context.Context, id string) { _, _ = cs.list(ctx, listConnections{WorkspaceID: id}) }
	}
	st.sweep(context.Background())
	return importEntries(st)
}

func importEntries(st *importStore) []Entry {
	spec := func(channel string, targets ...string) Spec {
		return Spec{
			Channel: channel, Kind: KindInvoke, Windows: []string{WindowMain},
			MaxPayload: importMaxPayload, Timeout: importTimeout, Targets: targets,
		}
	}
	return []Entry{
		Handle(spec(WorkspacesImportInspect, "files.Service.ImportTree", "files.Service.ReadText", "files.Service.RemoveTree"),
			func(ctx context.Context, c Call, p inspectImport) (Result, error) {
				v, err := st.inspect(ctx, c.Window, p)
				return Result{Value: v}, err
			}),
		Handle(spec(WorkspacesImport, "files.Service.ReadText", "files.Service.WriteText", "files.Service.RemoveTree",
			"files.Service.Rename", "files.Service.Exists"),
			func(ctx context.Context, c Call, p commitImport) (Result, error) {
				v, err := st.commit(ctx, c.Window, p)
				return Result{Value: v}, err
			}),
		Handle(spec(WorkspacesImportCancel, "files.Service.RemoveTree"),
			func(ctx context.Context, c Call, p cancelImport) (Result, error) {
				return Result{Value: true}, st.cancel(ctx, c.Window, p.Handle)
			}),
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func isHandle(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// sweep removes staging folders left by an earlier run.
func (s *importStore) sweep(ctx context.Context) {
	list, err := s.fs.List(ctx, workspacesRoot, ".")
	if err != nil {
		return
	}
	for _, f := range list {
		if strings.HasPrefix(f.Name, importStagePrefix) {
			_ = s.fs.RemoveTree(ctx, workspacesRoot, f.Name)
		}
	}
}

// expire drops the handles that lapsed. The caller holds s.mu.
func (s *importStore) expire(ctx context.Context) {
	now := s.now()
	for h, st := range s.staged {
		if now.After(st.expires) {
			delete(s.staged, h)
			_ = s.fs.RemoveTree(context.WithoutCancel(ctx), workspacesRoot, st.stage)
		}
	}
}

type importedConnection struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
	SCB    bool   `json:"scb,omitempty"`
}

type inspected struct {
	Handle      string               `json:"handle"`
	Connections []importedConnection `json:"connections"`
}

func (s *importStore) inspect(ctx context.Context, window string, p inspectImport) (inspected, error) {
	if p.Grant == "" || len(p.Grant) > 128 {
		return inspected{}, ErrBadPayload
	}
	s.mu.Lock()
	s.expire(ctx)
	n := 0
	for _, st := range s.staged {
		if st.window == window {
			n++
		}
	}
	s.mu.Unlock()
	if n >= importMaxPerWin {
		return inspected{}, ErrWorkspaceImport
	}
	suffix, err := randomHex(8)
	if err != nil {
		return inspected{}, ErrWorkspaceImport
	}
	stage := importStagePrefix + suffix
	if err := s.fs.ImportTree(ctx, p.Grant, workspacesRoot, stage); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return inspected{}, cerr
		}
		if errors.Is(err, files.ErrGrant) {
			return inspected{}, ErrWorkspaceGrant
		}
		return inspected{}, ErrWorkspaceImport
	}
	drop := func() { _ = s.fs.RemoveTree(context.WithoutCancel(ctx), workspacesRoot, stage) }
	conns, err := s.stagedConnections(ctx, stage)
	if err != nil {
		drop()
		return inspected{}, err
	}
	handle, err := randomHex(16)
	if err != nil {
		drop()
		return inspected{}, ErrWorkspaceImport
	}
	out := inspected{Handle: handle, Connections: make([]importedConnection, 0, len(conns))}
	folders := map[string]bool{}
	for _, c := range conns {
		folders[c.Folder] = true
		out.Connections = append(out.Connections, c)
	}
	s.mu.Lock()
	s.staged[handle] = &stagedImport{window: window, stage: stage, folders: folders, expires: s.now().Add(importHandleTTL)}
	s.mu.Unlock()
	return out, nil
}

// stagedConnections reads the staged folder's connections.json and returns
// the connections that can be shown. A folder without the file is not a
// workspace.
func (s *importStore) stagedConnections(ctx context.Context, stage string) ([]importedConnection, error) {
	entries, err := s.readStagedList(ctx, stage)
	if err != nil {
		return nil, err
	}
	var out []importedConnection
	seen := map[string]bool{}
	for _, e := range entries {
		name, folder := e.str("name"), e.str("folder")
		if !plainText(name, maxWorkspaceName) || strings.TrimSpace(name) == "" || checkConnFolder(folder) != nil || seen[strings.ToLower(folder)] {
			continue
		}
		seen[strings.ToLower(folder)] = true
		_, scb := e["scb"]
		out = append(out, importedConnection{Name: name, Folder: folder, SCB: scb})
	}
	return out, nil
}

func (s *importStore) readStagedList(ctx context.Context, stage string) ([]entry, error) {
	txt, err := s.fs.ReadText(ctx, workspacesRoot, stage+"/"+connectionsFile)
	if err != nil || len(txt) > maxConnectionsFile {
		return nil, ErrWorkspaceImport
	}
	if strings.TrimSpace(txt) == "" {
		return nil, nil
	}
	var list []entry
	if json.Unmarshal([]byte(txt), &list) != nil {
		// Electron took a connections file it could not parse as empty.
		return nil, nil
	}
	out := list[:0]
	for _, e := range list {
		if e != nil {
			out = append(out, e)
		}
	}
	return out, nil
}

// take returns a handle's staged import without using it up.
func (s *importStore) take(ctx context.Context, window, handle string) (*stagedImport, error) {
	if !isHandle(handle) {
		return nil, ErrWorkspaceImport
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(ctx)
	st, ok := s.staged[handle]
	if !ok || st.window != window {
		return nil, ErrWorkspaceImport
	}
	return st, nil
}

func (s *importStore) forget(handle string) {
	s.mu.Lock()
	delete(s.staged, handle)
	s.mu.Unlock()
}

func (s *importStore) cancel(ctx context.Context, window, handle string) error {
	st, err := s.take(ctx, window, handle)
	if err != nil {
		return nil // nothing to cancel; the answer does not say which
	}
	s.forget(handle)
	_ = s.fs.RemoveTree(context.WithoutCancel(ctx), workspacesRoot, st.stage)
	return nil
}

func (s *importStore) commit(ctx context.Context, window string, p commitImport) (int, error) {
	if err := checkID(p.ID); err != nil {
		return 0, err
	}
	if err := checkColor(p.Color); err != nil {
		return 0, err
	}
	folder, err := checkName(p.Name)
	if err != nil {
		return 0, err
	}
	if len(p.Connections) > maxConnections {
		return 0, invalid("too many connections")
	}
	st, err := s.take(ctx, window, p.Handle)
	if err != nil {
		return 0, err
	}
	keep := map[string]bool{}
	for _, f := range p.Connections {
		if !st.folders[f] {
			return 0, invalid("connection")
		}
		keep[strings.ToLower(f)] = true
	}

	status, err := s.place(ctx, st, p, folder, keep)
	if err != nil || status != WorkspaceSaved {
		return status, err
	}
	s.forget(p.Handle)
	if s.afterImport != nil {
		s.afterImport(ctx, p.ID)
	}
	return WorkspaceSaved, nil
}

// place moves the staged folder to its final name and lists the workspace.
// A duplicate name or ID is a result, as for workspaces:create, and leaves the
// staged folder for another try.
func (s *importStore) place(ctx context.Context, st *stagedImport, p commitImport, folder string, keep map[string]bool) (int, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	list, err := s.ws.load(ctx)
	if err != nil {
		return 0, err
	}
	if len(list) >= maxWorkspaces {
		return 0, invalid("too many workspaces")
	}
	for _, e := range list {
		if same(e.str("folder"), folder) {
			return WorkspaceDuplicateName, nil
		}
		if same(e.str("id"), p.ID) {
			return WorkspaceDuplicateID, nil
		}
	}
	if taken, err := s.fs.Exists(ctx, workspacesRoot, folder); err != nil {
		return 0, ErrWorkspaceStore
	} else if taken {
		return WorkspaceDuplicateName, nil
	}

	// Keep only the connections that were chosen, and their folders.
	entries, err := s.readStagedList(ctx, st.stage)
	if err != nil {
		return 0, err
	}
	kept := make([]entry, 0, len(entries))
	for _, e := range entries {
		f := e.str("folder")
		if checkConnFolder(f) != nil {
			continue
		}
		if keep[strings.ToLower(f)] {
			// Its files' ciphertexts were made with another machine's key.
			if err := s.fs.RemoveTree(ctx, workspacesRoot, st.stage+"/"+f+"/"+connSecretsFile); err != nil && !errors.Is(err, files.ErrNotFound) {
				return 0, ErrWorkspaceStore
			}
			kept = append(kept, e)
			continue
		}
		if err := s.fs.RemoveTree(ctx, workspacesRoot, st.stage+"/"+f); err != nil && !errors.Is(err, files.ErrNotFound) {
			return 0, ErrWorkspaceStore
		}
	}
	cs := &connectionStore{fs: s.fs}
	if err := cs.saveEntries(ctx, wsLoc{workspacesRoot, st.stage}, kept); err != nil {
		return 0, ErrWorkspaceStore
	}
	if err := s.fs.Rename(ctx, workspacesRoot, st.stage, folder); err != nil {
		if errors.Is(err, files.ErrExists) {
			return WorkspaceDuplicateName, nil
		}
		return 0, ErrWorkspaceStore
	}
	e := entry{}
	e.setStr("id", p.ID)
	e.setStr("name", p.Name)
	e.setStr("color", p.Color)
	e["defaultPath"] = json.RawMessage("true")
	e.setStr("folder", folder)
	if err := s.ws.save(ctx, append(list, e)); err != nil {
		_ = s.fs.Rename(context.WithoutCancel(ctx), workspacesRoot, folder, st.stage)
		return 0, err
	}
	return WorkspaceSaved, nil
}
