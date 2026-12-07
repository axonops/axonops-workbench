//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

// recordingLauncher stands in for the system handler: it keeps what the
// opener would have launched and starts nothing.
type recordingLauncher struct {
	mu  sync.Mutex
	got []string
}

func (r *recordingLauncher) Launch(_ context.Context, target string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, target)
	return nil
}

func (r *recordingLauncher) targets() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

func (w *world) theAnswerListsN(n int, what string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	b, _ := json.Marshal(w.ip.value)
	var list []json.RawMessage
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("the answer is not a list: %w", err)
	}
	if len(list) != n {
		return fmt.Errorf("the answer lists %d %s, want %d", len(list), what, n)
	}
	return nil
}

func (w *world) theAnswerHasTheName(field string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	b, _ := json.Marshal(w.ip.value)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if s, _ := m[field].(string); s == "" || strings.ContainsAny(s, `/\`) {
		return fmt.Errorf("the answer's %s is not a bare name", field)
	}
	return nil
}

func (w *world) theFirstListedHas(field, want string) error {
	b, _ := json.Marshal(w.ip.value)
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil || len(list) == 0 {
		return errors.New("the answer is not a list with items")
	}
	want = strings.ReplaceAll(want, `\n`, "\n")
	if fmt.Sprint(list[0][field]) != want {
		return fmt.Errorf("the first item's %s is not %q", field, want)
	}
	return nil
}

func (w *world) theLastCreatedSnippetIsNamedLike(prefix string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	b, _ := json.Marshal(w.ip.value)
	var m struct{ Name string }
	_ = json.Unmarshal(b, &m)
	if !strings.HasPrefix(m.Name, prefix) || !strings.HasSuffix(m.Name, ".cql") {
		return fmt.Errorf("the snippet is not named %s...cql", prefix)
	}
	return nil
}

func (w *world) theReplyCarriesAPreviewName() error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	if len(w.ip.replies) != 1 {
		return fmt.Errorf("%d replies, want 1", len(w.ip.replies))
	}
	m, _ := w.ip.replies[0].Payload.(map[string]any)
	name, _ := m["itemTempFile"].(string)
	if !strings.HasPrefix(name, "preview_item_") || strings.ContainsAny(name, `/\`) {
		return errors.New("the reply does not carry a bare preview name")
	}
	return nil
}

func (w *world) theMainWindowOpensTheWrittenPreview(window string) error {
	if len(w.ip.replies) != 1 {
		return errors.New("no preview was written")
	}
	m, _ := w.ip.replies[0].Payload.(map[string]any)
	name, _ := m["itemTempFile"].(string)
	return w.ipcCall(window, "invokes", "shell:open", fmt.Sprintf(`{"preview":%q}`, name), false)
}

func (w *world) theOpenerLaunched(n int) error {
	if got := len(w.ip.launch.targets()); got != n {
		return fmt.Errorf("the opener launched %d targets, want %d", got, n)
	}
	return nil
}

func (w *world) theOpenerLaunchedTheLink(link string) error {
	t := w.ip.launch.targets()
	if len(t) == 0 || t[len(t)-1] != link {
		return errors.New("the opener did not launch that link")
	}
	return nil
}

func (w *world) theOpenerLaunchedAFileInTheTempFolder() error {
	t := w.ip.launch.targets()
	if len(t) != 1 || !strings.HasPrefix(t[0], w.dir) || !strings.Contains(t[0], "preview_item_") {
		return errors.New("the opener did not launch a preview file of the temp folder")
	}
	return nil
}

func (w *world) theMainWindowSavesAPlainConnection(name, id string) error {
	payload := fmt.Sprintf(`{"workspaceId":"workspace-abc1234567","connection":{"name":%q,"cqlshrc":"","info":{"id":%q,"datacenter":"dc1"}}}`, name, id)
	if err := w.ipcCall("main", "invokes", "connections:save", payload, false); err != nil {
		return err
	}
	return w.theCallSucceeds()
}

func (w *world) theMainWindowDeletesTheCreatedSnippet(where string) error {
	b, _ := json.Marshal(w.ip.value)
	var m struct{ Name string }
	if err := json.Unmarshal(b, &m); err != nil || m.Name == "" {
		return errors.New("no snippet was created")
	}
	return w.ipcCall("main", "invokes", "snippets:delete", fmt.Sprintf(`{"where":%q,"name":%q}`, where, m.Name), false)
}

func registerIPCUserFiles(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the main window saves the connection "([^"]*)" with the id "([^"]*)" and no files$`, w.theMainWindowSavesAPlainConnection)
	sc.Step(`^the main window deletes the snippet just created in "([^"]*)"$`, w.theMainWindowDeletesTheCreatedSnippet)
	sc.Step(`^the answer lists (\d+) (snippets?|snapshots?)$`, w.theAnswerListsN)
	sc.Step(`^the answer has a bare "([^"]*)"$`, w.theAnswerHasTheName)
	sc.Step(`^the first listed item has "([^"]*)" equal to "(.*)"$`, w.theFirstListedHas)
	sc.Step(`^the created snippet is named like "([^"]*)"$`, w.theLastCreatedSnippetIsNamedLike)
	sc.Step(`^the reply carries a preview name$`, w.theReplyCarriesAPreviewName)
	sc.Step(`^the (main|intro) window opens the written preview$`, w.theMainWindowOpensTheWrittenPreview)
	sc.Step(`^the opener has launched (\d+) targets?$`, w.theOpenerLaunched)
	sc.Step(`^the opener launched the link "([^"]*)"$`, w.theOpenerLaunchedTheLink)
	sc.Step(`^the opener launched a file in the temp folder$`, w.theOpenerLaunchedAFileInTheTempFolder)
	sc.Step(`^the opener launched the folder "([^"]*)" of the workspaces root$`, w.theOpenerLaunchedTheFolderOfTheWorkspacesRoot)
}
