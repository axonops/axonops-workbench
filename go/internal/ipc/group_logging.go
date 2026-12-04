package ipc

import (
	"context"

	"github.com/axonops/axonops-workbench/go/internal/services/logging"
)

func init() { RegisterGroup("logging", loggingGroup) }

// loggingAPI is the part of logging.Service the channels use.
type loggingAPI interface {
	Init(ctx context.Context, data logging.InitData) error
	Add(ctx context.Context, e logging.Entry) error
	Info(ctx context.Context) (logging.SessionInfo, error)
}

// The renderer also sends the time it measured; the service takes its own, so
// the field is accepted and dropped.
type loggingInitPayload struct {
	Date int64  `json:"date"`
	ID   string `json:"id"`
}

type loggingAddPayload struct {
	Date int64  `json:"date"`
	Type string `json:"type"`
	Log  string `json:"log"`
}

// loggingInfo is what logging:get:info returns. Folder is always null: the
// service does not disclose the log folder, and the renderer already hides
// the folder row when it is null.
type loggingInfo struct {
	Folder *string `json:"folder"`
	File   *string `json:"file"`
}

func loggingGroup(d *Deps) []Entry { return loggingEntries(d.Logging) }

func loggingEntries(svc loggingAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: "logging:init", Kind: KindSend, Windows: []string{WindowMain},
			Targets: []string{"logging.Service.Init"},
		}, func(ctx context.Context, _ Call, p loggingInitPayload) (Result, error) {
			return Result{}, svc.Init(ctx, logging.InitData{ID: p.ID})
		}),
		Handle(Spec{
			Channel: "logging:add", Kind: KindSend, Windows: []string{WindowMain},
			Targets: []string{"logging.Service.Add"},
		}, func(ctx context.Context, _ Call, p loggingAddPayload) (Result, error) {
			return Result{}, svc.Add(ctx, logging.Entry{Type: p.Type, Log: p.Log})
		}),
		Handle(Spec{
			Channel: "logging:get:info", Kind: KindInvoke, Windows: []string{WindowMain},
			Note:    "folder is always null: the service does not disclose it, so the logs-folder row is hidden",
			Targets: []string{"logging.Service.Info"},
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			info, err := svc.Info(ctx)
			if err != nil {
				return Result{}, err
			}
			out := loggingInfo{}
			if info.File != "" {
				out.File = &info.File
			}
			return Result{Value: out}, nil
		}),
	}
}
