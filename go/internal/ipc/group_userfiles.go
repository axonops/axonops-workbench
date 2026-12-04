package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// Snippets (CQL files with a front matter) and schema snapshots (JSON files
// of a connection) were read and written with Node's fs at paths the page
// built. These channels keep them in the sandboxed files service instead. A
// snippet is named by where it lives ("global" or a workspace ID) and its file
// name; a snapshot by the workspace ID, the connection's folder and its file
// name. No path crosses the channels, and the page parses and builds the front
// matter itself: Go keeps text.
const (
	SnippetsList   = "snippets:list"
	SnippetsCreate = "snippets:create"
	SnippetsUpdate = "snippets:update"
	SnippetsDelete = "snippets:delete"

	SnapshotsList   = "snapshots:list"
	SnapshotsRead   = "snapshots:read"
	SnapshotsWrite  = "snapshots:write"
	SnapshotsDelete = "snapshots:delete"
)

// Errors of the snippet and snapshot channels. They carry nothing from the
// store.
var (
	// ErrUserFileInvalid is returned when a name, a place or a text is out of
	// its range.
	ErrUserFileInvalid = errors.New("ipc: invalid file request")
	// ErrUserFileNotFound is returned when the file or its connection is not
	// there.
	ErrUserFileNotFound = errors.New("ipc: file not found")
	// ErrUserFileExists is returned when a new file's name is taken.
	ErrUserFileExists = errors.New("ipc: file already exists")
	// ErrUserFileStore is returned when the files cannot be read or written.
	ErrUserFileStore = errors.New("ipc: file store unavailable")
)

const (
	snippetsDir      = "_snippets"
	snapshotsDir     = "snapshots"
	globalPlace      = "global"
	snippetExt       = ".cql"
	snapshotExt      = ".json"
	maxSnippetText   = 256 << 10
	maxSnippetList   = 2000
	maxSnippetsBytes = 16 << 20
	maxSnapshotText  = 8 << 20
	maxSnapshotList  = 1000
	maxUserFileName  = 200
	maxUserFilesCall = 64 << 10
	userFilesWrite   = 10 << 20
	maxSnippetTitle  = 120
	userFilesTimeout = time.Minute
)

var slugRe = regexp.MustCompile(`[^A-Za-z0-9]+`)

// userFiles is the part of files.Service these channels use.
type userFiles interface {
	workspaceFiles
	Remove(ctx context.Context, root, rel string) error
	List(ctx context.Context, root, rel string) ([]files.Info, error)
}

type userFileStore struct {
	fs       userFiles
	conns    *connectionStore
	projects projectLister
}

func init() { RegisterGroup("userfiles", userFilesGroup) }

func userFilesGroup(d *Deps) []Entry {
	if d.Files == nil {
		return userFileEntries(nil, nil)
	}
	var pl projectLister
	if d.Docker != nil {
		pl = d.Docker
	}
	return userFileEntries(d.Files, pl)
}

type snippetPlace struct {
	Where string `json:"where"`
}

