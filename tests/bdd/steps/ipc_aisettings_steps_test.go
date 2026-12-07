//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/ipc"
	"github.com/axonops/axonops-workbench/internal/services/aisettings"
	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

// aiSettingsState is the keychain of one scenario. registerIPCAISettings runs
// once per scenario, so each scenario gets its own.
type aiSettingsState struct {
	keys *keychaintest.Store
	// prober stands for cqlai's pkg/ai, which reaches the providers.
	prober *bddProber
}

// bddProber answers checks and model lists as the scenario set, and
// remembers what it was asked with.
type bddProber struct {
	failure *aisettings.Failure
	models  []string
	asked   []aisettings.Active
}

func (p *bddProber) Check(_ context.Context, a aisettings.Active) *aisettings.Failure {
	p.asked = append(p.asked, a)
	return p.failure
}

func (p *bddProber) Models(_ context.Context, a aisettings.Active) ([]string, *aisettings.Failure) {
	p.asked = append(p.asked, a)
	return p.models, p.failure
}

func (w *world) aiSettingsLayer(st *aiSettingsState) error {
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	cfg := "[ai]\nprovider=\n"
	for _, p := range aisettings.Providers() {
		cfg += p.ID + "Model=\n" + p.ID + "URL=\n"
	}
	if err := writeFile(w.cfgPath, []byte(cfg+"\n")); err != nil {
		return err
	}
	st.keys = keychaintest.New()
	st.prober = &bddProber{}
	deps := &ipc.Deps{
		Host:       quietHost{},
		Config:     config.NewService(w.store()),
		AISettings: aisettings.NewService(aisettings.NewManager(w.store(), st.keys, aisettings.WithProber(st.prober))),
	}
	reg, err := ipc.NewRegistry(deps)
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theAIProviderIsChosen(id string) error {
	return w.store().SetMany(context.Background(), []config.Setting{{Section: "ai", Key: "provider", Value: id}})
}

func (w *world) theCheckReports(reason, message string) error {
	if w.ip.err != nil {
		return fmt.Errorf("the call failed: %v", w.ip.err)
	}
	b, _ := json.Marshal(w.ip.value)
	var c aisettings.Check
	if err := json.Unmarshal(b, &c); err != nil {
		return err
	}
	if c.Reason != reason || c.Message != message || c.OK != (reason == aisettings.ReasonOK) {
		return fmt.Errorf("the check answered %s", b)
	}
	return nil
}

func (st *aiSettingsState) theProviderWasAskedWithTheKey(key string) error {
	if len(st.prober.asked) == 0 {
		return errors.New("the provider was not asked")
	}
	if got := st.prober.asked[len(st.prober.asked)-1].APIKey; got != key {
		return fmt.Errorf("the provider was asked with the key %q", got)
	}
	return nil
}

func (st *aiSettingsState) theProviderWasNotAsked() error {
	if len(st.prober.asked) != 0 {
		return fmt.Errorf("the provider was asked %d times", len(st.prober.asked))
	}
	return nil
}

func (w *world) lastAIModels() (aisettings.Models, error) {
	var ms aisettings.Models
	if w.ip.err != nil {
		return ms, fmt.Errorf("the call failed: %v", w.ip.err)
	}
	b, _ := json.Marshal(w.ip.value)
	return ms, json.Unmarshal(b, &ms)
}

func (w *world) theAnswerDoesNotMention(text string) error {
	b, _ := json.Marshal(w.ip.value)
	if strings.Contains(string(b), text) {
		return fmt.Errorf("the answer mentions %q: %s", text, b)
	}
	return nil
}

func (w *world) lastAISettings() (aisettings.Settings, error) {
	var s aisettings.Settings
	if w.ip.err != nil {
		return s, fmt.Errorf("the call failed: %v", w.ip.err)
	}
	b, _ := json.Marshal(w.ip.value)
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("the answer is not AI settings: %s", b)
	}
	return s, nil
}

func (w *world) lastAIProvider(id string) (aisettings.ProviderSettings, error) {
	s, err := w.lastAISettings()
	if err != nil {
		return aisettings.ProviderSettings{}, err
	}
	for _, p := range s.Providers {
		if p.ID == id {
			return p, nil
		}
	}
	return aisettings.ProviderSettings{}, fmt.Errorf("provider %q not in the answer", id)
}

func (w *world) theChosenAIProviderIs(want string) error {
	s, err := w.lastAISettings()
	if err != nil {
		return err
	}
	if s.Provider != want {
		return fmt.Errorf("chosen provider = %q, want %q", s.Provider, want)
	}
	return nil
}

func (w *world) theAIProvidersListedAre(list string) error {
	s, err := w.lastAISettings()
	if err != nil {
		return err
	}
	var got []string
	for _, p := range s.Providers {
		if p.DefaultModel == "" {
			return fmt.Errorf("provider %q has no default model", p.ID)
		}
		got = append(got, p.ID)
	}
	if strings.Join(got, ",") != list {
		return fmt.Errorf("providers = %s, want %s", strings.Join(got, ","), list)
	}
	return nil
}

