package docker

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/axonops/axonops-workbench/internal/services/files"
)

// metaFile is the project list, in the localclusters root, in the format the
// Electron app wrote: a JSON array of objects. Entries are kept as raw JSON
// when the list is rewritten so fields this package does not know survive.
const metaFile = "localclusters.json"

// Ports are the host ports of a project, 0 when absent.
type Ports struct {
	AxonOps   int `json:"axonops"`
	Cassandra int `json:"cassandra"`
}

// Project is a saved local cluster. Folder is its ID and the name of its
// folder; the webview never sees a path.
type Project struct {
	Folder           string `json:"folder"`
	Name             string `json:"name,omitempty"`
	CassandraVersion string `json:"cassandraVersion"`
	Nodes            int    `json:"nodes"`
	AxonOps          bool   `json:"axonops"`
	Ports            Ports  `json:"ports"`
}

// loadRaw reads the list. A missing file is an empty list; text that is not
// a JSON array reads as empty too (as in the Electron app) and is reported
// by corrupt, so a writer can refuse to replace it.
func (m *Manager) loadRaw(ctx context.Context) (entries []json.RawMessage, corrupt bool, err error) {
	data, err := m.files.ReadFile(ctx, rootName, metaFile)
	switch {
	case errors.Is(err, files.ErrNotFound):
		return nil, false, nil
	case err != nil:
		return nil, false, storageErr(ctx, err)
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, true, nil
	}
	return entries, false, nil
}

func storageErr(ctx context.Context, err error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	return ErrStorage
}

func (m *Manager) storeRaw(ctx context.Context, entries []json.RawMessage) error {
	if entries == nil {
		entries = []json.RawMessage{}
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return ErrStorage
	}
	if err := m.files.WriteFile(ctx, rootName, metaFile, append(data, '\n')); err != nil {
		return storageErr(ctx, err)
	}
	return nil
}

func decodeProject(raw json.RawMessage) (Project, bool) {
	var p Project
	if err := json.Unmarshal(raw, &p); err != nil || !validFolder(p.Folder) {
		return Project{}, false
	}
	return p, true
}

