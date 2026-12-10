//go:build bdd

package bdd_test

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/services/biometric"
)

// bddTouchID stands in for the system prompt: it answers as the scenario
// says and counts the prompts shown.
type bddTouchID struct {
	available bool
	answer    atomic.Value // "pass", "cancel" or "fail"
	prompts   atomic.Int32
}

func (b *bddTouchID) Available(context.Context) bool { return b.available }

func (b *bddTouchID) Verify(context.Context, string) error {
	b.prompts.Add(1)
	switch b.answer.Load() {
	case "cancel":
		return biometric.ErrCanceled
	case "fail":
		return biometric.ErrFailed
	default:
		return nil
	}
}

func (w *world) touchID() *bddTouchID {
	if w.ip.bio == nil {
		w.ip.bio = &bddTouchID{available: true}
	}
	return w.ip.bio
}

func (w *world) touchIDIsNotAvailable() error {
	w.touchID().available = false
	return nil
}

func (w *world) thePersonAnswersThePrompt(answer string) error {
	w.touchID().answer.Store(answer)
	return nil
}

func (w *world) thePromptWasShown(n int) error {
	if got := int(w.touchID().prompts.Load()); got != n {
		return fmt.Errorf("the Touch ID prompt was shown %d times, want %d", got, n)
	}
	return nil
}

func registerIPCBiometric(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^Touch ID is not available on this machine$`, w.touchIDIsNotAvailable)
	sc.Step(`^the person answers the Touch ID prompt with "(pass|cancel|fail)"$`, w.thePersonAnswersThePrompt)
	sc.Step(`^the Touch ID prompt was shown (\d+) times?$`, w.thePromptWasShown)
}
