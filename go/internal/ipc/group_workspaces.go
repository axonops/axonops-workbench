package ipc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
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
// derived here from its name. A workspace in a folder of the user's choosing
// is created from a folder grant: the folder becomes a root of the files
// service under a name derived from the workspace ID, the folder's path is
// kept in the manifest (never handed to the page, which gets a masked display
// text in the list) and the root is registered again at the next start.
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
	// ErrWorkspaceCustomPath is returned when the location of a workspace is
	// asked to change, which is not supported.
	ErrWorkspaceCustomPath = errors.New("ipc: workspace location cannot be changed")
	// ErrWorkspaceGrant is returned when a folder grant is unknown, used,
	// expired, or its folder cannot be used for a workspace.
	ErrWorkspaceGrant = errors.New("ipc: folder grant refused")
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

// folderAdopter is the part of files.Service that turns a folder grant into a
// root. A store without it only knows the default location.
type folderAdopter interface {
	AdoptFolder(ctx context.Context, token, name string) error
}

// RootRegistry is the Go-only part of the files manager the workspaces need
// for folders the user chose: the folder of a root to keep it in the manifest,
// and the way to register or drop a root. It is not part of the files service
// the page can reach.
type RootRegistry interface {
	RootDir(name string) (string, bool)
	RestoreRoot(name, dir string) error
	RemoveRoot(name string) error
}

// rootDisplayer is the part of the files manager that words where a root's
// folder is without giving the path (files.DisplayPath). A registry without
// it lists no display text.
type rootDisplayer interface {
	DisplayDir(name string) (string, bool)
}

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
	// Grant is the token of a folder dialog: the workspace is then created
	// inside that folder instead of the default location.
	Grant string `json:"grant,omitempty"`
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
	// Display is where a workspace in a folder of the user's choosing is, as
	// text to show (never the path); absent for the default location.
	Display string `json:"display,omitempty"`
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
	fs    workspaceFiles
	adopt folderAdopter
	roots RootRegistry
}

func newWorkspaceStore(f workspaceFiles, roots ...RootRegistry) *workspaceStore {
	s := &workspaceStore{fs: f}
	if a, ok := f.(folderAdopter); ok {
		s.adopt = a
	}
	if len(roots) > 0 {
		s.roots = roots[0]
	}
	return s
}

// wsLoc is where a workspace's folder is: a root of the files service and the
// folder inside it.
type wsLoc struct{ root, dir string }

// join is the path inside the root of a path inside the workspace's folder.
func (l wsLoc) join(rel string) string { return l.dir + "/" + rel }

// sub is the location of a folder inside the workspace's folder.
func (l wsLoc) sub(name string) wsLoc { return wsLoc{l.root, l.dir + "/" + name} }

// rootNameFor is the name of the root of a workspace in a folder of the
// user's choosing. It is derived from the ID, so the same root is found again
// at the next start, and fits the files service's root names whatever the ID.
func rootNameFor(id string) string {
	h := sha256.Sum256([]byte(id))
	return "wsr_" + hex.EncodeToString(h[:8])
}

// locate finds where a workspace's folder is.
func (e entry) locate() (wsLoc, error) {
	folder := e.str("folder")
	if checkFolder(folder) != nil {
		return wsLoc{}, ErrWorkspaceStore
	}
	if e.isDefault() {
		return wsLoc{workspacesRoot, folder}, nil
	}
	if !workspaceIDRe.MatchString(e.str("id")) || !filepath.IsAbs(e.str("path")) {
		return wsLoc{}, ErrWorkspaceStore
	}
	return wsLoc{rootNameFor(e.str("id")), folder}, nil
}

