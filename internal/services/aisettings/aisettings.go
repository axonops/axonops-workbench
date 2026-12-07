// Package aisettings keeps the settings of the AI query mode: which provider
// answers, the model and base URL of each provider, and each provider's API
// key.
//
// The provider, models and URLs are kept in the [ai] section of the app
// config. The API keys are kept in the OS keychain, one entry per provider,
// and never go back to the webview: it can store or remove a key and learn
// whether one is stored, nothing else. APIKey, which reads a key, is for Go
// callers only and is not on Service.
package aisettings

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
)

// Errors returned by the manager. They carry no keys, URLs or names.
var (
	// ErrInvalidInput means a provider, model, URL or key was refused.
	ErrInvalidInput = errors.New("aisettings: invalid input")
	// ErrUnavailable means the config file or the keychain failed.
	ErrUnavailable = errors.New("aisettings: unavailable")
)

const (
	// Section is the app config section the settings are kept in.
	Section = "ai"
	// KeyService is the keychain service the API keys are kept under; the
	// account is the provider ID.
	KeyService = "AxonOpsWorkbenchAIProviderKeys"

	maxModelBytes = 128
	maxURLBytes   = 512
	maxKeyBytes   = 4096
)

// Provider is one provider the AI query mode can use.
type Provider struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	DefaultModel string `json:"defaultModel"`
	DefaultURL   string `json:"defaultURL"`
	// NeedsKey is true when the provider takes an API key.
	NeedsKey bool `json:"needsKey"`
	// NeedsURL is true when the provider has no fixed address and a base URL
	// must be set.
	NeedsURL bool `json:"needsURL"`
}

// The defaults follow cqlai's provider table, so a setting left empty means
// the same here as it does in cqlai.
var providers = []Provider{
	{ID: "anthropic", Name: "Anthropic", DefaultModel: "claude-opus-5", NeedsKey: true},
	{ID: "openai", Name: "OpenAI", DefaultModel: "gpt-4-turbo-preview", DefaultURL: "https://api.openai.com/v1", NeedsKey: true},
	{ID: "gemini", Name: "Google Gemini", DefaultModel: "gemini-3.8-flash", DefaultURL: "https://generativelanguage.googleapis.com/v1beta/openai", NeedsKey: true},
	{ID: "ollama", Name: "Ollama", DefaultModel: "llama3", DefaultURL: "http://localhost:11434/v1", NeedsURL: true},
	{ID: "openrouter", Name: "OpenRouter", DefaultModel: "openai/gpt-4-turbo-preview", DefaultURL: "https://openrouter.ai/api/v1", NeedsKey: true},
}

// Providers returns the providers in the order the Settings dialog lists them.
func Providers() []Provider { return append([]Provider(nil), providers...) }

