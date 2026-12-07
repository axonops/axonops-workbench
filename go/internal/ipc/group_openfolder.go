package ipc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// The folder buttons of the renderer handed a path it built to the "open"
// package. Here the page names the folder by what it is and Go finds it in
// its own roots:
//
//	shell:open-folder {kind:"logs"}
//	                  {kind:"workspace", workspaceId}
//	                  {kind:"connection", workspaceId, folder}
//	                  {kind:"snapshots",  workspaceId, folder}
//	                  {kind:"snippets",   where}
//
// workspaceId may be the sandbox's and folder is a connection's or local
// cluster project's folder, as in the snapshot channels; where is "global" or
// a workspace ID, as in the snippet channels. Any other kind, field or ID, a
// folder that is not there, or one that resolves outside its root is refused
// with ErrOpenInvalid.
const ShellOpenFolder = "shell:open-folder"

const (
	folderKindLogs        = "logs"
	folderKindWorkspace   = "workspace"
	folderKindConnection  = "connection"
	folderKindSnapshots   = "snapshots"
	folderKindSnippets    = "snippets"
	maxOpenFolderPayload  = 4 << 10
	openFolderChannelNote = "a logs, workspace, connection, snapshots or snippets folder named by ID and found in Go's own roots; no path is accepted"
)

type openFolderPayload struct {
	Kind        string `json:"kind"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Folder      string `json:"folder,omitempty"`
	Where       string `json:"where,omitempty"`
}

type folderResolver struct {
	roots    RootRegistry
	conns    *connectionStore
	snippets *userFileStore
	projects projectLister
}

func init() { RegisterGroup("openfolder", openFolderGroup) }

func openFolderGroup(d *Deps) []Entry {
	var fs userFiles
	if d.Files != nil {
		fs = d.Files
	}
	var pl projectLister
	if d.Docker != nil {
		pl = d.Docker
	}
	return openFolderEntries(d.opener(), d.Roots, fs, pl)
}

func openFolderEntries(o *opener, roots RootRegistry, f userFiles, projects projectLister) []Entry {
	r := &folderResolver{roots: roots, projects: projects}
	if f != nil {
		r.conns = &connectionStore{fs: f, ws: newWorkspaceStore(f)}
		r.snippets = &userFileStore{fs: f, conns: r.conns, projects: projects}
	}
	return []Entry{
		Handle(Spec{
			Channel: ShellOpenFolder, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: maxOpenFolderPayload,
			Timeout: openTimeout, Targets: []string{"host:opener"},
			Note: openFolderChannelNote,
		}, func(ctx context.Context, _ Call, p openFolderPayload) (Result, error) {
			dir, err := r.resolve(ctx, p)
			if err != nil {
				return Result{}, err
			}
			return Result{Value: true}, o.openFolder(ctx, dir)
		}),
	}
}

func (o *opener) openFolder(ctx context.Context, dir string) error {
	if o.launcher == nil {
		return ErrOpenFailed
	}
	if err := o.pace(); err != nil {
		return err
	}
	return o.start(ctx, dir)
}

// resolve returns the absolute folder the payload names. Whatever goes wrong
// is ErrOpenInvalid, so the answer says nothing about what exists.
func (r *folderResolver) resolve(ctx context.Context, p openFolderPayload) (string, error) {
	loc, err := r.locate(ctx, p)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", ErrOpenInvalid
	}
	return r.existingDir(loc)
}

func (r *folderResolver) locate(ctx context.Context, p openFolderPayload) (wsLoc, error) {
	only := func(ws, folder, where bool) bool {
		return (p.WorkspaceID != "") == ws && (p.Folder != "") == folder && (p.Where != "") == where
	}
	switch p.Kind {
	case folderKindLogs:
		if !only(false, false, false) {
			return wsLoc{}, ErrOpenInvalid
		}
		return wsLoc{root: files.RootLogs}, nil
	case folderKindWorkspace:
		if !only(true, false, false) {
			return wsLoc{}, ErrOpenInvalid
		}
		if p.WorkspaceID == sandboxWorkspaceID {
			return wsLoc{root: files.RootLocalClusters}, nil
		}
		return r.workspaceLoc(ctx, p.WorkspaceID)
	case folderKindConnection, folderKindSnapshots:
		if !only(true, true, false) {
			return wsLoc{}, ErrOpenInvalid
		}
		loc, err := r.connectionLoc(ctx, p.WorkspaceID, p.Folder)
		if err != nil || p.Kind == folderKindConnection {
			return loc, err
		}
		return loc.sub(snapshotsDir), nil
	case folderKindSnippets:
		if !only(false, false, true) || r.snippets == nil {
			return wsLoc{}, ErrOpenInvalid
		}
		return r.snippets.snippetLoc(ctx, p.Where)
	}
	return wsLoc{}, ErrOpenInvalid
}

func (r *folderResolver) workspaceLoc(ctx context.Context, id string) (wsLoc, error) {
	if r.conns == nil {
		return wsLoc{}, ErrOpenInvalid
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	return r.conns.workspaceLoc(ctx, id)
}

// connectionLoc finds the folder of a connection the workspace lists, or of a
// local cluster project.
func (r *folderResolver) connectionLoc(ctx context.Context, workspaceID, folder string) (wsLoc, error) {
	if r.conns == nil {
		return wsLoc{}, ErrOpenInvalid
	}
	if workspaceID == sandboxWorkspaceID {
		if r.projects == nil || checkFolder(folder) != nil {
			return wsLoc{}, ErrOpenInvalid
		}
		list, err := r.projects.Projects(ctx)
		if err != nil {
			return wsLoc{}, err
		}
		for _, p := range list {
			if p.Folder == folder {
				return wsLoc{root: files.RootLocalClusters, dir: folder}, nil
			}
		}
		return wsLoc{}, ErrOpenInvalid
	}
	if checkConnFolder(folder) != nil {
		return wsLoc{}, ErrOpenInvalid
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := r.conns.workspaceLoc(ctx, workspaceID)
	if err != nil {
		return wsLoc{}, err
	}
	list, err := r.conns.loadEntries(ctx, loc)
	if err != nil {
		return wsLoc{}, err
	}
	i := findEntry(list, folder)
	if i < 0 {
		return wsLoc{}, ErrOpenInvalid
	}
	real := list[i].str("folder")
	if checkConnFolder(real) != nil {
		return wsLoc{}, ErrOpenInvalid
	}
	return loc.sub(real), nil
}

// existingDir is the folder of loc as an absolute path, when it is a folder
// that really lies inside its root once links are followed.
func (r *folderResolver) existingDir(loc wsLoc) (string, error) {
	if r.roots == nil {
		return "", ErrOpenInvalid
	}
	root, ok := r.roots.RootDir(loc.root)
	if !ok || !filepath.IsAbs(root) {
		return "", ErrOpenInvalid
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", ErrOpenInvalid
	}
	full, err := filepath.EvalSymlinks(filepath.Join(realRoot, filepath.FromSlash(loc.dir)))
	if err != nil {
		return "", ErrOpenInvalid
	}
	rel, err := filepath.Rel(realRoot, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrOpenInvalid
	}
	if fi, err := os.Stat(full); err != nil || !fi.IsDir() {
		return "", ErrOpenInvalid
	}
	return full, nil
}
