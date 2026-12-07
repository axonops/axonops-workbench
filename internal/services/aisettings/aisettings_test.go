package aisettings

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

type memConfig struct {
	vals   map[string]string
	writes int
	err    error
}

func newMemConfig() *memConfig { return &memConfig{vals: map[string]string{}} }

func (c *memConfig) Get(_ context.Context, sect, key string) (string, bool, error) {
	if c.err != nil {
		return "", false, c.err
	}
	v, ok := c.vals[sect+"."+key]
	return v, ok, nil
}

func (c *memConfig) SetMany(_ context.Context, changes []config.Setting) error {
	if c.err != nil {
		return c.err
	}
	c.writes++
	for _, s := range changes {
		c.vals[s.Section+"."+s.Key] = s.Value
	}
	return nil
}

func newTestManager() (*Manager, *memConfig, *keychaintest.Store) {
	cfg, keys := newMemConfig(), keychaintest.New()
	return NewManager(cfg, keys), cfg, keys
}

func findProvider(t *testing.T, s Settings, id string) ProviderSettings {
	t.Helper()
	for _, p := range s.Providers {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("provider %q not listed", id)
	return ProviderSettings{}
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"DeleteKey", "Get", "Models", "Save", "SetKey", "Test"}; !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
	st := reflect.TypeOf(Service{})
	for i := 0; i < st.NumField(); i++ {
		if st.Field(i).Anonymous || st.Field(i).IsExported() {
			t.Fatalf("field %s would widen the bound surface", st.Field(i).Name)
		}
	}
}

func TestGet_EmptyConfigListsEveryProviderWithDefaults(t *testing.T) {
	m, _, _ := newTestManager()
	s, err := m.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Provider != "" {
		t.Fatalf("provider = %q, want none", s.Provider)
	}
	if len(s.Providers) != len(providers) {
		t.Fatalf("%d providers listed, want %d", len(s.Providers), len(providers))
	}
	for _, p := range s.Providers {
		if p.DefaultModel == "" || p.Model != "" || p.URL != "" || p.KeyStored {
			t.Errorf("%s = %+v, want a default model and nothing set", p.ID, p)
		}
	}
	if o := findProvider(t, s, "ollama"); o.NeedsKey || !o.NeedsURL {
		t.Errorf("ollama needsKey=%v needsURL=%v, want a URL and no key", o.NeedsKey, o.NeedsURL)
	}
}

