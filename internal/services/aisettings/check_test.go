package aisettings

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

// fakeProber stands for cqlai's pkg/ai: it answers what the test set and
// remembers what it was asked with.
type fakeProber struct {
	failure *Failure
	models  []string
	asked   []Active
}

func (p *fakeProber) Check(_ context.Context, a Active) *Failure {
	p.asked = append(p.asked, a)
	return p.failure
}

func (p *fakeProber) Models(_ context.Context, a Active) ([]string, *Failure) {
	p.asked = append(p.asked, a)
	return p.models, p.failure
}

func proberManager(t *testing.T, p *fakeProber, providerID, url, key string) (*Manager, *memConfig) {
	t.Helper()
	cfg, keys := newMemConfig(), keychaintest.New()
	m := NewManager(cfg, keys, WithProber(p))
	cfg.vals["ai.provider"] = providerID
	cfg.vals["ai."+providerID+"URL"] = url
	if key != "" {
		if err := m.SetKey(context.Background(), providerID, key); err != nil {
			t.Fatal(err)
		}
	}
	return m, cfg
}

func TestCheck_ProviderAnswers(t *testing.T) {
	p := &fakeProber{}
	m, _ := proberManager(t, p, "openai", "", "sk-test-key-1")
	c, err := m.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !c.OK || c.Reason != ReasonOK || c.Model != "gpt-4-turbo-preview" {
		t.Fatalf("check = %+v", c)
	}
	if len(p.asked) != 1 || p.asked[0].APIKey != "sk-test-key-1" || p.asked[0].URL != "https://api.openai.com/v1" {
		t.Fatalf("asked = %+v", p.asked)
	}
}

func TestCheck_FailureIsTheProbersAnswer(t *testing.T) {
	p := &fakeProber{failure: &Failure{Reason: ReasonAuth, Status: 400, Message: "API key not valid"}}
	m, _ := proberManager(t, p, "gemini", "", "AIza-test-1")
	c, err := m.Check(context.Background())
	if err != nil || c.OK || c.Reason != ReasonAuth || c.Status != 400 || c.Message != "API key not valid" {
		t.Fatalf("check = %+v, %v", c, err)
	}
}

func TestCheck_NothingChosenAsksNothing(t *testing.T) {
	p := &fakeProber{}
	m, _ := proberManager(t, p, "openai", "", "")
	c, err := m.Check(context.Background())
	if err != nil || c.Reason != ReasonNotConfigured || len(p.asked) != 0 {
		t.Fatalf("check = %+v, %v, asked %d", c, err, len(p.asked))
	}
}

func TestCheck_WithoutAProberIsUnavailable(t *testing.T) {
	m, cfg, _ := newTestManager()
	cfg.vals["ai.provider"] = "ollama"
	c, err := m.Check(context.Background())
	if err != nil || c.OK || c.Reason != ReasonUnavailable {
		t.Fatalf("check = %+v, %v", c, err)
	}
}

func TestModels_ListedWithTheStoredKeyAndSorted(t *testing.T) {
	p := &fakeProber{models: []string{"gemini-2.5-pro", "gemini-2.5-flash", "gemini-2.5-flash", "bad id with spaces"}}
	m, _ := proberManager(t, p, "gemini", "", "AIza-test-1")
	got, err := m.Models(context.Background(), ModelsRequest{Provider: "gemini"})
	if err != nil || got.Reason != ReasonOK || strings.Join(got.Models, ",") != "gemini-2.5-flash,gemini-2.5-pro" {
		t.Fatalf("models = %+v, %v", got, err)
	}
	if p.asked[0].APIKey != "AIza-test-1" || p.asked[0].URL != "https://generativelanguage.googleapis.com/v1beta/openai" {
		t.Fatalf("asked = %+v", p.asked)
	}
}

func TestModels_OpenAIListsOnlyChatModels(t *testing.T) {
	p := &fakeProber{models: []string{"gpt-4o", "text-embedding-3-small", "tts-1", "whisper-1", "gpt-4o-mini"}}
	m, _ := proberManager(t, p, "openai", "", "sk-test-key-1")
	got, _ := m.Models(context.Background(), ModelsRequest{Provider: "openai"})
	if strings.Join(got.Models, ",") != "gpt-4o,gpt-4o-mini" {
		t.Fatalf("models = %+v", got)
	}
}

func TestModels_TypedURLIsUsedBeforeItIsSaved(t *testing.T) {
	p := &fakeProber{models: []string{"llama3:8b"}}
	m, _ := proberManager(t, p, "ollama", "http://saved:11434/v1", "")
	if _, err := m.Models(context.Background(), ModelsRequest{Provider: "ollama", URL: " http://typed:11434/v1 "}); err != nil {
		t.Fatal(err)
	}
	if p.asked[0].URL != "http://typed:11434/v1" {
		t.Fatalf("asked = %+v", p.asked)
	}
}

func TestModels_FailuresLeaveTypingWithTheReason(t *testing.T) {
	p := &fakeProber{failure: &Failure{Reason: ReasonAuth, Message: "API key not valid"}}
	m, _ := proberManager(t, p, "gemini", "", "AIza-test-1")
	got, err := m.Models(context.Background(), ModelsRequest{Provider: "gemini"})
	if err != nil || len(got.Models) != 0 || got.Reason != ReasonAuth || got.Message != "API key not valid" {
		t.Fatalf("models = %+v, %v", got, err)
	}

	p2 := &fakeProber{}
	m2, _ := proberManager(t, p2, "openai", "", "")
	if got, _ := m2.Models(context.Background(), ModelsRequest{Provider: "openai"}); got.Reason != ReasonNotConfigured || len(p2.asked) != 0 {
		t.Fatalf("without a key = %+v", got)
	}
	for _, r := range []ModelsRequest{{Provider: "skynet"}, {Provider: "openai", URL: "ftp://x"}} {
		if _, err := m2.Models(context.Background(), r); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

func TestUnavailable_TheCauseIsLoggedNotReturned(t *testing.T) {
	cfg, keys := newMemConfig(), keychaintest.New()
	var logged []string
	m := NewManager(cfg, keys, WithLog(func(_ context.Context, msg string) { logged = append(logged, msg) }))
	cfg.err = errors.New("rename app-config.cfg: file exists")
	_, err := m.Get(context.Background())
	if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "rename") {
		t.Fatalf("err = %v", err)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "rename app-config.cfg") {
		t.Fatalf("logged = %v", logged)
	}
}
