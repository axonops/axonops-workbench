package ipc

import (
	"context"
	"errors"

	"github.com/axonops/axonops-workbench/go/internal/services/toolpaths"
)

// Settings keeps extra folders for the containers tool (docker or podman).
// Electron's page took them as typed text and checked them with fs.accessSync;
// the Go build has no such channel. A folder is chosen in a folder dialog
// (dialog:create, which answers with a grant), and these channels use the
// grant. None of them takes a path from the page: a folder is added with its
// grant and removed with the ID the list gave it.
//
//	settings:tool-paths:get                      -> [{tool, folders: [{id, path, status}]}]
//	settings:tool-paths:add    {tool, grant}     -> {status, tools}
//	settings:tool-paths:remove {tool, id}        -> [{tool, folders}]
//
// Changes are written at once, not with the Settings dialog's Save button.
const (
	ToolPathsGet    = "settings:tool-paths:get"
	ToolPathsAdd    = "settings:tool-paths:add"
	ToolPathsRemove = "settings:tool-paths:remove"

	toolPathsMaxPayload = 1 << 10
)

func init() { RegisterGroup("toolpaths", toolPathsGroup) }

// toolPathsAPI is the part of toolpaths.Service the channels use.
type toolPathsAPI interface {
	List(ctx context.Context) ([]toolpaths.Tool, error)
	Add(ctx context.Context, tool, grant string) (toolpaths.AddResult, error)
	Remove(ctx context.Context, tool, id string) ([]toolpaths.Tool, error)
}

type toolPathsAddPayload struct {
	Tool  string `json:"tool"`
	Grant string `json:"grant"`
}

type toolPathsRemovePayload struct {
	Tool string `json:"tool"`
	ID   string `json:"id"`
}

func toolPathsGroup(d *Deps) []Entry {
	// A nil service pointer in an interface is not a nil interface.
	if d.ToolPaths == nil {
		return toolPathsEntries(nil)
	}
	return toolPathsEntries(d.ToolPaths)
}

var errToolPathsUnavailable = errors.New("ipc: tool paths unavailable")

func toolPathsEntries(svc toolPathsAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: ToolPathsGet, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"toolpaths.Service.List"},
			Note:    "the folders of both tools, each with a status the page shows (ok, missing, not-folder, not-accessible, relative, protected, no-tool, invalid)",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			if svc == nil {
				return Result{}, errToolPathsUnavailable
			}
			tools, err := svc.List(ctx)
			return Result{Value: tools}, err
		}),
		Handle(Spec{
			Channel: ToolPathsAdd, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: toolPathsMaxPayload,
			Targets: []string{"toolpaths.Service.Add"},
			Note: "adds the folder a folder-dialog grant stands for (the grant is used up); a folder that fails the check is " +
				"answered with its status and nothing is written",
		}, func(ctx context.Context, _ Call, p toolPathsAddPayload) (Result, error) {
			if svc == nil {
				return Result{}, errToolPathsUnavailable
			}
			if !isGrantToken(p.Grant) {
				return Result{}, ErrBadPayload
			}
			res, err := svc.Add(ctx, p.Tool, p.Grant)
			if errors.Is(err, toolpaths.ErrInvalidInput) {
				return Result{}, ErrBadPayload
			}
			return Result{Value: res}, err
		}),
		Handle(Spec{
			Channel: ToolPathsRemove, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: toolPathsMaxPayload,
			Targets: []string{"toolpaths.Service.Remove"},
			Note:    "removes a folder by the ID the list gave it, whatever its status",
		}, func(ctx context.Context, _ Call, p toolPathsRemovePayload) (Result, error) {
			if svc == nil {
				return Result{}, errToolPathsUnavailable
			}
			tools, err := svc.Remove(ctx, p.Tool, p.ID)
			if errors.Is(err, toolpaths.ErrInvalidInput) {
				return Result{}, ErrBadPayload
			}
			return Result{Value: tools}, err
		}),
	}
}
