package docker

import (
	"context"
	"errors"
	"strings"
)

// CheckResult says whether the containers tool can be used.
type CheckResult struct {
	// Tool is the selected tool, docker or podman.
	Tool string `json:"tool"`
	// Installed is true when `<tool> compose` answers.
	Installed bool `json:"installed"`
	// GroupOK is false only on Linux with docker, when the user is not in the
	// docker group.
	GroupOK bool `json:"groupOk"`
}

// Check tells whether `docker compose` (or `podman compose`) is installed
// and, on Linux, whether the user may use the docker engine. As in the
// Electron app, a command that fails but prints a version still counts as
// installed.
func (m *Manager) Check(ctx context.Context) (CheckResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckResult{}, err
	}
	release, err := m.acquireProbe()
	if err != nil {
		return CheckResult{}, err
	}
	defer release()

	t, err := m.resolve(ctx)
	res := CheckResult{Tool: t.name, GroupOK: m.groupOK(t.name)}
	if errors.Is(err, ErrNotInstalled) {
		return res, nil
	}
	if err != nil {
		return CheckResult{}, err
	}
	verb := "version"
	if t.name == toolPodman {
		verb = "--version"
	}
	out, err := m.exec(ctx, t, t.dir, m.limits.ProbeTimeout, "compose", verb)
	switch {
	case err == nil:
		res.Installed = out.ExitCode == 0 || strings.Contains(strings.ToLower(string(out.Data)), "version")
	case errors.Is(err, ErrRun), errors.Is(err, ErrTimeout):
	default:
		return CheckResult{}, err
	}
	return res, nil
}

func (m *Manager) groupOK(tool string) bool {
	if m.goos != "linux" || tool == toolPodman {
		return true
	}
	return m.inDockerGroup()
}

// IsRunning reports whether the engine has containers of the project,
// running or not (`ps -a`, as the Electron app did). Unlike the Electron
// app, it asks the selected tool, and matches the compose project label
// exactly instead of looking for the name inside the whole listing.
func (m *Manager) IsRunning(ctx context.Context, folder string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !validFolder(folder) {
		return false, ErrInvalidRequest
	}
	release, err := m.acquireProbe()
	if err != nil {
		return false, err
	}
	defer release()
	t, err := m.resolve(ctx)
	if err != nil {
		return false, err
	}
	return m.hasContainers(ctx, t, folder)
}

func (m *Manager) hasContainers(ctx context.Context, t toolSpec, folder string) (bool, error) {
	out, err := m.exec(ctx, t, t.dir, m.limits.ProbeTimeout,
		"ps", "-a", "--filter", "label=com.docker.compose.project="+composeProject(folder), "--format", "{{.Names}}")
	if err != nil {
		return false, err
	}
	found := out.ExitCode == 0 && strings.TrimSpace(string(out.Data)) != ""
	if found {
		m.touch(folder)
	}
	return found, nil
}

// alreadyInUse is the message the Electron app treated as success of `up`:
// containers of the project exist already.
const alreadyInUse = "is already in use"

// Start runs `compose up -d` for the project, after migrating an old compose
// file. The result tells whether it worked and carries the tool's output; it
// is an error only when the tool could not run, took too long, or was
// cancelled (Cancel, Shutdown or the caller's context).
func (m *Manager) Start(ctx context.Context, folder string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !validFolder(folder) {
		return Result{}, ErrInvalidRequest
	}
	octx, release, err := m.begin(ctx, folder, false)
	if err != nil {
		return Result{}, err
	}
	defer release()
	t, err := m.resolve(octx)
	if err != nil {
		return Result{}, err
	}
	dir, err := m.projectDir(octx, folder)
	if err != nil {
		return Result{}, err
	}
	m.logf(ctx, "Start local cluster '"+composeProject(folder)+"'")
	// Marked before the command runs: a start that is cancelled half way can
	// leave containers behind.
	m.touch(folder)
	m.migrate(octx, folder)
	out, err := m.exec(octx, t, dir, m.limits.StartTimeout, composeArgs(folder, "up", "-d")...)
	if err != nil {
		return Result{}, err
	}
	ok := out.ExitCode == 0 || strings.Contains(string(out.Data), alreadyInUse)
	m.logf(ctx, "Start of local cluster '"+composeProject(folder)+"' "+okWord(ok))
	return m.resultOf(out, ok), nil
}

// Stop runs `compose down` for the project. An operation running on the
// project (a start still pulling images, say) is cancelled first.
func (m *Manager) Stop(ctx context.Context, folder string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !validFolder(folder) {
		return Result{}, ErrInvalidRequest
	}
	octx, release, err := m.begin(ctx, folder, true)
	if err != nil {
		return Result{}, err
	}
	defer release()
	t, err := m.resolve(octx)
	if err != nil {
		return Result{}, err
	}
	dir, err := m.projectDir(octx, folder)
	if err != nil {
		return Result{}, err
	}
	m.logf(ctx, "Stop local cluster '"+composeProject(folder)+"'")
	out, err := m.exec(octx, t, dir, m.limits.StopTimeout, composeArgs(folder, "down")...)
	if err != nil {
		return Result{}, err
	}
	ok := out.ExitCode == 0
	if ok {
		m.untouch(folder)
	}
	m.logf(ctx, "Stop of local cluster '"+composeProject(folder)+"' "+okWord(ok))
	return m.resultOf(out, ok), nil
}

func okWord(ok bool) string {
	if ok {
		return "succeeded"
	}
	return "failed"
}

// maxComposeBytes caps the compose file read for migration.
const maxComposeBytes = 1 << 20

// migrate rewrites an old compose file, keeping a backup next to it named
// docker-compose.yml.bak.<yyyymmddhh>. Failure is logged and ignored: the
// start goes on with the file as it is.
func (m *Manager) migrate(ctx context.Context, folder string) {
	rel := folder + "/" + composeFile
	data, err := m.files.ReadFile(ctx, rootName, rel)
	if err != nil || len(data) > maxComposeBytes {
		return
	}
	text, changed := migrateCompose(string(data))
	if !changed {
		return
	}
	backup := rel + ".bak." + m.now().Format("2006010215")
	if err := m.files.WriteFile(ctx, rootName, backup, data); err != nil {
		m.logf(ctx, "Warning: could not back up the compose file of local cluster '"+composeProject(folder)+"'")
		return
	}
	if err := m.files.WriteFile(ctx, rootName, rel, []byte(text)); err != nil {
		m.logf(ctx, "Warning: could not migrate the compose file of local cluster '"+composeProject(folder)+"'")
		return
	}
	m.logf(ctx, "Migrated the compose file of local cluster '"+composeProject(folder)+"'")
}