// loadProjects returns the saved projects whose entry is usable.
func (m *Manager) loadProjects(ctx context.Context) ([]Project, error) {
	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	raws, _, err := m.loadRaw(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Project, 0, len(raws))
	for _, r := range raws {
		if p, ok := decodeProject(r); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

// Projects lists the saved local clusters.
func (m *Manager) Projects(ctx context.Context) ([]Project, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return m.loadProjects(ctx)
}

// projectDir returns the absolute folder of a saved project's compose file
// after checking the folder and the file are there and are not links.
func (m *Manager) projectDir(ctx context.Context, folder string) (string, error) {
	if !validFolder(folder) {
		return "", ErrInvalidRequest
	}
	fi, err := m.files.Stat(ctx, rootName, folder)
	if err != nil {
		if errors.Is(err, files.ErrNotFound) {
			return "", ErrNotFound
		}
		return "", storageErr(ctx, err)
	}
	if fi.Kind != files.KindDir {
		return "", ErrNotFound
	}
	cf, err := m.files.Stat(ctx, rootName, folder+"/"+composeFile)
	if err != nil {
		if errors.Is(err, files.ErrNotFound) {
			return "", ErrNotFound
		}
		return "", storageErr(ctx, err)
	}
	if cf.Kind != files.KindFile {
		return "", ErrNotFound
	}
	root, ok := m.files.RootDir(rootName)
	if !ok {
		return "", ErrStorage
	}
	return filepath.Join(root, folder), nil
}

// CreateRequest describes a new project.
type CreateRequest struct {
	// Name is an optional display name.
	Name string `json:"name"`
	// CassandraVersion is the image tag of every node, one of
	// cassandraVersions; it defaults to 5.0.
	CassandraVersion string `json:"cassandraVersion"`
	// Nodes is the number of Cassandra nodes, 1 to 20; 0 means 3.
	Nodes int `json:"nodes"`
	// InstallAxonOps adds the AxonOps services; absent means true.
	InstallAxonOps *bool `json:"installAxonOps"`
}

func (r CreateRequest) normalize() (CreateRequest, error) {
	if !cleanName(r.Name) {
		return r, ErrInvalidRequest
	}
	r.Name = strings.TrimSpace(r.Name)
	if r.CassandraVersion == "" {
		r.CassandraVersion = defaultVersion
	}
	if !slices.Contains(cassandraVersions, r.CassandraVersion) {
		return r, ErrInvalidRequest
	}
	if r.Nodes == 0 {
		r.Nodes = defaultNodes
	}
	if r.Nodes < minNodes || r.Nodes > maxNodes {
		return r, ErrInvalidRequest
	}
	return r, nil
}

// Create writes the compose file of a new project and saves it in the list.
// It does not start it.
func (m *Manager) Create(ctx context.Context, req CreateRequest) (Project, error) {
	if err := ctx.Err(); err != nil {
		return Project{}, err
	}
	req, err := req.normalize()
	if err != nil {
		return Project{}, err
	}
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return Project{}, ErrClosed
	}
	install := req.InstallAxonOps == nil || *req.InstallAxonOps

	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	raws, corrupt, err := m.loadRaw(ctx)
	if err != nil {
		return Project{}, err
	}
	if corrupt {
		return Project{}, ErrStorage
	}
	if len(raws) >= m.limits.MaxProjects {
		return Project{}, ErrTooMany
	}

	folder, err := m.newFolder(ctx, raws)
	if err != nil {
		return Project{}, err
	}
	n := req.Nodes
	if install {
		n++
	}
	ports, err := m.nodePorts(n)
	if err != nil {
		return Project{}, ErrStorage
	}
	axonopsPort := 0
	if install {
		// The last port picked is the AxonOps dashboard's.
		axonopsPort, ports = ports[n-1], ports[:n-1]
	}
	text := composeYAML(install, req.CassandraVersion, axonopsPort, ports)
	if err := m.files.Mkdir(ctx, rootName, folder+"/snapshots"); err != nil {
		return Project{}, storageErr(ctx, err)
	}
	cleanup := func() {
		_ = m.files.RemoveTree(context.WithoutCancel(ctx), rootName, folder)
	}
	if err := m.files.WriteFile(ctx, rootName, folder+"/"+composeFile, []byte(text)); err != nil {
		cleanup()
		return Project{}, storageErr(ctx, err)
	}
	p := Project{
		Folder:           folder,
		Name:             req.Name,
		CassandraVersion: req.CassandraVersion,
		Nodes:            req.Nodes,
		AxonOps:          install,
		Ports:            composePorts([]byte(text)),
	}
	entry, err := json.Marshal(p)
	if err != nil {
		cleanup()
		return Project{}, ErrStorage
	}
	if err := m.storeRaw(ctx, append(raws, entry)); err != nil {
		cleanup()
		return Project{}, err
	}
	m.logf(ctx, "Create local cluster '"+composeProject(folder)+"'")
	return p, nil
}

// newFolder picks an ID that no entry and no folder uses.
func (m *Manager) newFolder(ctx context.Context, raws []json.RawMessage) (string, error) {
	used := map[string]bool{}
	for _, r := range raws {
		if p, ok := decodeProject(r); ok {
			used[p.Folder] = true
		}
	}
	for range 16 {
		id, err := newFolderID()
		if err != nil {
			return "", ErrStorage
		}
		if used[id] {
			continue
		}
		_, err = m.files.Stat(ctx, rootName, id)
		switch {
		case errors.Is(err, files.ErrNotFound):
			return id, nil
		case err != nil:
			return "", storageErr(ctx, err)
		}
	}
	return "", ErrStorage
}

// nodePorts picks n distinct free ports: one per node and, when AxonOps is
// installed, one for its dashboard.
func (m *Manager) nodePorts(n int) ([]int, error) {
	ports := make([]int, 0, n)
	for tries := 0; len(ports) < n; tries++ {
		if tries > n*8 {
			return nil, ErrStorage
		}
		p, err := m.pickPort()
		if err != nil {
			return nil, err
		}
		if slices.Contains(ports, p) {
			continue
		}
		ports = append(ports, p)
	}
	return ports, nil
}

// Ports reads the AxonOps and Cassandra host ports from the project's
// compose file.
func (m *Manager) Ports(ctx context.Context, folder string) (Ports, error) {
	if err := ctx.Err(); err != nil {
		return Ports{}, err
	}
	if !validFolder(folder) {
		return Ports{}, ErrInvalidRequest
	}
	data, err := m.files.ReadFile(ctx, rootName, folder+"/"+composeFile)
	if err != nil {
		if errors.Is(err, files.ErrNotFound) {
			return Ports{}, ErrNotFound
		}
		return Ports{}, storageErr(ctx, err)
	}
	return composePorts(data), nil
}

// Delete removes a project from the list and, unless keepFiles is set, its
// folder. A project with containers is refused with ErrRunning: stop it
// first. The list entry is written before the folder is removed, so a
// cancelled or failed delete leaves at worst a folder that is no longer
// listed, which a second Delete removes.
func (m *Manager) Delete(ctx context.Context, folder string, keepFiles bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validFolder(folder) {
		return ErrInvalidRequest
	}
	octx, release, err := m.begin(ctx, folder, false)
	if err != nil {
		return err
	}
	defer release()

	// An unknown project is refused before the engine is asked anything.
	if _, _, _, err := m.lookup(octx, folder); err != nil {
		return err
	}
	if err := m.refuseIfRunning(octx, folder); err != nil {
		return err
	}

	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	kept, listed, exists, err := m.lookupLocked(octx, folder)
	if err != nil {
		return err
	}
	if !listed && !exists {
		return ErrNotFound
	}
	if err := octx.Err(); err != nil {
		return err
	}
	if listed {
		if err := m.storeRaw(octx, kept); err != nil {
			return err
		}
	}
	if !keepFiles && exists {
		// Not tied to the request: once the entry is gone the folder must
		// follow.
		if err := m.files.RemoveTree(context.WithoutCancel(octx), rootName, folder); err != nil && !errors.Is(err, files.ErrNotFound) {
			return ErrStorage
		}
	}
	m.untouch(folder)
	m.logf(ctx, "Delete local cluster '"+composeProject(folder)+"'")
	return nil
}

// lookup reads the list and the folder for Delete, taking the store lock.
func (m *Manager) lookup(ctx context.Context, folder string) (kept []json.RawMessage, listed, exists bool, err error) {
	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	return m.lookupLocked(ctx, folder)
}

// lookupLocked returns the list without the project, whether it was listed,
// and whether its folder exists. A project that is neither listed nor on
// disk is ErrNotFound. The caller holds storeMu.
func (m *Manager) lookupLocked(ctx context.Context, folder string) (kept []json.RawMessage, listed, exists bool, err error) {
	raws, corrupt, err := m.loadRaw(ctx)
	if err != nil {
		return nil, false, false, err
	}
	if corrupt {
		return nil, false, false, ErrStorage
	}
	kept = make([]json.RawMessage, 0, len(raws))
	for _, r := range raws {
		if p, ok := decodeProject(r); ok && p.Folder == folder {
			listed = true
			continue
		}
		kept = append(kept, r)
	}
	_, statErr := m.files.Stat(ctx, rootName, folder)
	exists = statErr == nil
	if statErr != nil && !errors.Is(statErr, files.ErrNotFound) {
		return nil, false, false, storageErr(ctx, statErr)
	}
	if !listed && !exists {
		return nil, false, false, ErrNotFound
	}
	return kept, listed, exists, nil
}

// refuseIfRunning asks the engine whether the project has containers. It
// does not take a probe slot (the delete already holds an operation slot) and
// does not hold the store lock, which a slow probe would block. No tool, or
// a tool that cannot be run, means nothing to protect and the delete goes on;
// a timeout or a cancel does not.
func (m *Manager) refuseIfRunning(ctx context.Context, folder string) error {
	t, err := m.resolve(ctx)
	if errors.Is(err, ErrNotInstalled) {
		return nil
	}
	if err != nil {
		return err
	}
	running, err := m.hasContainers(ctx, t, folder)
	switch {
	case errors.Is(err, ErrRun):
		return nil
	case err != nil:
		return err
	case running:
		return ErrRunning
	}
	return nil
}
