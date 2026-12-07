package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/aisettings"
)

type fakeAISettings struct {
	settings aisettings.Settings
	err      error
	saves    []aisettings.Update
	keys     [][2]string
	deletes  []string
}

func (f *fakeAISettings) Test(context.Context) (aisettings.Check, error) {
	return aisettings.Check{Reason: aisettings.ReasonAuth, Status: 400, Message: "API key not valid"}, f.err
}

func (f *fakeAISettings) Models(_ context.Context, r aisettings.ModelsRequest) (aisettings.Models, error) {
	return aisettings.Models{Models: []string{r.Provider + "-model"}, Reason: aisettings.ReasonOK}, f.err
}

func (f *fakeAISettings) Get(context.Context) (aisettings.Settings, error) { return f.settings, f.err }

func (f *fakeAISettings) Save(_ context.Context, u aisettings.Update) (aisettings.Settings, error) {
	f.saves = append(f.saves, u)
	return f.settings, f.err
}

func (f *fakeAISettings) SetKey(_ context.Context, provider, key string) error {
	f.keys = append(f.keys, [2]string{provider, key})
	return f.err
}

func (f *fakeAISettings) DeleteKey(_ context.Context, provider string) error {
	f.deletes = append(f.deletes, provider)
	return f.err
}

var aiSettingsCalls = []struct{ channel, body string }{
	{AISettingsGet, ``},
	{AISettingsSave, `{"provider":"openai","providers":[{"id":"openai","model":"gpt-4o","url":""}]}`},
	{AISettingsKeySet, `{"provider":"openai","key":"sk-test-1"}`},
	{AISettingsKeyDelete, `{"provider":"openai"}`},
	{AISettingsTest, ``},
	{AISettingsModels, `{"provider":"openai"}`},
}

func TestAISettings_PayloadsReachTheService(t *testing.T) {
	f := &fakeAISettings{settings: aisettings.Settings{Provider: "openai"}}
	svc := serviceOf(t, WindowMain, aiSettingsEntries(f))
	for _, c := range aiSettingsCalls {
		if _, err := svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body)); err != nil {
			t.Fatalf("%s: %v", c.channel, err)
		}
	}
	want := aisettings.Update{Provider: "openai", Providers: []aisettings.ProviderUpdate{{ID: "openai", Model: "gpt-4o"}}}
	if len(f.saves) != 1 || !reflect.DeepEqual(f.saves[0], want) {
		t.Fatalf("saves = %+v", f.saves)
	}
	if len(f.keys) != 1 || f.keys[0] != [2]string{"openai", "sk-test-1"} {
		t.Fatalf("keys = %v", f.keys)
	}
	if len(f.deletes) != 1 || f.deletes[0] != "openai" {
		t.Fatalf("deletes = %v", f.deletes)
	}
}

func TestAISettings_KeySetAnswersNothing(t *testing.T) {
	svc := serviceOf(t, WindowMain, aiSettingsEntries(&fakeAISettings{}))
	v, err := svc.Invoke(context.Background(), AISettingsKeySet, json.RawMessage(`{"provider":"openai","key":"sk-test-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(v); strings.Contains(string(b), "sk-test-1") {
		t.Fatalf("the answer repeats the key: %s", b)
	}
}

func TestAISettings_RefusedInputIsABadPayloadWithoutTheValue(t *testing.T) {
	f := &fakeAISettings{err: aisettings.ErrInvalidInput}
	svc := serviceOf(t, WindowMain, aiSettingsEntries(f))
	for _, c := range aiSettingsCalls[1:] {
		_, err := svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body))
		if !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v, want ErrBadPayload", c.channel, err)
		}
		if err != nil && strings.Contains(err.Error(), "sk-test-1") {
			t.Errorf("%s: the error repeats the key", c.channel)
		}
	}
}

func TestAISettings_OnlyTheMainWindow(t *testing.T) {
	for _, w := range []string{WindowIntro, "", "other"} {
		f := &fakeAISettings{}
		svc := serviceOf(t, w, aiSettingsEntries(f))
		for _, c := range aiSettingsCalls {
			if _, err := svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body)); !errors.Is(err, ErrForbiddenWindow) {
				t.Errorf("window %q %s: %v", w, c.channel, err)
			}
		}
		if len(f.saves)+len(f.keys)+len(f.deletes) != 0 {
			t.Errorf("window %q reached the service", w)
		}
	}
}

func TestAISettings_WithoutAServiceTheChannelsFail(t *testing.T) {
	svc := serviceOf(t, WindowMain, aiSettingsEntries(nil))
	for _, c := range aiSettingsCalls {
		if _, err := svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body)); !errors.Is(err, errAISettingsUnavailable) {
			t.Errorf("%s: %v", c.channel, err)
		}
	}
	if es := aiSettingsGroup(&Deps{}); len(es) != len(aiSettingsCalls) {
		t.Fatalf("%d entries with no service, want %d", len(es), len(aiSettingsCalls))
	}
}

func TestAISettings_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range aiSettingsEntries(nil) {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"aisettings": reflect.TypeFor[*aisettings.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
}

func TestAISettings_TestAnswersTheCheck(t *testing.T) {
	svc := serviceOf(t, WindowMain, aiSettingsEntries(&fakeAISettings{}))
	v, err := svc.Invoke(context.Background(), AISettingsTest, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if want := `{"ok":false,"reason":"auth","status":400,"message":"API key not valid"}`; string(b) != want {
		t.Fatalf("answer = %s, want %s", b, want)
	}
}
