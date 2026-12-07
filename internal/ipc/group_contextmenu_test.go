package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

type menuRig struct {
	h   *fakeHost
	svc *Service
	now time.Time
}

func newMenuRig(t *testing.T, window string) *menuRig {
	t.Helper()
	r := &menuRig{h: &fakeHost{}, now: time.Unix(1700000000, 0)}
	r.svc = serviceOf(t, window, contextMenuEntries(r.h, func() time.Time { return r.now }))
	return r
}

func (r *menuRig) show(payload string) error {
	_, err := r.svc.Send(context.Background(), ShowContextMenu, json.RawMessage(payload))
	return err
}

const dropTableMenu = `{"items":[{"label":"Drop table","event":"drop-table","payload":{"btnID":"_b1","keyspaceName":"shop","tabID":"_t1","tableName":"orders","textareaID":"_x1"}}],"x":120,"y":80}`

func TestContextMenu_ShowsTheMenuAndAClickPushesTheEventToTheCaller(t *testing.T) {
	r := newMenuRig(t, WindowMain)
	if err := r.show(dropTableMenu); err != nil {
		t.Fatal(err)
	}
	if len(r.h.menus) != 1 {
		t.Fatalf("%d menus shown", len(r.h.menus))
	}
	m := r.h.menus[0]
	if m.window != WindowMain || m.x != 120 || m.y != 80 || len(m.items) != 1 || m.items[0].Label != "Drop table" {
		t.Fatalf("menu = %+v", m)
	}
	if len(r.h.pushed) != 0 {
		t.Fatal("the event was pushed before a click")
	}
	m.onSelect(m.items[0])
	if len(r.h.pushed) != 1 || r.h.pushTo[0] != WindowMain || r.h.pushed[0].Channel != "drop-table" {
		t.Fatalf("pushed %+v to %v", r.h.pushed, r.h.pushTo)
	}
	want := map[string]any{"btnID": "_b1", "keyspaceName": "shop", "tabID": "_t1", "tableName": "orders", "textareaID": "_x1"}
	if !reflect.DeepEqual(r.h.pushed[0].Payload, want) {
		t.Fatalf("payload = %v", r.h.pushed[0].Payload)
	}
}

func TestContextMenu_SubmenusSeparatorsHeadingsAndFlags(t *testing.T) {
	r := newMenuRig(t, WindowMain)
	err := r.show(`{"items":[
	  {"label":"Get CQL description","enabled":true,"submenu":[
	     {"label":"Display","event":"cql-desc:get","payload":{"connectionID":"c1","scope":"{\"keyspace\":\"shop\"}","tabID":"_t","nodeID":"n1"}},
	     {"label":"Save","event":"cql-desc:get","payload":{"connectionID":"c1","scope":"{}","tabID":"_t","nodeID":"n1","saveAsFile":true}}]},
	  {"type":"separator"},
	  {"label":"features","enabled":false},
	  {"label":"hidden","event":"workarea:close","payload":{"btnID":"b"},"visible":false},
	  {"label":"Off","event":"workarea:close","payload":{"btnID":"b"},"enabled":false}],"x":1,"y":2}`)
	if err != nil {
		t.Fatal(err)
	}
	items := r.h.menus[0].items
	if len(items) != 4 {
		t.Fatalf("%d items, want 4 (the hidden one is dropped): %+v", len(items), items)
	}
	if len(items[0].Submenu) != 2 || items[0].Event != "" {
		t.Fatalf("submenu = %+v", items[0])
	}
	if items[0].Submenu[1].Payload["saveAsFile"] != true {
		t.Fatalf("saveAsFile = %v", items[0].Submenu[1].Payload["saveAsFile"])
	}
	if !items[1].Separator || !items[2].Disabled || items[2].Event != "" || !items[3].Disabled {
		t.Fatalf("items = %+v", items[1:])
	}
}

func TestContextMenu_OnlyTheMainWindowMayAsk(t *testing.T) {
	for _, w := range []string{WindowIntro, "", "other"} {
		r := newMenuRig(t, w)
		if err := r.show(dropTableMenu); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("window %q: %v", w, err)
		}
		if len(r.h.menus) != 0 {
			t.Errorf("window %q: a menu was shown", w)
		}
	}
}

