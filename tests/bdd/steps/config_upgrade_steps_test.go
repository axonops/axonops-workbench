//go:build bdd

package bdd_test

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"
)

func (w *world) iUpgrade(doc *godog.DocString) error {
	n, err := w.store().Upgrade(context.Background(), []byte(doc.Content+"\n"))
	w.upgraded = n
	return w.record(err)
}

func (w *world) theUpgradeAdded(want int) error {
	if w.upgraded != want {
		return fmt.Errorf("the upgrade added %d settings, want %d", w.upgraded, want)
	}
	return nil
}

func (w *world) theConfigFileReads(doc *godog.DocString) error {
	got, err := os.ReadFile(w.cfgPath)
	if err != nil {
		return err
	}
	if want := doc.Content + "\n"; string(got) != want {
		return fmt.Errorf("config file:\n%s\nwant:\n%s", strings.ReplaceAll(string(got), "\n", "$\n"), strings.ReplaceAll(want, "\n", "$\n"))
	}
	return nil
}

func (w *world) theConfigFileStillHasWindowsLineEndings() error {
	got, err := os.ReadFile(w.cfgPath)
	if err != nil {
		return err
	}
	text := string(got)
	if strings.Count(text, "\n") == 0 || strings.Count(text, "\n") != strings.Count(text, "\r\n") {
		return fmt.Errorf("a line ends without a carriage return: %q", text)
	}
	return nil
}

func registerConfigUpgrade(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the workbench upgrades its configuration from these defaults:$`, w.iUpgrade)
	sc.Step(`^the upgrade added (\d+) settings?$`, w.theUpgradeAdded)
	sc.Step(`^the config file reads:$`, w.theConfigFileReads)
	sc.Step(`^the config file still has Windows line endings$`, w.theConfigFileStillHasWindowsLineEndings)
}