// restore registers again the roots of the workspaces in folders the user
// chose. A folder that is gone stays unreadable; the workspace shows as
// inaccessible.
func (s *workspaceStore) restore(ctx context.Context) {
	if s.roots == nil {
		return
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	list, err := s.load(ctx)
	if err != nil {
		return
	}
	for _, e := range list {
		if e.isDefault() || !workspaceIDRe.MatchString(e.str("id")) {
			continue
		}
		_ = s.roots.RestoreRoot(rootNameFor(e.str("id")), e.str("path"))
	}
}

func workspacesGroup(d *Deps) []Entry {
	if d.Files == nil {
		return workspaceEntries(nil)
	}
	if d.Roots == nil {
		return workspaceEntries(d.Files)
	}
	return workspaceEntries(d.Files, d.Roots)
}

func workspaceEntries(f workspaceFiles, roots ...RootRegistry) []Entry {
	st := newWorkspaceStore(f, roots...)
	st.restore(context.Background())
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
		strings.EqualFold(f, workspacesManifest) || strings.EqualFold(f, snippetsDir) || strings.HasPrefix(f, ".tmp") {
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

// connections returns the connections of a workspace. ok is false when the
// folder cannot be read.
func (s *workspaceStore) connections(ctx context.Context, e entry) (list []json.RawMessage, ok bool) {
	loc, err := e.locate()
	if err != nil {
		return nil, false
	}
	txt, err := s.fs.ReadText(ctx, loc.root, loc.join(connectionsFile))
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
		if rd, ok := s.roots.(rootDisplayer); ok && !v.DefaultPath && workspaceIDRe.MatchString(v.ID) {
			v.Display, _ = rd.DisplayDir(rootNameFor(v.ID))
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
	e := entry{}
	e.setStr("id", p.ID)
	e.setStr("name", p.Name)
	e.setStr("color", p.Color)
	e.setStr("folder", folder)
	loc := wsLoc{workspacesRoot, folder}
	undoRoot := func() {}
	if p.Grant == "" {
		e["defaultPath"] = json.RawMessage("true")
	} else {
		if s.adopt == nil || s.roots == nil {
			return 0, ErrWorkspaceGrant
		}
		root := rootNameFor(p.ID)
		if err := s.adopt.AdoptFolder(ctx, p.Grant, root); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return 0, cerr
			}
			return 0, ErrWorkspaceGrant
		}
		undoRoot = func() { _ = s.roots.RemoveRoot(root) }
		dir, ok := s.roots.RootDir(root)
		if !ok {
			undoRoot()
			return 0, ErrWorkspaceGrant
		}
		e["defaultPath"] = json.RawMessage("false")
		e.setStr("path", dir)
		loc = wsLoc{root, folder}
	}
	// A folder that is there without a list entry is not taken over.
	if taken, err := s.fs.Exists(ctx, loc.root, loc.dir); err != nil {
		undoRoot()
		return 0, ErrWorkspaceStore
	} else if taken {
		undoRoot()
		return WorkspaceDuplicateName, nil
	}
	if err := s.fs.Mkdir(ctx, loc.root, loc.dir); err != nil {
		undoRoot()
		return 0, ErrWorkspaceStore
	}
	rollback := func() {
		_ = s.fs.RemoveTree(context.WithoutCancel(ctx), loc.root, loc.dir)
		undoRoot()
	}
	if err := s.fs.WriteText(ctx, loc.root, loc.join(connectionsFile), "[]\n"); err != nil {
		rollback()
		return 0, ErrWorkspaceStore
	}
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
	loc, err := list[i].locate()
	if err != nil {
		return false, err
	}
	old := loc.dir
	if old != folder {
		for j, e := range list {
			if j != i && same(e.str("folder"), folder) {
				return false, nil
			}
		}
		if err := s.fs.Rename(ctx, loc.root, old, folder); err != nil {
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
			_ = s.fs.Rename(context.WithoutCancel(ctx), loc.root, folder, old)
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
	loc, lerr := list[i].locate()
	if !p.KeepFiles {
		if lerr != nil {
			return false, ErrWorkspaceStore
		}
		if err := s.fs.RemoveTree(ctx, loc.root, loc.dir); err != nil && !errors.Is(err, files.ErrNotFound) {
			return false, ErrWorkspaceStore
		}
	}
	rest := append(append([]entry{}, list[:i]...), list[i+1:]...)
	if err := s.save(ctx, rest); err != nil {
		return false, err
	}
	if lerr == nil && loc.root != workspacesRoot && s.roots != nil {
		_ = s.roots.RemoveRoot(loc.root)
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
	if i < 0 {
		return false, nil
	}
	loc, err := list[i].locate()
	if err != nil {
		return false, nil
	}
	ok, err := s.fs.Exists(ctx, loc.root, loc.dir)
	return err == nil && ok, nil
}
