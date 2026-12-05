package ipc

import (
	"context"
	"errors"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/credits"
)

type fakeCredits struct {
	credits  []credits.Credit
	licenses []credits.License
	err      error
}

func (f *fakeCredits) Credits(context.Context) ([]credits.Credit, error) { return f.credits, f.err }

func (f *fakeCredits) Licenses(context.Context) ([]credits.License, error) { return f.licenses, f.err }

func TestCredits_AnswersTheRowsWithTheColumnNames(t *testing.T) {
	f := &fakeCredits{
		credits:  []credits.Credit{{Name: "n", License: "MIT", Repository: "https://r", Content: "c"}},
		licenses: []credits.License{{Code: "apache", Name: "Apache 2.0", Content: "text"}},
	}
	svc := serviceOf(t, WindowMain, creditsEntries(f))
	if got := asJSON(t, mustInvoke(t, svc, CreditsList, ``)); got != `[{"name":"n","license":"MIT","repository":"https://r","content":"c"}]` {
		t.Fatalf("%s", got)
	}
	if got := asJSON(t, mustInvoke(t, svc, CreditsLicenses, ``)); got != `[{"code":"apache","name":"Apache 2.0","content":"text"}]` {
		t.Fatalf("%s", got)
	}
}

func TestCredits_FailureAnswersAnEmptyListWithoutTheError(t *testing.T) {
	for name, f := range map[string]*fakeCredits{
		"unavailable": {err: credits.ErrUnavailable},
		"internals":   {err: errors.New("open /home/u/data/credits.db: secret")},
		"nil lists":   {},
	} {
		t.Run(name, func(t *testing.T) {
			svc := serviceOf(t, WindowMain, creditsEntries(f))
			for _, ch := range []string{CreditsList, CreditsLicenses} {
				if got := asJSON(t, mustInvoke(t, svc, ch, ``)); got != `[]` {
					t.Fatalf("%s: %s", ch, got)
				}
			}
		})
	}
	svc := serviceOf(t, WindowMain, creditsEntries(nil))
	if got := asJSON(t, mustInvoke(t, svc, CreditsList, ``)); got != `[]` {
		t.Fatalf("no service: %s", got)
	}
}

func TestCredits_CancelledCallReturnsTheContextError(t *testing.T) {
	svc := serviceOf(t, WindowMain, creditsEntries(&fakeCredits{err: context.Canceled}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Invoke(ctx, CreditsList, nil); err == nil {
		t.Fatal("a cancelled call answered")
	}
}

func TestCredits_OnlyTheMainWindowWithNoPayload(t *testing.T) {
	intro := serviceOf(t, WindowIntro, creditsEntries(&fakeCredits{}))
	for _, ch := range []string{CreditsList, CreditsLicenses} {
		if _, err := invoke(t, intro, ch, ``); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s: %v", ch, err)
		}
	}
	main := serviceOf(t, WindowMain, creditsEntries(&fakeCredits{}))
	if _, err := invoke(t, main, CreditsList, `{"x":1}`); !errors.Is(err, ErrBadPayload) {
		t.Errorf("payload: %v", err)
	}
}
