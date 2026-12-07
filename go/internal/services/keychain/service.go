package keychain

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
)

// Slot names accepted by Service. They are the only entries the webview can
// reach; the RSA key pair is deliberately not one of them.
const (
	// SlotClusterSecrets holds one JSON document of secrets per connection ID.
	SlotClusterSecrets = "clusterSecrets"
	// SlotVarsManifest is the variables manifest JSON.
	SlotVarsManifest = "varsManifest"
	// SlotVarsValues is the variables values JSON.
	SlotVarsValues = "varsValues"
	// SlotContentProtection is the content protection flag ("true"/"false").
	SlotContentProtection = "contentProtection"
	// SlotAIAssistant is the AI assistant flag ("true"/"false").
	SlotAIAssistant = "aiAssistant"
)

// Errors returned by Service. They carry no names, paths or values.
var (
	// ErrNotFound means the slot holds no value.
	ErrNotFound = errors.New("keychain: not found")
	// ErrInvalidSlot means the slot is unknown, or the operation or id does
	// not fit the slot.
	ErrInvalidSlot = errors.New("keychain: invalid slot")
	// ErrInvalidID means the connection ID is empty, too long or contains a
	// control character, '/' or ':'.
	ErrInvalidID = errors.New("keychain: invalid id")
	// ErrInvalidValue means the value contains a NUL byte or is not UTF-8.
	ErrInvalidValue = errors.New("keychain: invalid value")
	// ErrTooLarge means the value is over MaxValueBytes or over what the
	// platform keychain can hold (about 2.5 KB on Windows). Nothing was
	// stored.
	ErrTooLarge = errors.New("keychain: value too large")
	// ErrUnavailable means the OS keychain failed.
	ErrUnavailable = errors.New("keychain: unavailable")
)

// MaxValueBytes bounds a value accepted from the webview.
const MaxValueBytes = 64 * 1024

const maxIDBytes = 128

type slotDef struct {
	service string
	account string // fixed account; empty for per-id slots
	perID   bool
	delete  bool // whether the webview may delete it
}

// The service and account names are keytar's, as the renderer uses them.
var slots = map[string]slotDef{
	SlotClusterSecrets:    {service: "AxonOpsWorkbenchClustersSecrets", perID: true, delete: true},
	SlotVarsManifest:      {service: "AxonOpsWorkbenchVarsManifest", account: "content"},
	SlotVarsValues:        {service: "AxonOpsWorkbenchVarsValues", account: "content"},
	SlotContentProtection: {service: "AxonOpsWorkbenchContentProtection", account: "value"},
	SlotAIAssistant:       {service: "AxonOpsWorkbenchAIAssistant", account: "value"},
}

// Service is the part of the keychain the webview may use. It is the only
// type of this package registered with Wails. Its exported method set is part
// of the security boundary (see TestService_BoundSurface): do not add methods
// that take a service name, list entries, or reach the RSA key pair, and do
// not embed the store.
//
// The renderer enumerated connection secrets with findCredentials; here it
// asks for one connection ID at a time instead, and nothing lists accounts.
type Service struct {
	store crypto.KeyStore
}

// NewService returns the webview facade over store.
func NewService(store crypto.KeyStore) *Service { return &Service{store: store} }

func validID(id string) bool {
	if id == "" || len(id) > maxIDBytes || !utf8.ValidString(id) || strings.ContainsAny(id, "/:") {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// resolve maps a slot and id to a keychain entry.
func resolve(slot, id string) (service, account string, err error) {
	d, ok := slots[slot]
	if !ok {
		return "", "", ErrInvalidSlot
	}
	if !d.perID {
		if id != "" {
			return "", "", ErrInvalidSlot
		}
		return d.service, d.account, nil
	}
	if !validID(id) {
		return "", "", ErrInvalidID
	}
	return d.service, id, nil
}

// public keeps only this package's sentinels and context errors.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, crypto.ErrKeyNotFound):
		return ErrNotFound
	case errors.Is(err, crypto.ErrValueTooLarge):
		return ErrTooLarge
	default:
		return ErrUnavailable
	}
}

// Get returns the value of a slot. id names the connection for
// SlotClusterSecrets and must be empty for every other slot. An absent value
// is ErrNotFound.
func (s *Service) Get(ctx context.Context, slot, id string) (string, error) {
	service, account, err := resolve(slot, id)
	if err != nil {
		return "", err
	}
	v, err := s.store.Get(ctx, service, account)
	if err != nil {
		return "", public(err)
	}
	return v, nil
}

// Set stores the value of a slot, replacing any previous one. A value the
// platform cannot hold is ErrTooLarge and is never truncated.
func (s *Service) Set(ctx context.Context, slot, id, value string) error {
	service, account, err := resolve(slot, id)
	if err != nil {
		return err
	}
	if len(value) > MaxValueBytes {
		return ErrTooLarge
	}
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return ErrInvalidValue
	}
	return public(s.store.Set(ctx, service, account, value))
}

// Delete removes the secrets of one connection. Only SlotClusterSecrets can be
// deleted. Deleting an absent value is not an error.
func (s *Service) Delete(ctx context.Context, slot, id string) error {
	d, ok := slots[slot]
	if !ok || !d.delete {
		return ErrInvalidSlot
	}
	service, account, err := resolve(slot, id)
	if err != nil {
		return err
	}
	return public(s.store.Delete(ctx, service, account))
}