func lookup(id string) (Provider, bool) {
	for _, p := range providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// ProviderSettings is one provider as the Settings dialog shows it. Model and
// URL are what the user set; empty means the default.
type ProviderSettings struct {
	Provider
	Model     string `json:"model"`
	URL       string `json:"url"`
	KeyStored bool   `json:"keyStored"`
}

// Settings is the whole AI section. Provider is empty when the AI query mode
// has no provider chosen.
type Settings struct {
	Provider  string             `json:"provider"`
	Providers []ProviderSettings `json:"providers"`
}

// ProviderUpdate is the model and URL of one provider to save.
type ProviderUpdate struct {
	ID    string `json:"id"`
	Model string `json:"model"`
	URL   string `json:"url"`
}

// Update is what the Settings dialog saves. A provider not listed in
// Providers keeps its model and URL.
type Update struct {
	Provider  string           `json:"provider"`
	Providers []ProviderUpdate `json:"providers"`
}

// Config is the part of the config store the manager uses.
type Config interface {
	Get(ctx context.Context, section, key string) (value string, found bool, err error)
	SetMany(ctx context.Context, changes []config.Setting) error
}

// Manager reads and writes the AI settings.
type Manager struct {
	cfg    Config
	keys   crypto.KeyStore
	prober Prober
	logf   func(ctx context.Context, msg string)
}

// NewManager returns a manager over the config store and the keychain.
func NewManager(cfg Config, keys crypto.KeyStore, opts ...Option) *Manager {
	m := &Manager{cfg: cfg, keys: keys}
	for _, o := range opts {
		o(m)
	}
	return m
}

func modelKey(id string) string { return id + "Model" }
func urlKey(id string) string   { return id + "URL" }

// Get returns the settings and, for each provider, whether a key is stored.
func (m *Manager) Get(ctx context.Context) (Settings, error) {
	chosen, err := m.get(ctx, "provider")
	if err != nil {
		return Settings{}, err
	}
	if _, ok := lookup(chosen); !ok {
		chosen = ""
	}
	out := Settings{Provider: chosen, Providers: make([]ProviderSettings, 0, len(providers))}
	for _, p := range providers {
		model, err := m.get(ctx, modelKey(p.ID))
		if err != nil {
			return Settings{}, err
		}
		u, err := m.get(ctx, urlKey(p.ID))
		if err != nil {
			return Settings{}, err
		}
		stored := false
		if p.NeedsKey {
			if stored, err = m.keyStored(ctx, p.ID); err != nil {
				return Settings{}, err
			}
		}
		out.Providers = append(out.Providers, ProviderSettings{Provider: p, Model: model, URL: u, KeyStored: stored})
	}
	return out, nil
}

func (m *Manager) get(ctx context.Context, key string) (string, error) {
	v, _, err := m.cfg.Get(ctx, Section, key)
	if err != nil {
		return "", m.unavailable(ctx, err)
	}
	return v, nil
}

func (m *Manager) keyStored(ctx context.Context, id string) (bool, error) {
	_, err := m.keys.Get(ctx, KeyService, id)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, crypto.ErrKeyNotFound):
		return false, nil
	default:
		return false, m.unavailable(ctx, err)
	}
}

// Save checks every value and writes them in one go; nothing is written when
// any value is refused.
func (m *Manager) Save(ctx context.Context, u Update) (Settings, error) {
	if u.Provider != "" {
		if _, ok := lookup(u.Provider); !ok {
			return Settings{}, ErrInvalidInput
		}
	}
	changes := []config.Setting{{Section: Section, Key: "provider", Value: u.Provider}}
	seen := map[string]bool{}
	for _, pu := range u.Providers {
		if _, ok := lookup(pu.ID); !ok || seen[pu.ID] {
			return Settings{}, ErrInvalidInput
		}
		seen[pu.ID] = true
		model := strings.TrimSpace(pu.Model)
		if !validModel(model) {
			return Settings{}, ErrInvalidInput
		}
		base := strings.TrimSpace(pu.URL)
		if !validURL(base) {
			return Settings{}, ErrInvalidInput
		}
		changes = append(changes,
			config.Setting{Section: Section, Key: modelKey(pu.ID), Value: model},
			config.Setting{Section: Section, Key: urlKey(pu.ID), Value: base},
		)
	}
	if err := m.cfg.SetMany(ctx, changes); err != nil {
		return Settings{}, m.unavailable(ctx, err)
	}
	return m.Get(ctx)
}

// SetKey stores the API key of a provider that takes one, replacing any key
// stored before. Surrounding whitespace, as a paste often carries, is dropped.
func (m *Manager) SetKey(ctx context.Context, provider, key string) error {
	p, ok := lookup(provider)
	if !ok || !p.NeedsKey {
		return ErrInvalidInput
	}
	key = strings.TrimSpace(key)
	if !validKey(key) {
		return ErrInvalidInput
	}
	if err := m.keys.Set(ctx, KeyService, p.ID, key); err != nil {
		return m.unavailable(ctx, err)
	}
	return nil
}