func (w *world) theAIProviderHasModelAndURL(id, model, url string) error {
	p, err := w.lastAIProvider(id)
	if err != nil {
		return err
	}
	if p.Model != model || p.URL != url {
		return fmt.Errorf("%s has model %q and URL %q", id, p.Model, p.URL)
	}
	return nil
}

func (w *world) theAIProviderKeyStored(id, state string) error {
	p, err := w.lastAIProvider(id)
	if err != nil {
		return err
	}
	if want := state == "a key"; p.KeyStored != want {
		return fmt.Errorf("%s keyStored = %v, want %v", id, p.KeyStored, want)
	}
	return nil
}

func (w *world) theConfigValueIs(path, want string) error {
	sect, key, ok := strings.Cut(path, ".")
	if !ok {
		return fmt.Errorf("%q is not section.key", path)
	}
	got, _, err := w.store().Get(context.Background(), sect, key)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s = %q, want %q", path, got, want)
	}
	return nil
}

func (w *world) theConfigFileDoesNotContain(text string) error {
	b, err := os.ReadFile(w.cfgPath)
	if err != nil {
		return err
	}
	if strings.Contains(string(b), text) {
		return errors.New("the config file holds a cleartext secret")
	}
	return nil
}

func (st *aiSettingsState) keyIsStored(key, id string) error {
	return st.keys.Set(context.Background(), aisettings.KeyService, id, key)
}

func (st *aiSettingsState) theKeychainHoldsKey(key, id string) error {
	got, err := st.keys.Get(context.Background(), aisettings.KeyService, id)
	if err != nil {
		return fmt.Errorf("no key for %s: %v", id, err)
	}
	if got != key {
		return fmt.Errorf("the keychain holds another key for %s", id)
	}
	return nil
}

func (st *aiSettingsState) theKeychainHoldsNoKey(id string) error {
	_, err := st.keys.Get(context.Background(), aisettings.KeyService, id)
	if !errors.Is(err, crypto.ErrKeyNotFound) {
		return fmt.Errorf("a key is stored for %s (%v)", id, err)
	}
	return nil
}

func registerIPCAISettings(sc *godog.ScenarioContext, w *world) {
	st := &aiSettingsState{}
	sc.Step(`^the ipc layer over the AI settings service$`, func() error { return w.aiSettingsLayer(st) })
	sc.Step(`^no AI provider is chosen$`, func() error { return w.theChosenAIProviderIs("") })
	sc.Step(`^the chosen AI provider is "([^"]*)"$`, w.theChosenAIProviderIs)
	sc.Step(`^the AI providers listed are "([^"]*)"$`, w.theAIProvidersListedAre)
	sc.Step(`^the AI provider "([^"]*)" has the model "([^"]*)" and the URL "([^"]*)"$`, w.theAIProviderHasModelAndURL)
	sc.Step(`^the AI provider "([^"]*)" has (a key|no key) stored$`, w.theAIProviderKeyStored)
	sc.Step(`^the config value "([^"]*)" is "([^"]*)"$`, w.theConfigValueIs)
	sc.Step(`^the config file does not contain "([^"]*)"$`, w.theConfigFileDoesNotContain)
	sc.Step(`^the AI key "([^"]*)" is stored for "([^"]*)"$`, st.keyIsStored)
	sc.Step(`^the keychain holds the AI key "([^"]*)" for "([^"]*)"$`, st.theKeychainHoldsKey)
	sc.Step(`^the AI provider "([^"]*)" is chosen$`, w.theAIProviderIsChosen)
	sc.Step(`^the provider refuses with the reason "([^"]*)", the status (\d+) and the message "([^"]*)"$`, func(reason string, status int, msg string) error {
		st.prober.failure = &aisettings.Failure{Reason: reason, Status: status, Message: msg}
		return nil
	})
	sc.Step(`^the provider offers the models "([^"]*)"$`, func(list string) error {
		st.prober.models = strings.Split(list, ",")
		return nil
	})
	sc.Step(`^the check reports the reason "([^"]*)" and the message "([^"]*)"$`, w.theCheckReports)
	sc.Step(`^the provider was asked with the key "([^"]*)"$`, st.theProviderWasAskedWithTheKey)
	sc.Step(`^the provider was not asked$`, st.theProviderWasNotAsked)
	sc.Step(`^the models listed are "([^"]*)"$`, func(want string) error {
		ms, err := w.lastAIModels()
		if err != nil {
			return err
		}
		if strings.Join(ms.Models, ",") != want || ms.Reason != aisettings.ReasonOK {
			return fmt.Errorf("models = %+v", ms)
		}
		return nil
	})
	sc.Step(`^no models are listed, for the reason "([^"]*)"$`, func(reason string) error {
		ms, err := w.lastAIModels()
		if err != nil {
			return err
		}
		if len(ms.Models) != 0 || ms.Reason != reason {
			return fmt.Errorf("models = %+v", ms)
		}
		return nil
	})
	sc.Step(`^the answer does not mention "([^"]*)"$`, w.theAnswerDoesNotMention)
	sc.Step(`^the keychain holds no AI key for "([^"]*)"$`, st.theKeychainHoldsNoKey)
}
