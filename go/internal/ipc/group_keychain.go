package ipc

import (
	"context"
	"errors"
	"fmt"

	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
)

// The renderer reads and writes its secrets with keytar calls, not with a
// channel. The shim's keytar module turns those calls into these channels,
// which have no Electron counterpart; the mapping from keytar's service names
// to keychain slots is done here, in Go, and only the five names of the
// keychain service are known.
const (
	KeytarFind   = "keytar:find"
	KeytarSet    = "keytar:set"
	KeytarDelete = "keytar:delete"
)

func init() { RegisterGroup("keychain", keychainGroup) }

// keychainAPI is the part of keychain.Service the channels use.
type keychainAPI interface {
	Get(ctx context.Context, slot, id string) (string, error)
	Set(ctx context.Context, slot, id, value string) error
	Delete(ctx context.Context, slot, id string) error
}

// slotByService maps keytar service names to slots, and says which slots
// keep one entry per account (the account is then the ID) and which have a
// fixed account.
var slotByService = map[string]struct {
	slot    string
	account string // fixed account of the slot, or "" when the account is the ID
}{
	"AxonOpsWorkbenchClustersSecrets":   {keychain.SlotClusterSecrets, ""},
	"AxonOpsWorkbenchVarsManifest":      {keychain.SlotVarsManifest, "content"},
	"AxonOpsWorkbenchVarsValues":        {keychain.SlotVarsValues, "content"},
	"AxonOpsWorkbenchContentProtection": {keychain.SlotContentProtection, "value"},
	"AxonOpsWorkbenchAIAssistant":       {keychain.SlotAIAssistant, "value"},
}

type keytarRef struct {
	Service string `json:"service"`
	Account string `json:"account"`
}

type keytarSet struct {
	Service  string `json:"service"`
	Account  string `json:"account"`
	Password string `json:"password"`
}

// resolveKeytar returns the slot and the ID the keychain service takes. A
// service with a fixed account accepts only that account (or none, for
// findPassword, which names no account).
func resolveKeytar(service, account string, accountRequired bool) (slot, id string, err error) {
	d, ok := slotByService[service]
	if !ok {
		return "", "", fmt.Errorf("%w: unknown keychain service", ErrBadPayload)
	}
	if d.account == "" { // per-account slot: the account is the ID
		if account == "" {
			return "", "", fmt.Errorf("%w: account required", ErrBadPayload)
		}
		return d.slot, account, nil
	}
	if account != "" && account != d.account || accountRequired && account == "" {
		return "", "", fmt.Errorf("%w: unknown keychain account", ErrBadPayload)
	}
	return d.slot, "", nil
}

func keychainGroup(d *Deps) []Entry { return keychainEntries(d.Keychain) }

func keychainEntries(svc keychainAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: KeytarFind, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"keychain.Service.Get"},
		}, func(ctx context.Context, _ Call, p keytarRef) (Result, error) {
			slot, id, err := resolveKeytar(p.Service, p.Account, false)
			if err != nil {
				return Result{}, err
			}
			v, err := svc.Get(ctx, slot, id)
			if errors.Is(err, keychain.ErrNotFound) {
				return Result{Value: nil}, nil // keytar answers null
			}
			return Result{Value: v}, err
		}),
		Handle(Spec{
			Channel: KeytarSet, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"keychain.Service.Set"},
		}, func(ctx context.Context, _ Call, p keytarSet) (Result, error) {
			slot, id, err := resolveKeytar(p.Service, p.Account, true)
			if err != nil {
				return Result{}, err
			}
			return Result{}, svc.Set(ctx, slot, id, p.Password)
		}),
		Handle(Spec{
			Channel: KeytarDelete, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{"keychain.Service.Delete"},
		}, func(ctx context.Context, _ Call, p keytarRef) (Result, error) {
			slot, id, err := resolveKeytar(p.Service, p.Account, true)
			if err != nil {
				return Result{}, err
			}
			err = svc.Delete(ctx, slot, id)
			// keytar answers whether an entry was removed.
			if errors.Is(err, keychain.ErrNotFound) {
				return Result{Value: false}, nil
			}
			return Result{Value: err == nil}, err
		}),
	}
}