func TestSave_WritesProviderModelAndURLInOneGo(t *testing.T) {
	m, cfg, _ := newTestManager()
	s, err := m.Save(context.Background(), Update{
		Provider: "ollama",
		Providers: []ProviderUpdate{
			{ID: "ollama", Model: " llama3:8b ", URL: "http://gpu-box:11434/v1"},
			{ID: "openrouter", Model: "anthropic/claude-opus-5"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.writes != 1 {
		t.Fatalf("%d writes, want 1", cfg.writes)
	}
	if s.Provider != "ollama" {
		t.Fatalf("provider = %q", s.Provider)
	}
	if o := findProvider(t, s, "ollama"); o.Model != "llama3:8b" || o.URL != "http://gpu-box:11434/v1" {
		t.Fatalf("ollama = %+v", o)
	}
	if cfg.vals["ai.openrouterModel"] != "anthropic/claude-opus-5" {
		t.Fatalf("openrouter model = %q", cfg.vals["ai.openrouterModel"])
	}
}

func TestSave_ProviderNotListedKeepsItsValues(t *testing.T) {
	m, cfg, _ := newTestManager()
	cfg.vals["ai.openaiModel"] = "gpt-4o"
	if _, err := m.Save(context.Background(), Update{Provider: "anthropic"}); err != nil {
		t.Fatal(err)
	}
	if cfg.vals["ai.openaiModel"] != "gpt-4o" {
		t.Fatalf("openai model = %q, want it kept", cfg.vals["ai.openaiModel"])
	}
}

func TestSave_RefusesBadValuesAndWritesNothing(t *testing.T) {
	cases := map[string]Update{
		"unknown provider":          {Provider: "skynet"},
		"unknown provider in list":  {Providers: []ProviderUpdate{{ID: "skynet"}}},
		"provider listed twice":     {Providers: []ProviderUpdate{{ID: "openai"}, {ID: "openai"}}},
		"model with a space":        {Providers: []ProviderUpdate{{ID: "openai", Model: "gpt 4"}}},
		"model with a newline":      {Providers: []ProviderUpdate{{ID: "openai", Model: "gpt\n[security]"}}},
		"model too long":            {Providers: []ProviderUpdate{{ID: "openai", Model: strings.Repeat("a", 129)}}},
		"URL not http":              {Providers: []ProviderUpdate{{ID: "ollama", URL: "file:///etc/passwd"}}},
		"URL with no host":          {Providers: []ProviderUpdate{{ID: "ollama", URL: "http:///v1"}}},
		"URL relative":              {Providers: []ProviderUpdate{{ID: "ollama", URL: "localhost:11434"}}},
		"URL with a password":       {Providers: []ProviderUpdate{{ID: "ollama", URL: "https://me:secret@host/v1"}}},
		"URL with a control char":   {Providers: []ProviderUpdate{{ID: "ollama", URL: "http://host/\x00"}}},
		"URL too long":              {Providers: []ProviderUpdate{{ID: "ollama", URL: "http://h/" + strings.Repeat("a", 512)}}},
		"bad value after good ones": {Provider: "openai", Providers: []ProviderUpdate{{ID: "openai", Model: "gpt-4o"}, {ID: "gemini", URL: "ftp://x"}}},
	}
	for name, u := range cases {
		t.Run(name, func(t *testing.T) {
			m, cfg, _ := newTestManager()
			if _, err := m.Save(context.Background(), u); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if cfg.writes != 0 || len(cfg.vals) != 0 {
				t.Fatalf("config written: %v", cfg.vals)
			}
		})
	}
}

func TestSave_ClearingAProviderIsAllowed(t *testing.T) {
	m, cfg, _ := newTestManager()
	cfg.vals["ai.provider"] = "openai"
	s, err := m.Save(context.Background(), Update{Provider: ""})
	if err != nil {
		t.Fatal(err)
	}
	if s.Provider != "" {
		t.Fatalf("provider = %q, want none", s.Provider)
	}
}

func TestGet_UnknownProviderInFileReadsAsNone(t *testing.T) {
	m, cfg, _ := newTestManager()
	cfg.vals["ai.provider"] = "skynet"
	s, err := m.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Provider != "" {
		t.Fatalf("provider = %q, want none", s.Provider)
	}
}

func TestKeys_StoredInKeychainAndNeverAnswered(t *testing.T) {
	ctx := context.Background()
	m, cfg, keys := newTestManager()
	const secret = "sk-ant-api03-abcdef"
	if err := m.SetKey(ctx, "anthropic", "  "+secret+"\n"); err != nil {
		t.Fatal(err)
	}
	if v, err := keys.Get(ctx, KeyService, "anthropic"); err != nil || v != secret {
		t.Fatalf("keychain holds %q, %v", v, err)
	}
	for k, v := range cfg.vals {
		if strings.Contains(v, secret) {
			t.Fatalf("key written to config at %s", k)
		}
	}
	s, err := m.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !findProvider(t, s, "anthropic").KeyStored || findProvider(t, s, "openai").KeyStored {
		t.Fatal("keyStored does not follow the keychain")
	}
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), secret) {
		t.Fatal("the settings answered to the page contain the key")
	}
	if got, err := m.APIKey(ctx, "anthropic"); err != nil || got != secret {
		t.Fatalf("APIKey = %q, %v", got, err)
	}
	if err := m.DeleteKey(ctx, "anthropic"); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteKey(ctx, "anthropic"); err != nil {
		t.Fatalf("removing an absent key: %v", err)
	}
	s, _ = m.Get(ctx)
	if findProvider(t, s, "anthropic").KeyStored {
		t.Fatal("key still reported after delete")
	}
}

func TestKeys_RefusesBadInput(t *testing.T) {
	cases := map[string][2]string{
		"unknown provider":       {"skynet", "sk-1"},
		"provider without a key": {"ollama", "sk-1"},
		"empty key":              {"openai", "   "},
		"key with a space":       {"openai", "sk 1"},
		"key with non-ASCII":     {"openai", "sk-é"},
		"key too long":           {"openai", strings.Repeat("k", maxKeyBytes+1)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m, _, keys := newTestManager()
			if err := m.SetKey(context.Background(), c[0], c[1]); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if len(keys.Calls()) != 0 {
				t.Fatal("keychain touched")
			}
		})
	}
	m, _, _ := newTestManager()
	if err := m.DeleteKey(context.Background(), "ollama"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("delete for a provider without a key: %v", err)
	}
}

func TestErrors_HideBackendDetail(t *testing.T) {
	ctx := context.Background()
	m, cfg, keys := newTestManager()
	keys.FailWith(errors.New("dbus: /home/me/.local/share/keyrings locked"))
	if err := m.SetKey(ctx, "openai", "sk-1"); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "home") {
		t.Fatalf("SetKey err = %v", err)
	}
	if _, err := m.Get(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Get err = %v", err)
	}
	cfg.err = errors.New("open /home/me/app-config.cfg: permission denied")
	if _, err := m.Save(ctx, Update{Provider: "openai"}); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "home") {
		t.Fatalf("Save err = %v", err)
	}
}

func TestErrors_KeepCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m, cfg, _ := newTestManager()
	cfg.err = context.Canceled
	if _, err := m.Get(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestProviders_ReturnsACopy(t *testing.T) {
	p := Providers()
	p[0].ID = "changed"
	if Providers()[0].ID == "changed" {
		t.Fatal("Providers exposes the table")
	}
}

func TestActive_ChosenProviderWithDefaultsAndKey(t *testing.T) {
	ctx := context.Background()
	m, cfg, _ := newTestManager()
	if _, err := m.Active(ctx); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nothing chosen: %v", err)
	}
	cfg.vals["ai.provider"] = "anthropic"
	if _, err := m.Active(ctx); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no key: %v", err)
	}
	if err := m.SetKey(ctx, "anthropic", "sk-ant-1"); err != nil {
		t.Fatal(err)
	}
	a, err := m.Active(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if a.Provider != "anthropic" || a.APIKey != "sk-ant-1" || a.Model != "claude-opus-5" {
		t.Fatalf("active = %+v", a)
	}
	cfg.vals["ai.anthropicModel"] = "claude-sonnet-5-5"
	if a, _ = m.Active(ctx); a.Model != "claude-sonnet-5-5" {
		t.Fatalf("model = %q, want the saved one", a.Model)
	}
}

func TestActive_OllamaNeedsNoKey(t *testing.T) {
	m, cfg, _ := newTestManager()
	cfg.vals["ai.provider"] = "ollama"
	a, err := m.Active(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a.URL != "http://localhost:11434/v1" || a.APIKey != "" {
		t.Fatalf("active = %+v", a)
	}
}

func TestActive_KeychainFailureIsUnavailable(t *testing.T) {
	m, cfg, keys := newTestManager()
	cfg.vals["ai.provider"] = "openai"
	keys.FailWith(errors.New("locked"))
	if _, err := m.Active(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}