// DeleteKey removes the API key of a provider. Removing a key that is not
// stored is not an error.
func (m *Manager) DeleteKey(ctx context.Context, provider string) error {
	p, ok := lookup(provider)
	if !ok || !p.NeedsKey {
		return ErrInvalidInput
	}
	err := m.keys.Delete(ctx, KeyService, p.ID)
	if err != nil && !errors.Is(err, crypto.ErrKeyNotFound) {
		return m.unavailable(ctx, err)
	}
	return nil
}

// APIKey returns the stored API key of a provider. It is for Go callers only;
// the webview never reads a key back.
func (m *Manager) APIKey(ctx context.Context, provider string) (string, error) {
	p, ok := lookup(provider)
	if !ok || !p.NeedsKey {
		return "", ErrInvalidInput
	}
	k, err := m.keys.Get(ctx, KeyService, p.ID)
	if err != nil {
		if errors.Is(err, crypto.ErrKeyNotFound) {
			return "", err
		}
		return "", m.unavailable(ctx, err)
	}
	return k, nil
}

// ErrNotConfigured means no provider is chosen, or the chosen one has no key
// or URL to be reached with.
var ErrNotConfigured = errors.New("aisettings: no provider configured")

// Active is what the chosen provider is reached with: the model and URL, or
// their defaults when none is set, and the API key.
type Active struct {
	Provider string
	Model    string
	URL      string
	APIKey   string
}

// Active returns the chosen provider's settings and key. It is for Go
// callers only; the webview never reads a key back.
func (m *Manager) Active(ctx context.Context) (Active, error) {
	chosen, err := m.get(ctx, "provider")
	if err != nil {
		return Active{}, err
	}
	p, ok := lookup(chosen)
	if !ok {
		return Active{}, ErrNotConfigured
	}
	out := Active{Provider: p.ID}
	if out.Model, err = m.get(ctx, modelKey(p.ID)); err != nil {
		return Active{}, err
	}
	if out.URL, err = m.get(ctx, urlKey(p.ID)); err != nil {
		return Active{}, err
	}
	if out.Model == "" {
		out.Model = p.DefaultModel
	}
	if out.URL == "" {
		out.URL = p.DefaultURL
	}
	if p.NeedsURL && out.URL == "" {
		return Active{}, ErrNotConfigured
	}
	if p.NeedsKey {
		k, err := m.APIKey(ctx, p.ID)
		if errors.Is(err, crypto.ErrKeyNotFound) {
			return Active{}, ErrNotConfigured
		}
		if err != nil {
			return Active{}, err
		}
		out.APIKey = k
	}
	return out, nil
}

// unavailable keeps context errors and hides everything else from the page,
// so that no path or keychain detail reaches it; the cause is logged.
func (m *Manager) unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	// The cause stays in the log: a keychain or config error names no key
	if m.logf != nil {
		m.logf(ctx, "AI settings: the config file or the keychain failed: "+err.Error())
	}
	return ErrUnavailable
}

// Model names look like "claude-opus-5", "openai/gpt-4o" or "llama3:8b".
var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]*$`)

func validModel(v string) bool {
	return v == "" || len(v) <= maxModelBytes && modelRe.MatchString(v)
}

// validURL accepts an empty value (the default) or an absolute http(s) URL
// with a host and no user info, so that no credential ends up in the config
// file.
func validURL(v string) bool {
	if v == "" {
		return true
	}
	if len(v) > maxURLBytes || strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return false
	}
	u, err := url.Parse(v)
	if err != nil || u.User != nil || u.Host == "" || u.Opaque != "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// validKey accepts printable ASCII with no spaces, which every provider's keys
// are.
func validKey(v string) bool {
	if v == "" || len(v) > maxKeyBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= ' ' || v[i] >= 0x7f {
			return false
		}
	}
	return true
}