type snippetCreate struct {
	Where string `json:"where"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

type snippetRef struct {
	Where string `json:"where"`
	Name  string `json:"name"`
}

type snippetWrite struct {
	Where string `json:"where"`
	Name  string `json:"name"`
	Text  string `json:"text"`
}

type snippetItem struct {
	Name     string `json:"name"`
	Text     string `json:"text"`
	Modified int64  `json:"modified"`
}

type snapshotPlace struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
}

type snapshotRef struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
	Name        string `json:"name"`
}

type snapshotWrite struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
	Name        string `json:"name"`
	Content     string `json:"content"`
}

type snapshotDelete struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
	Name        string `json:"name"`
	// Keep renames the file so that the app ignores it, instead of removing it.
	Keep bool `json:"keep,omitempty"`
}

type snapshotItem struct {
	Name string `json:"name"`
	Time int64  `json:"time"`
	Size int64  `json:"size"`
}

type snapshotContent struct {
	Content string `json:"content"`
}

type createdSnippet struct {
	Name string `json:"name"`
}

func userFileEntries(f userFiles, projects projectLister) []Entry {
	st := &userFileStore{fs: f, projects: projects}
	if f != nil {
		st.conns = &connectionStore{fs: f, ws: newWorkspaceStore(f)}
	}
	spec := func(channel string, max int, targets ...string) Spec {
		return Spec{Channel: channel, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: max,
			Timeout: userFilesTimeout, Targets: targets}
	}
	const (
		list   = "files.Service.List"
		read   = "files.Service.ReadText"
		write  = "files.Service.WriteText"
		exists = "files.Service.Exists"
		mkdir  = "files.Service.Mkdir"
		remove = "files.Service.Remove"
		rename = "files.Service.Rename"
	)
	return []Entry{
		Handle(spec(SnippetsList, maxUserFilesCall, list, read, exists), func(ctx context.Context, _ Call, p snippetPlace) (Result, error) {
			v, err := st.listSnippets(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnippetsCreate, maxSnippetText+maxUserFilesCall, exists, mkdir, write), func(ctx context.Context, _ Call, p snippetCreate) (Result, error) {
			v, err := st.createSnippet(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnippetsUpdate, maxSnippetText+maxUserFilesCall, exists, write), func(ctx context.Context, _ Call, p snippetWrite) (Result, error) {
			v, err := st.updateSnippet(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnippetsDelete, maxUserFilesCall, remove), func(ctx context.Context, _ Call, p snippetRef) (Result, error) {
			v, err := st.deleteSnippet(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnapshotsList, maxUserFilesCall, list, read), func(ctx context.Context, _ Call, p snapshotPlace) (Result, error) {
			v, err := st.listSnapshots(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnapshotsRead, maxUserFilesCall, read), func(ctx context.Context, _ Call, p snapshotRef) (Result, error) {
			v, err := st.readSnapshot(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnapshotsWrite, maxSnapshotText+maxUserFilesCall, mkdir, write), func(ctx context.Context, _ Call, p snapshotWrite) (Result, error) {
			v, err := st.writeSnapshot(ctx, p)
			return Result{Value: v}, err
		}),
		Handle(spec(SnapshotsDelete, maxUserFilesCall, remove, rename), func(ctx context.Context, _ Call, p snapshotDelete) (Result, error) {
			v, err := st.deleteSnapshot(ctx, p)
			return Result{Value: v}, err
		}),
	}
}

// ---- names and text ----

// userFileName accepts a file name as it was typed or generated: no control
// characters or characters a path or a platform's file name cannot hold, no
// leading dot, and the extension of its kind. Names the Electron app made may
// have any letters.
func userFileName(name, ext string) bool {
	if len(name) <= len(ext) || len(name) > maxUserFileName || !utf8.ValidString(name) ||
		!strings.HasSuffix(name, ext) || name[0] == '.' || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return false
		}
	}
	return true
}

func userText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// slug is the part of a new snippet's file name that comes from its title.
func slug(title string) string {
	s := strings.Trim(slugRe.ReplaceAllString(title, "-"), "-")
	if len(s) > 60 {
		s = strings.Trim(s[:60], "-")
	}
	if s == "" {
		return "snippet"
	}
	return s
}

func randomName(prefix, ext string) (string, error) {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", ErrUserFileStore
	}
	return prefix + "-" + hex.EncodeToString(b) + ext, nil
}

func userErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, files.ErrNotFound):
		return ErrUserFileNotFound
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return ErrUserFileStore
}

// ---- snippets ----

// snippetLoc finds the folder of the snippets of a place.
func (s *userFileStore) snippetLoc(ctx context.Context, where string) (wsLoc, error) {
	if s.fs == nil {
		return wsLoc{}, ErrUserFileStore
	}
	if where == globalPlace {
		return wsLoc{root: workspacesRoot, dir: snippetsDir}, nil
	}
	if err := checkID(where); err != nil {
		return wsLoc{}, ErrUserFileInvalid
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.conns.workspaceLoc(ctx, where)
	if err != nil {
		if errors.Is(err, ErrWorkspaceNotFound) {
			return wsLoc{}, ErrWorkspaceNotFound
		}
		return wsLoc{}, ErrUserFileStore
	}
	return loc.sub(snippetsDir), nil
}

func (s *userFileStore) listSnippets(ctx context.Context, p snippetPlace) ([]snippetItem, error) {
	loc, err := s.snippetLoc(ctx, p.Where)
	if err != nil {
		return nil, err
	}
	infos, err := s.fs.List(ctx, loc.root, loc.dir)
	if errors.Is(err, files.ErrNotFound) {
		return []snippetItem{}, nil
	}
	if err != nil {
		return nil, userErr(err)
	}
	out := []snippetItem{}
	total := 0
	for _, in := range infos {
		if len(out) >= maxSnippetList || total >= maxSnippetsBytes {
			break
		}
		if in.Kind != files.KindFile || in.Size > maxSnippetText || !userFileName(in.Name, snippetExt) {
			continue
		}
		txt, err := s.fs.ReadText(ctx, loc.root, loc.join(in.Name))
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			continue
		}
		if !userText(txt, maxSnippetText) {
			continue
		}
		total += len(txt)
		out = append(out, snippetItem{Name: in.Name, Text: txt, Modified: in.Modified})
	}
	return out, nil
}

func (s *userFileStore) createSnippet(ctx context.Context, p snippetCreate) (createdSnippet, error) {
	if !userText(p.Text, maxSnippetText) || !userText(p.Title, maxSnippetTitle) {
		return createdSnippet{}, ErrUserFileInvalid
	}
	loc, err := s.snippetLoc(ctx, p.Where)
	if err != nil {
		return createdSnippet{}, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	if err := s.fs.Mkdir(ctx, loc.root, loc.dir); err != nil {
		return createdSnippet{}, userErr(err)
	}
	for i := 0; i < 5; i++ {
		name, err := randomName(slug(p.Title), snippetExt)
		if err != nil {
			return createdSnippet{}, err
		}
		taken, err := s.fs.Exists(ctx, loc.root, loc.join(name))
		if err != nil {
			return createdSnippet{}, userErr(err)
		}
		if taken {
			continue
		}
		if err := s.fs.WriteText(ctx, loc.root, loc.join(name), p.Text); err != nil {
			return createdSnippet{}, userErr(err)
		}
		return createdSnippet{Name: name}, nil
	}
	return createdSnippet{}, ErrUserFileExists
}

func (s *userFileStore) updateSnippet(ctx context.Context, p snippetWrite) (bool, error) {
	if !userFileName(p.Name, snippetExt) || !userText(p.Text, maxSnippetText) {
		return false, ErrUserFileInvalid
	}
	loc, err := s.snippetLoc(ctx, p.Where)
	if err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	ok, err := s.fs.Exists(ctx, loc.root, loc.join(p.Name))
	if err != nil {
		return false, userErr(err)
	}
	if !ok {
		return false, ErrUserFileNotFound
	}
	if err := s.fs.WriteText(ctx, loc.root, loc.join(p.Name), p.Text); err != nil {
		return false, userErr(err)
	}
	return true, nil
}

// deleteSnippet removes a snippet. One that is already gone is as good as
// removed.
func (s *userFileStore) deleteSnippet(ctx context.Context, p snippetRef) (bool, error) {
	if !userFileName(p.Name, snippetExt) {
		return false, ErrUserFileInvalid
	}
	loc, err := s.snippetLoc(ctx, p.Where)
	if err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	if err := s.fs.Remove(ctx, loc.root, loc.join(p.Name)); err != nil && !errors.Is(err, files.ErrNotFound) {
		return false, userErr(err)
	}
	return true, nil
}

// ---- snapshots ----

// snapshotLoc finds the snapshots folder of a connection: one the workspace
// lists, or a local cluster project.
func (s *userFileStore) snapshotLoc(ctx context.Context, workspaceID, folder string) (wsLoc, error) {
	if s.fs == nil {
		return wsLoc{}, ErrUserFileStore
	}
	if workspaceID == sandboxWorkspaceID {
		if s.projects == nil || checkFolder(folder) != nil {
			return wsLoc{}, ErrUserFileInvalid
		}
		list, err := s.projects.Projects(ctx)
		if err != nil {
			return wsLoc{}, ErrUserFileStore
		}
		for _, p := range list {
			if p.Folder == folder {
				return wsLoc{root: files.RootLocalClusters, dir: folder + "/" + snapshotsDir}, nil
			}
		}
		return wsLoc{}, ErrUserFileNotFound
	}
	if checkConnFolder(folder) != nil {
		return wsLoc{}, ErrUserFileInvalid
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.conns.workspaceLoc(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, ErrWorkspaceNotFound) || errors.Is(err, ErrConnectionInvalid) {
			return wsLoc{}, ErrUserFileNotFound
		}
		return wsLoc{}, ErrUserFileStore
	}
	entries, err := s.conns.loadEntries(ctx, loc)
	if err != nil {
		return wsLoc{}, ErrUserFileStore
	}
	i := findEntry(entries, folder)
	if i < 0 {
		return wsLoc{}, ErrUserFileNotFound
	}
	real := entries[i].str("folder")
	if checkConnFolder(real) != nil {
		return wsLoc{}, ErrUserFileStore
	}
	return loc.sub(real).sub(snapshotsDir), nil
}

func (s *userFileStore) listSnapshots(ctx context.Context, p snapshotPlace) ([]snapshotItem, error) {
	loc, err := s.snapshotLoc(ctx, p.WorkspaceID, p.Folder)
	if err != nil {
		return nil, err
	}
	infos, err := s.fs.List(ctx, loc.root, loc.dir)
	if errors.Is(err, files.ErrNotFound) {
		return []snapshotItem{}, nil
	}
	if err != nil {
		return nil, userErr(err)
	}
	out := []snapshotItem{}
	for _, in := range infos {
		if in.Kind != files.KindFile || !userFileName(strings.ToLower(in.Name), snapshotExt) || len(out) >= maxSnapshotList {
			continue
		}
		out = append(out, snapshotItem{Name: in.Name, Time: in.Modified, Size: in.Size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out, nil
}

// checkSnapshotName takes the names the app makes (and the ones it found,
// whatever the case of the extension).
func checkSnapshotName(name string) bool {
	return userFileName(strings.ToLower(name), snapshotExt)
}

func (s *userFileStore) readSnapshot(ctx context.Context, p snapshotRef) (snapshotContent, error) {
	if !checkSnapshotName(p.Name) {
		return snapshotContent{}, ErrUserFileInvalid
	}
	loc, err := s.snapshotLoc(ctx, p.WorkspaceID, p.Folder)
	if err != nil {
		return snapshotContent{}, err
	}
	txt, err := s.fs.ReadText(ctx, loc.root, loc.join(p.Name))
	if err != nil {
		return snapshotContent{}, userErr(err)
	}
	if len(txt) > maxSnapshotText {
		return snapshotContent{}, ErrUserFileStore
	}
	return snapshotContent{Content: txt}, nil
}

func (s *userFileStore) writeSnapshot(ctx context.Context, p snapshotWrite) (bool, error) {
	if !checkSnapshotName(p.Name) || !userText(p.Content, maxSnapshotText) {
		return false, ErrUserFileInvalid
	}
	loc, err := s.snapshotLoc(ctx, p.WorkspaceID, p.Folder)
	if err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	if err := s.fs.Mkdir(ctx, loc.root, loc.dir); err != nil {
		return false, userErr(err)
	}
	if err := s.fs.WriteText(ctx, loc.root, loc.join(p.Name), p.Content); err != nil {
		return false, userErr(err)
	}
	return true, nil
}

func (s *userFileStore) deleteSnapshot(ctx context.Context, p snapshotDelete) (bool, error) {
	if !checkSnapshotName(p.Name) {
		return false, ErrUserFileInvalid
	}
	loc, err := s.snapshotLoc(ctx, p.WorkspaceID, p.Folder)
	if err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	if p.Keep {
		kept, err := randomName(p.Name+"_DEL", "")
		if err != nil {
			return false, err
		}
		if err := s.fs.Rename(ctx, loc.root, loc.join(p.Name), loc.join(kept)); err != nil {
			return false, userErr(err)
		}
		return true, nil
	}
	if err := s.fs.Remove(ctx, loc.root, loc.join(p.Name)); err != nil && !errors.Is(err, files.ErrNotFound) {
		return false, userErr(err)
	}
	return true, nil
}
