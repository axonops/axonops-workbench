package ipc

import (
	"context"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/updater"
)

// UpdaterCheck is the channel that replaces the renderer's request to the
// GitHub releases API, which the page's content security policy refuses. It
// has no Electron counterpart. The page sends its own version and gets back
// whether a newer release exists; the address asked is fixed in Go.
const UpdaterCheck = "updater:check"

func init() { RegisterGroup("updater", updaterGroup) }

// updaterAPI is the part of updater.Service the channel uses.
type updaterAPI interface {
	Check(ctx context.Context, current string) (updater.Result, error)
}

type updaterPayload struct {
	Version string `json:"version"`
}

func updaterGroup(d *Deps) []Entry {
	if d.Updater == nil {
		return updaterEntries(nil)
	}
	return updaterEntries(d.Updater)
}

func updaterEntries(svc updaterAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: UpdaterCheck, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: 256,
			Timeout: 20 * time.Second,
			Targets: []string{"updater.Service.Check"},
			Note:    "answers {available, version, url, notes, assets}; notes are plain text of at most 16 KiB and each asset link is built in Go under the project's release download address; the page sends only its version, the release address is fixed in Go and the page opens a link through shell:open",
		}, func(ctx context.Context, _ Call, p updaterPayload) (Result, error) {
			if svc == nil {
				return Result{}, updater.ErrUnavailable
			}
			r, err := svc.Check(ctx, p.Version)
			if err != nil {
				return Result{}, err
			}
			assets := make([]map[string]any, 0, len(r.Assets))
			for _, a := range r.Assets {
				assets = append(assets, map[string]any{"name": a.Name, "size": a.Size, "url": a.URL})
			}
			return Result{Value: map[string]any{"available": r.Available, "version": r.Version, "url": r.URL, "notes": r.Notes, "assets": assets}}, nil
		}),
	}
}
