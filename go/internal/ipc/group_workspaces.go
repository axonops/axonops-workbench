package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// The renderer kept its workspaces with Node's fs: data/workspaces/
// workspaces.json lists them and each one has a folder beside it with a
// connections.json. These channels have no Electron counterpart; they are
// what the renderer's workspaces module calls instead. Everything goes
// through the sandboxed files service and its "workspaces" root, so no path
// comes from the renderer: a workspace is named by its ID, and its folder is
// derived here from its name. Workspaces that live in a folder of the user's
// choosing are not handled (they would need a folder grant); they are listed
// without connections, which the page shows as inaccessible.
const (
	WorkspacesList       = "workspaces:list"
	WorkspacesCreate     = "workspaces:create"
	WorkspacesUpdate     = "workspaces:update"
	WorkspacesDelete     = "workspaces:delete"
	WorkspacesAccessible = "workspaces:accessible"
)

// Results of workspaces:create, as the renderer's saveWorkspace returned them.
const (
	WorkspaceSaved         = 1
	WorkspaceDuplicateName = -1
	WorkspaceDuplicateID   = -2
)

// Errors of the workspace channels. They carry nothing from the store.
var (
	// ErrWorkspaceInvalid is returned when a field is out of its range.
	ErrWorkspaceInvalid = errors.New("ipc: invalid workspace")
	// ErrWorkspaceNotFound is returned when no workspace has the ID.
	ErrWorkspaceNotFound = errors.New("ipc: workspace not found")
	// ErrWorkspaceStore is returned when the workspace list cannot be read
	// or written. It is also returned when the stored list is damaged: it is
	// never replaced, so nothing is lost by a failed call.
	ErrWorkspaceStore = errors.New("ipc: workspace store unavailable")
	// ErrWorkspaceCustomPath is returned for a workspace in a folder of the
	// user's choosing, which this layer does not manage yet.
	ErrWorkspaceCustomPath = errors.New("ipc: workspace in a custom folder is not supported")
)

const (
	workspacesRoot      = files.RootWorkspaces
	workspacesManifest  = "workspaces.json"
	connectionsFile     = "connections.json"
	sandboxWorkspaceID  = "workspace-sandbox"
	maxWorkspaces       = 500
	maxWorkspaceName    = 100
	maxWorkspacePayload = 4 << 10
)

var (
	workspaceIDRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	workspaceColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	// sanitize-filename's rules, which named the folder in the Electron app.
	folderIllegalRe  = regexp.MustCompile(`[/?<>\\:*|"]`)
	folderControlRe  = regexp.MustCompile(`[\x00-\x1f\x{80}-\x{9f}]`)
	folderReservedRe = regexp.MustCompile(`^\.+$`)
	folderWindowsRe  = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)
	folderTrailingRe = regexp.MustCompile(`[. ]+$`)
	spaceRe          = regexp.MustCompile(`\s+`)
)

func init() { RegisterGroup("workspaces", workspacesGroup) }

// workspaceFiles is the part of files.Service the channels use.
type workspaceFiles interface {
	ReadText(ctx context.Context, root, rel string) (string, error)
	WriteText(ctx context.Context, root, rel, text string) error
	Mkdir(ctx context.Context, root, rel string) error
	Exists(ctx context.Context, root, rel string) (bool, error)
	RemoveTree(ctx context.Context, root, rel string) error
	Rename(ctx context.Context, root, from, to string) error
}

type createWorkspace struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type updateWorkspace struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type deleteWorkspace struct {
	ID        string `json:"id"`
	KeepFiles bool   `json:"keepFiles"`
}

type workspaceRef struct {
	ID string `json:"id"`
}

// workspaceView is what the renderer gets for one workspace. Connections is
// absent when the workspace's folder cannot be read.
type workspaceView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Folder      string `json:"folder"`
	DefaultPath bool   `json:"defaultPath"`
	// Connections is a JSON array, "[]" when there are none; nil (and so
	// absent) means the folder cannot be read. A slice would lose its
	// emptiness to omitempty.
	Connections json.RawMessage `json:"connections,omitempty"`
}

// A manifest entry is kept as it is on disk so that fields this layer does
// not know survive an update.
type entry map[string]json.RawMessage

func (e entry) str(k string) string {
	var s string
	_ = json.Unmarshal(e[k], &s)
	return s
}

