package ipc

import (
	"context"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
)

// The renderer read and wrote app-config.cfg itself through custom_modules/
// main/config.js. The shim's replacement of that module uses these two
// channels, which have no Electron counterpart, over the config service: the
// service keeps the file, the rules for what may be written and the merge.
const (
	ConfigGetAll  = "config:get-all"
	ConfigSetMany = "config:set-many"
)

func init() { RegisterGroup("appconfig", appConfigGroup) }

// appConfigAPI is the part of config.Service the channels use.
type appConfigAPI interface {
	GetAll(ctx context.Context) (map[string]map[string]string, error)
	SetMany(ctx context.Context, settings []config.Setting) error
}

type setManyPayload struct {
	Settings []config.Setting `json:"settings"`
}

func appConfigGroup(d *Deps) []Entry { return appConfigEntries(d.Config) }

func appConfigEntries(svc appConfigAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: ConfigGetAll, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"config.Service.GetAll"},
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			all, err := svc.GetAll(ctx)
			return Result{Value: all}, err
		}),
		Handle(Spec{
			Channel: ConfigSetMany, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"config.Service.SetMany"},
		}, func(ctx context.Context, _ Call, p setManyPayload) (Result, error) {
			return Result{}, svc.SetMany(ctx, p.Settings)
		}),
	}
}
