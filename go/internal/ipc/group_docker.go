package ipc

import (
	"context"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/docker"
)

// The local clusters ("sandbox" projects) were run by the renderer itself,
// with Node's fs and a shell, so there is no Electron channel for them. These
// channels are what the renderer's docker module calls instead. A project is
// named by its folder ID, never by a path; the service validates it. Every
// channel is for the main window only.
const (
	DockerCheck     = "docker:check"
	DockerProjects  = "docker:projects"
	DockerCreate    = "docker:create"
	DockerPorts     = "docker:ports"
	DockerIsRunning = "docker:is-running"
	DockerStart     = "docker:start"
	DockerStop      = "docker:stop"
	DockerCancel    = "docker:cancel"
	DockerDelete    = "docker:delete"
)

// Timeouts of the channels. A start and a stop must be allowed at least what
// the service allows them (docker.DefaultLimits), or the channel would end
// the call first and report a timeout for work that is still running.
var (
	dockerProbeTimeout  = docker.DefaultLimits.ProbeTimeout + 15*time.Second
	dockerStartTimeout  = docker.DefaultLimits.StartTimeout + time.Minute
	dockerStopTimeout   = docker.DefaultLimits.StopTimeout + time.Minute
	dockerDeleteTimeout = 3 * time.Minute
)

const dockerMaxPayload = 2 << 10

func init() { RegisterGroup("docker", dockerGroup) }

// dockerAPI is the part of docker.Service the channels use.
type dockerAPI interface {
	Check(ctx context.Context) (docker.CheckResult, error)
	Projects(ctx context.Context) ([]docker.Project, error)
	Create(ctx context.Context, req docker.CreateRequest) (docker.Project, error)
	Ports(ctx context.Context, folder string) (docker.Ports, error)
	IsRunning(ctx context.Context, folder string) (bool, error)
	Start(ctx context.Context, folder string) (docker.Result, error)
	Stop(ctx context.Context, folder string) (docker.Result, error)
	Cancel(ctx context.Context, folder string) (bool, error)
	Delete(ctx context.Context, folder string, keepFiles bool) error
}

type dockerFolder struct {
	Folder string `json:"folder"`
}

type dockerDelete struct {
	Folder    string `json:"folder"`
	KeepFiles bool   `json:"keepFiles"`
}

func dockerGroup(d *Deps) []Entry {
	if d.Docker == nil {
		return dockerEntries(nil)
	}
	return dockerEntries(d.Docker)
}

func dockerEntries(svc dockerAPI) []Entry {
	spec := func(channel, method, note string, timeout time.Duration) Spec {
		return Spec{
			Channel: channel, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"docker.Service." + method}, Timeout: timeout,
			MaxPayload: dockerMaxPayload, Note: note,
		}
	}
	return []Entry{
		Handle(spec(DockerCheck, "Check", "answers the tool, whether it works and whether the user may use it; replaces the version probes and `groups`", dockerProbeTimeout),
			func(ctx context.Context, _ Call, _ None) (Result, error) {
				v, err := svc.Check(ctx)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerProjects, "Projects", "lists the saved local clusters; replaces reading localclusters.json", 0),
			func(ctx context.Context, _ Call, _ None) (Result, error) {
				v, err := svc.Projects(ctx)
				if v == nil {
					v = []docker.Project{}
				}
				return Result{Value: v}, err
			}),
		Handle(spec(DockerCreate, "Create", "writes and saves a project; the folder ID, ports and compose file are made in Go, and the page's own save step is not needed", 0),
			func(ctx context.Context, _ Call, p docker.CreateRequest) (Result, error) {
				v, err := svc.Create(ctx, p)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerPorts, "Ports", "reads the host ports of a project; replaces parsing the compose file", dockerProbeTimeout),
			func(ctx context.Context, _ Call, p dockerFolder) (Result, error) {
				v, err := svc.Ports(ctx, p.Folder)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerIsRunning, "IsRunning", "true when the engine has containers of the project; replaces `docker ps -a`", dockerProbeTimeout),
			func(ctx context.Context, _ Call, p dockerFolder) (Result, error) {
				v, err := svc.IsRunning(ctx, p.Folder)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerStart, "Start", "answers when `up` ends, with its cleaned output; Electron streamed the output into a toast", dockerStartTimeout),
			func(ctx context.Context, _ Call, p dockerFolder) (Result, error) {
				v, err := svc.Start(ctx, p.Folder)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerStop, "Stop", "answers when `down` ends; it also takes over a start still running", dockerStopTimeout),
			func(ctx context.Context, _ Call, p dockerFolder) (Result, error) {
				v, err := svc.Stop(ctx, p.Folder)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerCancel, "Cancel", "aborts the start or stop running on a project; true when there was one", 0),
			func(ctx context.Context, _ Call, p dockerFolder) (Result, error) {
				v, err := svc.Cancel(ctx, p.Folder)
				return Result{Value: v}, err
			}),
		Handle(spec(DockerDelete, "Delete", "refuses a project that has containers; Electron removed the folder and left them running", dockerDeleteTimeout),
			func(ctx context.Context, _ Call, p dockerDelete) (Result, error) {
				return Result{}, svc.Delete(ctx, p.Folder, p.KeepFiles)
			}),
	}
}
