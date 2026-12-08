//go:build bdd

package bdd_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// stagedState is what a staged-file scenario remembers: where the picked files
// are (outside the workbench folder) and the reference of the last staged one.
type stagedState struct {
	dir   string
	token string
	ref   string
}

func (w *world) pickedFilesFolder() (string, error) {
	if w.sf.dir != "" {
		return w.sf.dir, nil
	}
	d, err := os.MkdirTemp("", "picked-*")
	if err != nil {
		return "", err
	}
	w.cleanup = append(w.cleanup, func() { _ = os.RemoveAll(d) })
	w.sf.dir = d
	return d, nil
}

func (w *world) aPickedFileHolding(name, content string) error {
	d, err := w.pickedFilesFolder()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, name), []byte(strings.ReplaceAll(content, `\n`, "\n")), 0o600)
}

func (w *world) aPickedSSHKeyMarked(name, marker string) error {
	return w.aPickedFileHolding(name, "-----BEGIN OPENSSH PRIVATE KEY-----\n"+marker+"\n-----END OPENSSH PRIVATE KEY-----\n")
}

func (w *world) theMainWindowPicksTheFile(name string) error {
	d, err := w.pickedFilesFolder()
	if err != nil {
		return err
	}
	w.cu.pick.next = filepath.Join(d, name)
	if err := w.ipcCall("main", "sends", ipc.DialogCreate, `{"id":"pick1","properties":["openFile"]}`, false); err != nil {
		return err
	}
	for _, r := range w.ip.replies {
		if b, _ := json.Marshal(r.Payload); strings.Contains(string(b), `"token"`) {
			var gs []struct {
				Token string `json:"token"`
			}
			if json.Unmarshal(b, &gs) == nil && len(gs) == 1 {
				w.sf.token = gs[0].Token
				return nil
			}
		}
	}
	return errors.New("the dialog gave no grant")
}

func (w *world) theMainWindowStagesThePickedFileAs(window, kind string) error {
	p, _ := json.Marshal(map[string]string{"grant": w.sf.token, "kind": kind})
	if err := w.ipcCall(window, "invokes", ipc.FilesStage, string(p), false); err != nil {
		return err
	}
	if w.ip.err != nil {
		return nil
	}
	b, _ := json.Marshal(w.ip.value)
	var got struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got.Ref) != 32 {
		return fmt.Errorf("the answer is not a reference: %s", b)
	}
	w.sf.ref = got.Ref
	return nil
}

func (w *world) theStagedAnswerIsOnlyAReference() error {
	b, _ := json.Marshal(w.ip.value)
	if len(b) != len(`{"ref":""}`)+32 {
		return fmt.Errorf("the answer is more than a reference: %s", b)
	}
	return nil
}

func (w *world) theMainWindowSavesWithTheStagedFile(name, id, kind string) error {
	field := map[string]string{"sshKey": "sshKey", "tlsCA": "tlsCA"}[kind]
	extra := ""
	if kind == "sshKey" {
		extra = `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042}`
	}
	payload := fmt.Sprintf(`{"workspaceId":"workspace-abc1234567","connection":{"name":%q,"cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":%q,"datacenter":"dc1"}%s,"files":{%q:%q}}}`,
		name, id, extra, field, w.sf.ref)
	return w.ipcCall("main", "invokes", ipc.ConnectionsSave, payload, false)
}

func (w *world) theMainWindowSavesWithAFakeReference(name, id string) error {
	payload := fmt.Sprintf(`{"workspaceId":"workspace-abc1234567","connection":{"name":%q,"cqlshrc":"","info":{"id":%q,"datacenter":"dc1"},"ssh":{"host":"b.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042},"files":{"sshKey":"0123456789abcdef0123456789abcdef"}}}`, name, id)
	return w.ipcCall("main", "invokes", ipc.ConnectionsSave, payload, false)
}

func (w *world) theRefusalDoesNotHoldThePickedFolder() error {
	if w.ip.err == nil {
		return errors.New("the call was not refused")
	}
	if strings.Contains(w.ip.err.Error(), w.sf.dir) {
		return errors.New("the refusal names the picked folder")
	}
	return nil
}

func (w *world) theAnswerDoesNotHoldThePickedFolder() error {
	b, _ := json.Marshal(w.ip.value)
	if w.sf.dir == "" || strings.Contains(string(b), w.sf.dir) {
		return errors.New("the answer names the picked folder")
	}
	return nil
}

func registerIPCStaged(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a picked file "([^"]*)" holding an SSH key marked "([^"]*)"$`, w.aPickedSSHKeyMarked)
	sc.Step(`^a picked file "([^"]*)" holding "(.*)"$`, w.aPickedFileHolding)
	sc.Step(`^the main window picks the file "([^"]*)"$`, w.theMainWindowPicksTheFile)
	sc.Step(`^the (main|intro) window stages the picked file as "([^"]*)"$`, w.theMainWindowStagesThePickedFileAs)
	sc.Step(`^the answer is only a reference$`, w.theStagedAnswerIsOnlyAReference)
	sc.Step(`^the main window saves the connection "([^"]*)" with the id "([^"]*)" and the staged "([^"]*)"$`, w.theMainWindowSavesWithTheStagedFile)
	sc.Step(`^the main window saves the connection "([^"]*)" with the id "([^"]*)" and a made-up reference$`, w.theMainWindowSavesWithAFakeReference)
	sc.Step(`^the refusal does not hold the picked folder$`, w.theRefusalDoesNotHoldThePickedFolder)
	sc.Step(`^the answer does not hold the picked folder$`, w.theAnswerDoesNotHoldThePickedFolder)
}
