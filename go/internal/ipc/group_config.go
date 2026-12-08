package ipc

import "context"

func init() { RegisterGroup("config", configGroup) }

// configAPI is the part of config.Service the channels use.
type configAPI interface {
	Get(ctx context.Context, section, key string) (value string, found bool, err error)
	Set(ctx context.Context, section, key, value string) error
}

const (
	copyrightSection = "security"
	copyrightKey     = "cassandraCopyrightAcknowledged"
)

func configGroup(d *Deps) []Entry { return configEntries(d.Config) }

func configEntries(svc configAPI) []Entry {
	return []Entry{
		// Electron answered on the request's own channel, to the intro window.
		Handle(Spec{
			Channel: "cassandra-copyright-acknowledged", Kind: KindSend, Windows: []string{WindowIntro},
			Targets: []string{"config.Service.Get"},
			Replies: []string{"cassandra-copyright-acknowledged"},
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			v, found, err := svc.Get(ctx, copyrightSection, copyrightKey)
			// A missing or unreadable setting means "not acknowledged": the
			// notice is shown again, as it was when the config read failed.
			acknowledged := err == nil && found && v == "true"
			return Result{Replies: []Reply{{Channel: "cassandra-copyright-acknowledged", Payload: acknowledged}}}, nil
		}),
		Handle(Spec{
			Channel: "cassandra-copyright-acknowledged:true", Kind: KindSend, Windows: []string{WindowIntro},
			Note:    "written at once; Electron waited 5 s",
			Targets: []string{"config.Service.Set"},
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			return Result{}, svc.Set(ctx, copyrightSection, copyrightKey, "true")
		}),
	}
}