func TestContextMenu_RefusedMenus(t *testing.T) {
	ok := `{"label":"x","event":"workarea:close","payload":{"btnID":"b"}}`
	tests := []struct {
		name    string
		payload string
		want    error
	}{
		{"event not on the allowlist", `{"items":[{"label":"x","event":"quit-everything","payload":{}}],"x":1,"y":1}`, ErrMenuEvent},
		{"a channel is not an event", `{"items":[{"label":"x","event":"pty:create","payload":{}}],"x":1,"y":1}`, ErrMenuEvent},
		{"payload key the event does not take", `{"items":[{"label":"x","event":"workarea:close","payload":{"btnID":"b","extra":"x"}}],"x":1,"y":1}`, ErrMenuEvent},
		{"code in place of an event", `{"items":[{"label":"x","event":"() => process.exit()"}],"x":1,"y":1}`, ErrMenuEvent},
		{"click string field", `{"items":[{"label":"x","click":"() => 1"}],"x":1,"y":1}`, ErrBadPayload},
		{"number for a text key", `{"items":[{"label":"x","event":"workarea:close","payload":{"btnID":5}}],"x":1,"y":1}`, ErrMenuInvalid},
		{"text for a boolean key", `{"items":[{"label":"x","event":"cql-desc:get","payload":{"saveAsFile":"true"}}],"x":1,"y":1}`, ErrMenuInvalid},
		{"no label", `{"items":[{"event":"workarea:close","payload":{"btnID":"b"}}],"x":1,"y":1}`, ErrMenuInvalid},
		{"control character in the label", `{"items":[{"label":"a\nb"}],"x":1,"y":1}`, ErrMenuInvalid},
		{"label too long", `{"items":[{"label":"` + strings.Repeat("a", 257) + `"}],"x":1,"y":1}`, ErrMenuInvalid},
		{"unknown item type", `{"items":[{"label":"x","type":"checkbox"}],"x":1,"y":1}`, ErrMenuInvalid},
		{"separator with a label", `{"items":[{"type":"separator","label":"x"}],"x":1,"y":1}`, ErrMenuInvalid},
		{"submenu with an event", `{"items":[{"label":"x","event":"workarea:close","submenu":[` + ok + `]}],"x":1,"y":1}`, ErrMenuInvalid},
		{"payload without an event", `{"items":[{"label":"x","payload":{"btnID":"b"}}],"x":1,"y":1}`, ErrMenuInvalid},
		{"no items", `{"items":[],"x":1,"y":1}`, ErrMenuInvalid},
		{"only hidden items", `{"items":[{"label":"x","visible":false}],"x":1,"y":1}`, ErrMenuInvalid},
		{"negative position", `{"items":[` + ok + `],"x":-1,"y":1}`, ErrMenuInvalid},
		{"position out of range", `{"items":[` + ok + `],"x":1,"y":99999999}`, ErrMenuInvalid},
		{"unknown field", `{"items":[` + ok + `],"x":1,"y":1,"icon":"x"}`, ErrBadPayload},
		{"not an object", `[1]`, ErrBadPayload},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newMenuRig(t, WindowMain)
			err := r.show(tt.payload)
			if !errors.Is(err, tt.want) || !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if len(r.h.menus) != 0 {
				t.Fatal("a refused menu was shown")
			}
			if err != nil && strings.Contains(err.Error(), "process.exit") {
				t.Fatalf("the refusal repeats the payload: %v", err)
			}
		})
	}
}

func TestContextMenu_TheUDTCountIsAWholeNumber(t *testing.T) {
	r := newMenuRig(t, WindowMain)
	if err := r.show(`{"items":[{"label":"x","event":"create-udt","payload":{"keyspaceName":"shop","numOfUDTs":3}}],"x":1,"y":1}`); err != nil {
		t.Fatal(err)
	}
	if got := r.h.menus[0].items[0].Payload["numOfUDTs"]; got != 3 {
		t.Fatalf("numOfUDTs = %v (%T)", got, got)
	}
	for _, bad := range []string{`"3"`, `-1`, `1.5`, `99999999`, `true`} {
		if err := r.show(`{"items":[{"label":"x","event":"create-udt","payload":{"numOfUDTs":` + bad + `}}],"x":1,"y":1}`); !errors.Is(err, ErrMenuInvalid) {
			t.Errorf("numOfUDTs %s: %v", bad, err)
		}
	}
}

