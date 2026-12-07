package ipc

import (
	"context"
	"errors"
	"time"

	"github.com/axonops/axonops-workbench/internal/services/aisettings"
)

// The AI section of the Settings dialog: the provider the AI query mode uses,
// the model and base URL of each provider, and each provider's API key.
//
//	settings:ai:get                                   -> {provider, providers: [{id, name, defaultModel, defaultURL, needsKey, needsURL, model, url, keyStored}]}
//	settings:ai:save       {provider, providers: [{id, model, url}]} -> same as get
//	settings:ai:key:set    {provider, key}            -> null
//	settings:ai:key:delete {provider}                 -> null
//	settings:ai:test       null                       -> {ok, reason, status, message, provider, model}
//	settings:ai:models     {provider, url?}           -> {models, reason, message}
//
// A key goes into the OS keychain and is never answered back: the page learns
// only whether one is stored.
const (
	AISettingsGet       = "settings:ai:get"
	AISettingsSave      = "settings:ai:save"
	AISettingsKeySet    = "settings:ai:key:set"
	AISettingsKeyDelete = "settings:ai:key:delete"
	AISettingsTest      = "settings:ai:test"
	AISettingsModels    = "settings:ai:models"

	// aiSettingsTestTimeout covers the provider's answer to the check.
	aiSettingsTestTimeout = 45 * time.Second

	aiSettingsMaxPayload = 16 << 10
)

func init() { RegisterGroup("aisettings", aiSettingsGroup) }

// aiSettingsAPI is the part of aisettings.Service the channels use.
type aiSettingsAPI interface {
	Get(ctx context.Context) (aisettings.Settings, error)
	Save(ctx context.Context, u aisettings.Update) (aisettings.Settings, error)
	SetKey(ctx context.Context, provider, key string) error
	DeleteKey(ctx context.Context, provider string) error
	Test(ctx context.Context) (aisettings.Check, error)
	Models(ctx context.Context, r aisettings.ModelsRequest) (aisettings.Models, error)
}

type aiKeySetPayload struct {
	Provider string `json:"provider"`
	Key      string `json:"key"`
}

type aiKeyDeletePayload struct {
	Provider string `json:"provider"`
}

func aiSettingsGroup(d *Deps) []Entry {
	// A nil service pointer in an interface is not a nil interface.
	if d.AISettings == nil {
		return aiSettingsEntries(nil)
	}
	return aiSettingsEntries(d.AISettings)
}

var errAISettingsUnavailable = errors.New("ipc: AI settings unavailable")

// aiSettingsErr turns a refused value into ErrBadPayload and passes the rest.
func aiSettingsErr(err error) error {
	if errors.Is(err, aisettings.ErrInvalidInput) {
		return ErrBadPayload
	}
	return err
}

func aiSettingsEntries(svc aiSettingsAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: AISettingsTest, Kind: KindInvoke, Windows: []string{WindowMain}, Timeout: aiSettingsTestTimeout,
			Targets: []string{"aisettings.Service.Test"},
			Note: "sends a plain request to the provider of the saved settings; answers whether it worked and, if not, " +
				"why in the provider's words with the key taken out",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			if svc == nil {
				return Result{}, errAISettingsUnavailable
			}
			c, err := svc.Test(ctx)
			return Result{Value: c}, aiSettingsErr(err)
		}),
		Handle(Spec{
			Channel: AISettingsModels, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: aiSettingsMaxPayload,
			Timeout: aiSettingsTestTimeout, Targets: []string{"aisettings.Service.Models"},
			Note: "the models a provider offers, asked with the stored key and the saved or given base URL; " +
				"no models and the reason when it cannot be asked",
		}, func(ctx context.Context, _ Call, r aisettings.ModelsRequest) (Result, error) {
			if svc == nil {
				return Result{}, errAISettingsUnavailable
			}
			ms, err := svc.Models(ctx, r)
			return Result{Value: ms}, aiSettingsErr(err)
		}),
		Handle(Spec{
			Channel: AISettingsGet, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"aisettings.Service.Get"},
			Note:    "the chosen provider and every provider's model, URL and whether a key is stored; never a key",
		}, func(ctx context.Context, _ Call, _ None) (Result, error) {
			if svc == nil {
				return Result{}, errAISettingsUnavailable
			}
			s, err := svc.Get(ctx)
			return Result{Value: s}, err
		}),
		Handle(Spec{
			Channel: AISettingsSave, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: aiSettingsMaxPayload,
			Targets: []string{"aisettings.Service.Save"},
			Note:    "saves the chosen provider and the models and URLs; nothing is written when a value is refused",
		}, func(ctx context.Context, _ Call, p aisettings.Update) (Result, error) {
			if svc == nil {
				return Result{}, errAISettingsUnavailable
			}
			s, err := svc.Save(ctx, p)
			if err != nil {
				return Result{}, aiSettingsErr(err)
			}
			return Result{Value: s}, nil
		}),
		Handle(Spec{
			Channel: AISettingsKeySet, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: aiSettingsMaxPayload,
			Targets: []string{"aisettings.Service.SetKey"},
			Note:    "stores a provider's API key in the OS keychain",
		}, func(ctx context.Context, _ Call, p aiKeySetPayload) (Result, error) {
			if svc == nil {
				return Result{}, errAISettingsUnavailable
			}
			return Result{}, aiSettingsErr(svc.SetKey(ctx, p.Provider, p.Key))
		}),
		Handle(Spec{
			Channel: AISettingsKeyDelete, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: aiSettingsMaxPayload,
			Targets: []string{"aisettings.Service.DeleteKey"},
			Note:    "removes a provider's API key from the OS keychain",
		}, func(ctx context.Context, _ Call, p aiKeyDeletePayload) (Result, error) {
			if svc == nil {
				return Result{}, errAISettingsUnavailable
			}
			return Result{}, aiSettingsErr(svc.DeleteKey(ctx, p.Provider))
		}),
	}
}