func (e entry) isDefault() bool {
	var b bool
	if raw, ok := e["defaultPath"]; !ok || json.Unmarshal(raw, &b) != nil {
		return false
	}
	return b
}

func (e entry) setStr(k, v string) { e[k], _ = json.Marshal(v) }

// dataMu serialises everything that reads or writes the workspaces' files, the
// list and the connections inside the folders, so a connection is never
// written into a folder that is being renamed or removed.
var dataMu sync.Mutex

type workspaceStore struct {
	fs workspaceFiles
}

func newWorkspaceStore(f workspaceFiles) *workspaceStore { return &workspaceStore{fs: f} }

func workspacesGroup(d *Deps) []Entry { return workspaceEntries(d.Files) }

func workspaceEntries(f workspaceFiles) []Entry {
	st := newWorkspaceStore(f)
	spec := func(channel string) Spec {
		return Spec{
			Channel: channel, Kind: KindInvoke, Windows: []string{WindowMain},
			MaxPayload: maxWorkspacePayload,
		}
	}
	listSpec := spec(WorkspacesList)
	listSpec.Targets = []string{"files.Service.ReadText"}
	createSpec := spec(WorkspacesCreate)
	createSpec.Targets = []string{"files.Service.ReadText", "files.Service.Mkdir", "files.Service.WriteText", "files.Service.Exists", "files.Service.RemoveTree"}
	updateSpec := spec(WorkspacesUpdate)
	updateSpec.Targets = []string{"files.Service.ReadText", "files.Service.Rename", "files.Service.WriteText"}
	deleteSpec := spec(WorkspacesDelete)
	deleteSpec.Targets = []string{"files.Service.ReadText", "files.Service.RemoveTree", "files.Service.WriteText"}
	accSpec := spec(WorkspacesAccessible)
	accSpec.Targets = []string{"files.Service.ReadText", "files.Service.Exists"}

	return []Entry{
		Handle(listSpec, func(ctx context.Context, _ Call, _ None) (Result, error) {
			v, err := st.list(ctx)
			return Result{Value: v}, err
		}),
		Handle(createSpec, func(ctx context.Context, _ Call, p createWorkspace) (Result, error) {
			v, err := st.create(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(updateSpec, func(ctx context.Context, _ Call, p updateWorkspace) (Result, error) {
			v, err := st.update(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(deleteSpec, func(ctx context.Context, _ Call, p deleteWorkspace) (Result, error) {
			v, err := st.remove(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(accSpec, func(ctx context.Context, _ Call, p workspaceRef) (Result, error) {
			v, err := st.accessible(ctx, p.ID)
			return Result{Value: v}, err
		}),
	}
}

// ---- validation ----

func invalid(why string) error { return fmt.Errorf("%w: %s", ErrWorkspaceInvalid, why) }

func checkID(id string) error {
	if !workspaceIDRe.MatchString(id) || id == sandboxWorkspaceID {
		return invalid("id")
	}
	return nil
}

func checkColor(c string) error {
	if !workspaceColorRe.MatchString(c) {
		return invalid("color")
	}
	return nil
}

// checkName accepts what a person can type into a text box: no control
// characters, no angle brackets or double quotes (the renderer builds its cards from HTML
// strings), and a folder name must come out of it.
func checkName(name string) (folder string, err error) {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > maxWorkspaceName || !utf8.ValidString(name) {
		return "", invalid("name")
	}
	for _, r := range name {
		if unicode.IsControl(r) || strings.ContainsRune(`<>"`, r) {
			return "", invalid("name")
		}
	}
	folder = folderName(name)
	if err := checkFolder(folder); err != nil {
		return "", err
	}
	return folder, nil
}

// folderName is sanitize-filename: what names a workspace's folder.
func folderName(name string) string {
	s := folderIllegalRe.ReplaceAllString(name, "")
	s = folderControlRe.ReplaceAllString(s, "")
	s = folderReservedRe.ReplaceAllString(s, "")
	s = folderWindowsRe.ReplaceAllString(s, "")
	s = folderTrailingRe.ReplaceAllString(s, "")
	if len(s) > 255 {
		s = s[:255]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// checkFolder is for a folder name derived from a name and for one read from
// the stored list: a single plain component that is not the list itself.
func checkFolder(f string) error {
	if f == "" || f == "." || f == ".." || len(f) > 255 || !utf8.ValidString(f) ||
		folderIllegalRe.MatchString(f) || folderControlRe.MatchString(f) ||
		strings.EqualFold(f, workspacesManifest) || strings.HasPrefix(f, ".tmp") {
		return invalid("folder")
	}
	return nil
}

// same is the renderer's manipulateText: spaces gone, lower case.
func same(a, b string) bool {
	return strings.EqualFold(spaceRe.ReplaceAllString(a, ""), spaceRe.ReplaceAllString(b, ""))
}

// ---- storage ----

// load returns the stored list. A missing or blank file is an empty list; a
// damaged one is an error, so that a write never replaces it.
func (s *workspaceStore) load(ctx context.Context) ([]entry, error) {
	txt, err := s.fs.ReadText(ctx, workspacesRoot, workspacesManifest)
	if errors.Is(err, files.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrWorkspaceStore
	}
	if strings.TrimSpace(txt) == "" {
		return nil, nil
	}
	var list []entry
	dec := json.NewDecoder(strings.NewReader(txt))
	if err := dec.Decode(&list); err != nil {
		return nil, ErrWorkspaceStore
	}
	for _, e := range list {
		if e.str("id") == "" {
			return nil, ErrWorkspaceStore
		}
	}
	return list, nil
}

func (s *workspaceStore) save(ctx context.Context, list []entry) error {
	if list == nil {
		list = []entry{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "    ")
	if err := enc.Encode(list); err != nil {
		return ErrWorkspaceStore
	}
	if err := s.fs.WriteText(ctx, workspacesRoot, workspacesManifest, buf.String()); err != nil {
		return ErrWorkspaceStore
	}
	return nil
}

// connections returns the connections of a workspace in the default
// location. ok is false when the folder cannot be read.
func (s *workspaceStore) connections(ctx context.Context, e entry) (list []json.RawMessage, ok bool) {
	folder := e.str("folder")
	if !e.isDefault() || checkFolder(folder) != nil {
		return nil, false
	}
	txt, err := s.fs.ReadText(ctx, workspacesRoot, folder+"/"+connectionsFile)
	if err != nil {
		return nil, false
	}
	if strings.TrimSpace(txt) == "" {
		return []json.RawMessage{}, true
	}
	if err := json.Unmarshal([]byte(txt), &list); err != nil || list == nil {
		// Electron treated a connections file it could not parse as empty.
		return []json.RawMessage{}, true
	}
	// Only what names a connection is handed over; the connections:list
	// channel is the way to the rest, and the one that keeps credentials out.
	out := make([]json.RawMessage, 0, len(list))
	for _, raw := range list {
		var c entry
		if json.Unmarshal(raw, &c) != nil || c == nil {
			continue
		}
		name, folder := c.str("name"), c.str("folder")
		if !plainText(name, maxWorkspaceName) || checkConnFolder(folder) != nil {
			continue
		}
		v := map[string]any{"name": name, "folder": folder}
		if _, scb := c["scb"]; scb {
			v["scb"] = true
		}
		b, _ := json.Marshal(v)
		out = append(out, b)
	}
	return out, true
}

func (s *workspaceStore) list(ctx context.Context) ([]workspaceView, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	entries, err := s.load(ctx)
	if err != nil {
		// Electron answered an unreadable list with an empty one.
		return []workspaceView{}, nil
	}
	out := make([]workspaceView, 0, len(entries))
	for _, e := range entries {
		v := workspaceView{
			ID: e.str("id"), Name: e.str("name"), Color: e.str("color"),
			Folder: e.str("folder"), DefaultPath: e.isDefault(),
		}
		// Only values the page can safely put into its markup are handed over.
		if checkColor(v.Color) != nil {
			v.Color = ""
		}
		if checkFolder(v.Folder) != nil {
			v.Folder = ""
		}
		if c, ok := s.connections(ctx, e); ok {
			v.Connections, _ = json.Marshal(c)
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *workspaceStore) create(ctx context.Context, p createWorkspace) (int, error) {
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
	dataMu.Lock()
	defer dataMu.Unlock()
	list, err := s.load(ctx)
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
	// A folder that is there without a list entry is not taken over.
	if taken, err := s.fs.Exists(ctx, workspacesRoot, folder); err != nil {
		return 0, ErrWorkspaceStore
	} else if taken {
		return WorkspaceDuplicateName, nil
	}
	if err := s.fs.Mkdir(ctx, workspacesRoot, folder); err != nil {
		return 0, ErrWorkspaceStore
	}
	rollback := func() { _ = s.fs.RemoveTree(context.WithoutCancel(ctx), workspacesRoot, folder) }
	if err := s.fs.WriteText(ctx, workspacesRoot, folder+"/"+connectionsFile, "[]\n"); err != nil {
		rollback()
		return 0, ErrWorkspaceStore
	}
	e := entry{}
	e.setStr("id", p.ID)
	e.setStr("name", p.Name)
	e.setStr("color", p.Color)
	e["defaultPath"] = json.RawMessage("true")
	e.setStr("folder", folder)
	// The list is written last: until then the new folder is unreferenced.
	if err := s.save(ctx, append(list, e)); err != nil {
		rollback()
		return 0, err
	}
	return WorkspaceSaved, nil
}

func find(list []entry, id string) int {
	for i, e := range list {
		if e.str("id") == id {
			return i
		}
	}
	return -1
}

func (s *workspaceStore) update(ctx context.Context, p updateWorkspace) (bool, error) {
	if err := checkID(p.ID); err != nil {
		return false, err
	}
	if err := checkColor(p.Color); err != nil {
		return false, err
	}
	folder, err := checkName(p.Name)
	if err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	list, err := s.load(ctx)
	if err != nil {
		return false, err
	}
	i := find(list, p.ID)
	if i < 0 {
		return false, ErrWorkspaceNotFound
	}
	if !list[i].isDefault() {
		return false, ErrWorkspaceCustomPath
	}
	old := list[i].str("folder")
	if err := checkFolder(old); err != nil {
		return false, ErrWorkspaceStore
	}
	if old != folder {
		for j, e := range list {
			if j != i && same(e.str("folder"), folder) {
				return false, nil
			}
		}
		if err := s.fs.Rename(ctx, workspacesRoot, old, folder); err != nil {
			if errors.Is(err, files.ErrExists) {
				return false, nil
			}
			if !errors.Is(err, files.ErrNotFound) { // a folder that is gone is not a reason to refuse
				return false, ErrWorkspaceStore
			}
		}
	}
	list[i].setStr("name", p.Name)
	list[i].setStr("color", p.Color)
	list[i].setStr("folder", folder)
	if err := s.save(ctx, list); err != nil {
		if old != folder {
			_ = s.fs.Rename(context.WithoutCancel(ctx), workspacesRoot, folder, old)
		}
		return false, err
	}
	return true, nil
}

func (s *workspaceStore) remove(ctx context.Context, p deleteWorkspace) (bool, error) {
	if err := checkID(p.ID); err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	list, err := s.load(ctx)
	if err != nil {
		return false, err
	}
	i := find(list, p.ID)
	if i < 0 {
		return false, ErrWorkspaceNotFound
	}
	// Files in a folder of the user's choosing are never touched here.
	if !p.KeepFiles && list[i].isDefault() {
		folder := list[i].str("folder")
		if err := checkFolder(folder); err != nil {
			return false, ErrWorkspaceStore
		}
		if err := s.fs.RemoveTree(ctx, workspacesRoot, folder); err != nil && !errors.Is(err, files.ErrNotFound) {
			return false, ErrWorkspaceStore
		}
	}
	rest := append(append([]entry{}, list[:i]...), list[i+1:]...)
	if err := s.save(ctx, rest); err != nil {
		return false, err
	}
	return true, nil
}

// accessible says whether the workspace's folder can still be read. The page
// asks every few seconds to mark a workspace whose folder has gone away.
func (s *workspaceStore) accessible(ctx context.Context, id string) (bool, error) {
	if !workspaceIDRe.MatchString(id) {
		return false, invalid("id")
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	list, err := s.load(ctx)
	if err != nil {
		return false, nil
	}
	i := find(list, id)
	if i < 0 || !list[i].isDefault() {
		return false, nil
	}
	folder := list[i].str("folder")
	if checkFolder(folder) != nil {
		return false, nil
	}
	ok, err := s.fs.Exists(ctx, workspacesRoot, folder)
	return err == nil && ok, nil
}
