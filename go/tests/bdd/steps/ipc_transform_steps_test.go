//go:build bdd

package bdd_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

func (w *world) theMainWindowSendsTextsOf(channel string, mib int) error {
	big := strings.Repeat("x", mib<<20)
	p, _ := json.Marshal(map[string]string{"requestID": "req1", "oldText": big, "newText": ""})
	return w.ipcCall("main", "sends", channel, string(p), false)
}

func (w *world) theMainWindowReadsThePickedFileAsABlob(limit string) error {
	body := map[string]any{"requestID": "blob1", "grant": w.sf.token}
	if limit != "" {
		var n int
		if _, err := fmt.Sscanf(limit, "%d", &n); err != nil {
			return err
		}
		body["maxBytes"] = n
	}
	p, _ := json.Marshal(body)
	return w.ipcCall("main", "sends", ipc.BlobReadConvert, string(p), false)
}

func (w *world) theReplyIsJSON(channel, want string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	var b any
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		return err
	}
	for _, r := range w.ip.replies {
		if r.Channel != channel {
			continue
		}
		raw, _ := json.Marshal(r.Payload)
		var a any
		_ = json.Unmarshal(raw, &a)
		if !reflect.DeepEqual(a, b) {
			return fmt.Errorf("reply %q is %s, want %s", channel, raw, want)
		}
		return nil
	}
	return fmt.Errorf("no reply on %q; replies are %v", channel, w.ip.replies)
}

func registerIPCTransform(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the main window sends "(detect-differentiation)" with a request carrying texts of (\d+) MiB$`, w.theMainWindowSendsTextsOf)
	sc.Step(`^the main window reads the picked file as a blob(?: limited to (\d+) bytes)?$`, w.theMainWindowReadsThePickedFileAsABlob)
	sc.Step(`^the reply "([^"]*)" is (\{.*\})$`, w.theReplyIsJSON)
}
