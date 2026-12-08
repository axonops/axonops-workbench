//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/machineid"
)

// menuHost records the menus the shell is asked to show and the events pushed
// to windows. A pick is made by calling the callback the handler gave.
type menuHost struct {
	quietHost
	mu       sync.Mutex
	menus    []shownMenuCall
	pushes   []pushedEvent
	lastPick func(ipc.MenuItem)
}

type shownMenuCall struct {
	window string
	items  []ipc.MenuItem
	x, y   int
}

type pushedEvent struct {
	window, channel string
	payload         any
}

func (h *menuHost) Push(window, channel string, payload any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pushes = append(h.pushes, pushedEvent{window, channel, payload})
	return nil
}

func (h *menuHost) ShowContextMenu(window string, items []ipc.MenuItem, x, y int, onSelect func(ipc.MenuItem)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.menus = append(h.menus, shownMenuCall{window, items, x, y})
	h.lastPick = onSelect
	return nil
}

// ---- context menu ----

func (w *world) theIPCLayerWithAContextMenuHost() error {
	h := &menuHost{}
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: h})
	if err != nil {
		return err
	}
	s := &w.ip
	s.menuHost = h
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func countMenu(items []ipc.MenuItem) int { return len(items) }

func (w *world) theHostShowsAMenu(window string, x, y, n int) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	h := w.ip.menuHost
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.menus) != 1 {
		return fmt.Errorf("the host was asked for %d menus, want 1", len(h.menus))
	}
	m := h.menus[0]
	if m.window != window || m.x != x || m.y != y || countMenu(m.items) != n {
		return fmt.Errorf("menu in %q at %d,%d with %d items, want %q at %d,%d with %d", m.window, m.x, m.y, countMenu(m.items), window, x, y, n)
	}
	return nil
}

func (w *world) theHostShowsNoMenu() error {
	h := w.ip.menuHost
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.menus) != 0 {
		return fmt.Errorf("the host was asked for %d menus, want none", len(h.menus))
	}
	return nil
}

func (w *world) nothingIsPushed() error {
	h := w.ip.menuHost
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pushes) != 0 {
		return fmt.Errorf("%d events were pushed, want none", len(h.pushes))
	}
	return nil
}

func findItem(items []ipc.MenuItem, label string) (ipc.MenuItem, bool) {
	for _, it := range items {
		if it.Label == label {
			return it, true
		}
		if sub, ok := findItem(it.Submenu, label); ok {
			return sub, true
		}
	}
	return ipc.MenuItem{}, false
}

func (w *world) theMenuHasEditingItems(roles string) error {
	h := w.ip.menuHost
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.menus) == 0 {
		return errors.New("no menu is shown")
	}
	var got []string
	for _, it := range h.menus[len(h.menus)-1].items {
		got = append(got, it.Role)
	}
	if strings.Join(got, ",") != roles {
		return fmt.Errorf("editing items %v, want %s", got, roles)
	}
	return nil
}

func (w *world) thePersonPicks(label string) error {
	h := w.ip.menuHost
	h.mu.Lock()
	if len(h.menus) == 0 {
		h.mu.Unlock()
		return errors.New("no menu is shown")
	}
	it, ok := findItem(h.menus[len(h.menus)-1].items, label)
	pick := h.lastPick
	h.mu.Unlock()
	if !ok {
		return fmt.Errorf("the menu has no item %q", label)
	}
	pick(it)
	return nil
}

func (w *world) theWindowIsPushed(window, channel, key, want string) error {
	var wantValue any
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		return fmt.Errorf("the expected value %s is not JSON", want)
	}
	h := w.ip.menuHost
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.pushes {
		if p.window != window || p.channel != channel {
			continue
		}
		m, _ := p.payload.(map[string]any)
		if got, ok := m[key]; ok && reflect.DeepEqual(got, wantValue) {
			return nil
		}
	}
	return fmt.Errorf("no push of %q to %q with %q equal to %s; pushes: %+v", channel, window, key, want, h.pushes)
}

// ---- machine id ----

const bddRawMachineID = "BDD-RAW-MACHINE-ID-0001"

func (w *world) theMachineHasNoID() error {
	w.ip.noMachineID = true
	return nil
}

func (w *world) machineIDService() *machineid.Service {
	if w.ip.noMachineID {
		return machineid.NewServiceFrom(func() (string, error) { return "", errors.New("no id") })
	}
	return machineid.NewServiceFrom(func() (string, error) { return bddRawMachineID, nil })
}

func (w *world) theReturnedTextIsHex32() error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	s, ok := w.ip.value.(string)
	if !ok || utf8.RuneCountInString(s) != 32 || strings.Trim(s, "0123456789abcdef") != "" {
		return fmt.Errorf("the returned value %#v is not 32 lower-case hex characters", w.ip.value)
	}
	return nil
}

func (w *world) theReturnedTextDoesNotContain(text string) error {
	s, _ := w.ip.value.(string)
	if strings.Contains(strings.ToLower(s), strings.ToLower(text)) {
		return fmt.Errorf("the returned text contains %q", text)
	}
	return nil
}

func (w *world) aSecondCallReturnsTheSame(channel string) error {
	first, _ := w.ip.value.(string)
	if err := w.ipcCall(ipc.WindowMain, "invokes", channel, "nothing", false); err != nil {
		return err
	}
	if second, _ := w.ip.value.(string); second != first || first == "" {
		return fmt.Errorf("the second call returned %q, the first %q", second, first)
	}
	return nil
}

func registerIPCMenu(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer with a context menu host$`, w.theIPCLayerWithAContextMenuHost)
	sc.Step(`^the host shows a menu in the "([^"]*)" window at (\d+),(\d+) with (\d+) items?$`, w.theHostShowsAMenu)
	sc.Step(`^the host shows no menu$`, w.theHostShowsNoMenu)
	sc.Step(`^the menu has the editing items "([^"]*)"$`, w.theMenuHasEditingItems)
	sc.Step(`^nothing is pushed to the window$`, w.nothingIsPushed)
	sc.Step(`^the person picks the menu item "([^"]*)"$`, w.thePersonPicks)
	sc.Step(`^the "([^"]*)" window is pushed "([^"]*)" with "([^"]*)" equal to (.+)$`, w.theWindowIsPushed)
	sc.Step(`^the machine has no ID$`, w.theMachineHasNoID)
	sc.Step(`^the returned text is 32 lower-case hex characters$`, w.theReturnedTextIsHex32)
	sc.Step(`^the returned text does not contain "([^"]*)"$`, w.theReturnedTextDoesNotContain)
	sc.Step(`^a second call to "([^"]*)" returns the same text$`, w.aSecondCallReturnsTheSame)
	sc.Step(`^the returned app info describes this build$`, w.theReturnedAppInfoDescribesThisBuild)
}
