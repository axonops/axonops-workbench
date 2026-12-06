package ipc_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/ipc/chanscan"
)

const inventoryPath = "testdata/channels.json"

func loadInventory(t *testing.T) chanscan.Inventory {
	t.Helper()
	b, err := os.ReadFile(inventoryPath)
	if err != nil {
		t.Fatal(err)
	}
	var inv chanscan.Inventory
	if err := json.Unmarshal(b, &inv); err != nil {
		t.Fatal(err)
	}
	return inv
}

func newRegistry(t *testing.T) *ipc.Registry {
	t.Helper()
	r, err := ipc.NewRegistry(&ipc.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The checked-in inventory is what the coverage test below is pinned to, so
// it must be what the sources say. When it is not, regenerate it with
//
//	go run ./cmd/ipcscan -root .. -out internal/ipc/testdata/channels.json
//
// and classify any new channel in status.go.
func TestInventory_MatchesSources(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "renderer", "js")); err != nil {
		t.Skip("renderer sources not present; inventory not re-derived")
	}
	live, err := chanscan.BuildInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(loadInventory(t))
	want, _ := json.Marshal(live)
	if string(got) != string(want) {
		t.Fatal("testdata/channels.json is out of date with the JavaScript sources; regenerate it (see the comment above this test)")
	}
}

func TestCoverage_EveryChannelIsClassified(t *testing.T) {
	inv := loadInventory(t)
	reg := newRegistry(t)
	var missing []string
	for _, c := range inv.Channels {
		if _, ok := reg.Classify(c.Name); !ok {
			missing = append(missing, c.Name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("channels neither implemented, answered, deferred nor orphaned (add them in status.go or implement them): %v", missing)
	}
}

func TestCoverage_DynamicSitesAreResolved(t *testing.T) {
	inv := loadInventory(t)
	reg := newRegistry(t)
	seen := map[string]bool{}
	for _, s := range inv.Dynamic {
		key := s.File + ":" + itoa(s.Line)
		seen[key] = true
		ch, ok := ipc.DynamicChannels[key]
		if !ok {
			t.Errorf("%s: channel is a variable (%s) and is not in DynamicChannels", key, s.Expr)
			continue
		}
		if _, ok := reg.Classify(ch); !ok {
			t.Errorf("%s resolves to %q, which is not classified", key, ch)
		}
	}
	for key := range ipc.DynamicChannels {
		if !seen[key] {
			t.Errorf("DynamicChannels lists %s, which is no longer a dynamic site", key)
		}
	}
}

func TestCoverage_NoStaleEntries(t *testing.T) {
	inv := loadInventory(t)
	reg := newRegistry(t)
	known := map[string]bool{}
	for _, c := range inv.Channels {
		known[c.Name] = true
	}
	for _, ch := range ipc.DynamicChannels {
		known[ch] = true
	}
	// Handlers whose only page caller was Electron-only code, removed with it.
	// They stay, with their tests, until the Go tree is cleaned up.
	unsent := map[string]bool{"ssh-tunnel:terminate": true}
	for _, s := range reg.Specs() {
		if d, _ := reg.Classify(s.Channel); !known[s.Channel] && d.State != ipc.Internal && !unsent[s.Channel] {
			t.Errorf("registered channel %q is not used anywhere in the sources", s.Channel)
		}
		for _, r := range s.Replies {
			if !known[r] && !unsent[s.Channel] {
				t.Errorf("%s: reply %q is not used anywhere in the sources", s.Channel, r)
			}
		}
	}
	for _, ch := range ipc.ListedChannels() {
		if !known[ch] {
			t.Errorf("status.go lists %q, which is not used anywhere in the sources", ch)
		}
		if d, _ := reg.Classify(ch); d.State == ipc.Implemented || d.State == ipc.Answer {
			t.Errorf("%q is implemented but still listed as deferred or orphan", ch)
		}
	}
}

// Every payload in the sources is one value after the channel, which is why
// the shim passes a single payload.
func TestInventory_PayloadsAreSingleValues(t *testing.T) {
	if got := loadInventory(t).MaxSendArgs; got != 1 {
		t.Fatalf("a send or invoke passes %d values after the channel; the shim passes one", got)
	}
}

// The shim has to provide every method the renderer calls on IPCRenderer.
func TestInventory_RendererVerbs(t *testing.T) {
	var got []string
	for v := range loadInventory(t).Verbs {
		if v != "push" { // push is the main process, from menu click strings
			got = append(got, v)
		}
	}
	sort.Strings(got)
	want := []string{"invoke", "on", "removeAllListeners", "send"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("renderer verbs are %v, the shim was written for %v", got, want)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