func TestContextMenu_Caps(t *testing.T) {
	item := `{"label":"x"}`
	r := newMenuRig(t, WindowMain)
	if err := r.show(`{"items":[` + strings.TrimSuffix(strings.Repeat(item+",", 65), ",") + `],"x":1,"y":1}`); !errors.Is(err, ErrMenuTooLarge) {
		t.Errorf("65 items: %v", err)
	}
	// Four levels below the top is one too many.
	deep := `{"label":"x"}`
	for i := 0; i < 5; i++ {
		deep = `{"label":"x","submenu":[` + deep + `]}`
	}
	if err := r.show(`{"items":[` + deep + `],"x":1,"y":1}`); !errors.Is(err, ErrMenuTooLarge) {
		t.Errorf("deep submenu: %v", err)
	}
	// Many small submenus reach the total cap although no level is over its own.
	var groups []string
	for i := 0; i < 5; i++ {
		groups = append(groups, `{"label":"g","submenu":[`+strings.TrimSuffix(strings.Repeat(item+",", 60), ",")+`]}`)
	}
	if err := r.show(`{"items":[` + strings.Join(groups, ",") + `],"x":1,"y":1}`); !errors.Is(err, ErrMenuTooLarge) {
		t.Errorf("total items: %v", err)
	}
	big := strings.Repeat("a", 2<<20+1)
	if err := r.show(`{"items":[{"label":"x","event":"create-table","payload":{"tables":"` + big + `"}}],"x":1,"y":1}`); !errors.Is(err, ErrMenuTooLarge) {
		t.Errorf("one value over its cap: %v", err)
	}
	var sum []string
	for i := 0; i < 3; i++ {
		sum = append(sum, fmt.Sprintf(`"%s":"%s"`, []string{"tables", "udts", "keyspaceName"}[i], strings.Repeat("a", 1500000)))
	}
	if err := r.show(`{"items":[{"label":"x","event":"create-table","payload":{` + strings.Join(sum, ",") + `}}],"x":1,"y":1}`); !errors.Is(err, ErrMenuTooLarge) {
		t.Errorf("payload over its cap: %v", err)
	}
	// The request as a whole is capped by the channel.
	if _, err := r.svc.Send(context.Background(), ShowContextMenu, json.RawMessage(`{"items":[{"label":"`+strings.Repeat("a", ContextMenuMaxPayload)+`"}]}`)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("request over the channel cap: %v", err)
	}
	if len(r.h.menus) != 0 {
		t.Fatal("a refused menu was shown")
	}
	// A realistic large payload is accepted.
	if err := r.show(`{"items":[{"label":"x","event":"create-table","payload":{"tables":"` + strings.Repeat("a", 1<<20) + `"}}],"x":1,"y":1}`); err != nil {
		t.Errorf("1 MiB of tree JSON: %v", err)
	}
}

func TestContextMenu_ARequestInsideHalfASecondIsDropped(t *testing.T) {
	r := newMenuRig(t, WindowMain)
	for i, step := range []time.Duration{0, 400 * time.Millisecond, 600 * time.Millisecond} {
		r.now = r.now.Add(step)
		if err := r.show(dropTableMenu); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	// The first is shown, the second (400 ms later) dropped without an error,
	// the third is 600 ms after the second but 1 s after the shown one.
	if len(r.h.menus) != 2 {
		t.Fatalf("%d menus shown, want 2", len(r.h.menus))
	}
}

func TestContextMenu_ShellFailureHasFixedText(t *testing.T) {
	r := newMenuRig(t, WindowMain)
	r.h.menuErr = errors.New("gtk: secret-detail")
	err := r.show(dropTableMenu)
	if err == nil || strings.Contains(err.Error(), "secret-detail") {
		t.Fatalf("err = %v", err)
	}
}

func TestContextMenu_ClickOfALabelWithoutEventPushesNothing(t *testing.T) {
	r := newMenuRig(t, WindowMain)
	if err := r.show(`{"items":[{"label":"features"}],"x":1,"y":1}`); err != nil {
		t.Fatal(err)
	}
	m := r.h.menus[0]
	m.onSelect(m.items[0])
	if len(r.h.pushed) != 0 {
		t.Fatal("a heading pushed an event")
	}
}

// Every event the renderer's menus push must be on the allowlist and answered
// by the channel, so the coverage test checks the listeners against it.
func TestContextMenu_RepliesAreTheAllowlist(t *testing.T) {
	for _, e := range contextMenuEntries(&fakeHost{}, time.Now) {
		s := e.Spec()
		if len(s.Replies) != len(menuEvents) {
			t.Fatalf("%d replies for %d events", len(s.Replies), len(menuEvents))
		}
		for _, rp := range s.Replies {
			if _, ok := menuEvents[rp]; !ok {
				t.Errorf("reply %q is not on the allowlist", rp)
			}
		}
	}
}
