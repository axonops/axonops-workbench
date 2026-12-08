package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/scripts"
)

type fakeScripts struct {
	cfg    scripts.Config
	run    scripts.RunResult
	err    error
	adds   [][]string
	window string
	on     bool
}

func (f *fakeScripts) List(context.Context, string, string) (scripts.Config, error) {
	return f.cfg, f.err
}

func (f *fakeScripts) Add(_ context.Context, w, c, phase, grant string) (scripts.Config, error) {
	f.adds = append(f.adds, []string{w, c, phase, grant})
	return f.cfg, f.err
}

func (f *fakeScripts) Remove(context.Context, string, string, string, string) (scripts.Config, error) {
	return f.cfg, f.err
}

func (f *fakeScripts) SetEnabled(_ context.Context, window, _, _ string, on bool) (scripts.Config, error) {
	f.window, f.on = window, on
	return f.cfg, f.err
}

func (f *fakeScripts) Run(context.Context, string, string, string) (scripts.RunResult, error) {
	return f.run, f.err
}

const scriptsConnJSON = `"workspaceID":"w1","connectionID":"c1"`

func TestScripts_ChannelsAnswerWithTheServiceResult(t *testing.T) {
	cfg := scripts.Config{Enabled: true, Pre: []scripts.Item{{ID: "01", Name: "vpn.sh", Status: scripts.StatusOK}}, Post: []scripts.Item{}}
	f := &fakeScripts{cfg: cfg}
	svc := serviceOf(t, WindowMain, scriptsEntries(f))
	ctx := context.Background()

	got, err := svc.Invoke(ctx, ScriptsList, json.RawMessage(`{`+scriptsConnJSON+`}`))
	if err != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatalf("list: %v %v", got, err)
	}
	if _, err = svc.Invoke(ctx, ScriptsAdd, json.RawMessage(`{`+scriptsConnJSON+`,"phase":"pre","grant":"`+grantTok+`"}`)); err != nil ||
		!reflect.DeepEqual(f.adds, [][]string{{"w1", "c1", "pre", grantTok}}) {
		t.Fatalf("add: %v %v", err, f.adds)
	}
	if _, err = svc.Invoke(ctx, ScriptsEnable, json.RawMessage(`{`+scriptsConnJSON+`,"enabled":true}`)); err != nil || f.window != WindowMain || !f.on {
		t.Fatalf("enable: %v %q %v", err, f.window, f.on)
	}
}

func TestScripts_RunAnswersAFailureAsAFixedCodeNotAnError(t *testing.T) {
	run := func(res scripts.RunResult, err error) any {
		t.Helper()
		f := &fakeScripts{run: res, err: err}
		got, e := serviceOf(t, WindowMain, scriptsEntries(f)).Invoke(context.Background(), ScriptsRun, json.RawMessage(`{`+scriptsConnJSON+`,"phase":"pre"}`))
		if e != nil {
			t.Fatalf("run returned an error: %v", e)
		}
		return got
	}
	if got := run(scripts.RunResult{Ran: 2}, nil); !reflect.DeepEqual(got, scriptsRunReply{OK: true, Ran: 2}) {
		t.Fatalf("ok: %+v", got)
	}
	failed := &scripts.RunError{Err: scripts.ErrFailed, Index: 2, Count: 3, Status: 7}
	if got := run(scripts.RunResult{Ran: 1}, failed); !reflect.DeepEqual(got, scriptsRunReply{Ran: 1, Code: "script-failed", Index: 2, Count: 3, Status: 7}) {
		t.Fatalf("failed: %+v", got)
	}
	if got := run(scripts.RunResult{}, scripts.ErrDisabled); !reflect.DeepEqual(got, scriptsRunReply{Code: "script-disabled"}) {
		t.Fatalf("disabled: %+v", got)
	}
	if got := run(scripts.RunResult{}, errors.New("/home/me/secret/path exploded")); !reflect.DeepEqual(got, scriptsRunReply{Code: "script-failed"}) {
		t.Fatalf("unknown error leaked or not coded: %+v", got)
	}
}

func TestScripts_NoChannelTakesAPathOrAnythingUnknown(t *testing.T) {
	f := &fakeScripts{}
	svc := serviceOf(t, WindowMain, scriptsEntries(f))
	ctx := context.Background()
	for name, c := range map[string]struct{ channel, body string }{
		"a path as the grant":   {ScriptsAdd, `{` + scriptsConnJSON + `,"phase":"pre","grant":"/bin/sh"}`},
		"a path next to grant":  {ScriptsAdd, `{` + scriptsConnJSON + `,"phase":"pre","grant":"` + grantTok + `","path":"/bin/sh"}`},
		"no grant":              {ScriptsAdd, `{` + scriptsConnJSON + `,"phase":"pre"}`},
		"arguments on run":      {ScriptsRun, `{` + scriptsConnJSON + `,"phase":"pre","args":["x"]}`},
		"a path on run":         {ScriptsRun, `{` + scriptsConnJSON + `,"phase":"pre","path":"/bin/true"}`},
		"no connection":         {ScriptsRun, `{"workspaceID":"w1","phase":"pre"}`},
		"a path on remove":      {ScriptsRemove, `{` + scriptsConnJSON + `,"phase":"pre","id":"01","path":"/x"}`},
		"unknown field enable":  {ScriptsEnable, `{` + scriptsConnJSON + `,"enabled":true,"confirmed":true}`},
		"unknown field on list": {ScriptsList, `{` + scriptsConnJSON + `,"all":true}`},
	} {
		if _, err := svc.Invoke(ctx, c.channel, json.RawMessage(c.body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.adds) != 0 {
		t.Fatalf("the service was called: %v", f.adds)
	}
}

func TestScripts_InvalidInputIsABadPayloadAndOtherErrorsPassUnchanged(t *testing.T) {
	f := &fakeScripts{err: scripts.ErrInvalidInput}
	svc := serviceOf(t, WindowMain, scriptsEntries(f))
	_, err := svc.Invoke(context.Background(), ScriptsList, json.RawMessage(`{`+scriptsConnJSON+`}`))
	if !errors.Is(err, ErrBadPayload) {
		t.Fatalf("%v", err)
	}
	f.err = scripts.ErrRefused
	_, err = svc.Invoke(context.Background(), ScriptsAdd, json.RawMessage(`{`+scriptsConnJSON+`,"phase":"pre","grant":"`+grantTok+`"}`))
	if !errors.Is(err, scripts.ErrRefused) {
		t.Fatalf("%v", err)
	}
}

func TestScripts_OnlyTheMainWindow(t *testing.T) {
	svc := serviceOf(t, WindowIntro, scriptsEntries(&fakeScripts{}))
	_, err := svc.Invoke(context.Background(), ScriptsRun, json.RawMessage(`{`+scriptsConnJSON+`,"phase":"pre"}`))
	if !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("%v", err)
	}
}

func TestScripts_WithoutAServiceTheChannelsFail(t *testing.T) {
	svc := serviceOf(t, WindowMain, scriptsEntries(nil))
	_, err := svc.Invoke(context.Background(), ScriptsList, json.RawMessage(`{`+scriptsConnJSON+`}`))
	if !errors.Is(err, errScriptsUnavailable) {
		t.Fatalf("%v", err)
	}
}

// ---- the confirmation box ----

type boxHost struct {
	fakeHost
	answer func(onClose func(int))
	err    error
	boxes  []MessageBox
}

func (h *boxHost) ShowMessageBox(_ string, b MessageBox, onClose func(int)) error {
	h.boxes = append(h.boxes, b)
	if h.err != nil {
		return h.err
	}
	if h.answer != nil {
		h.answer(onClose)
	}
	return nil
}

var testPrompt = scripts.Prompt{Title: "t", Message: "m", Allow: "Allow", Cancel: "Cancel"}

func TestConfirmer_OnlyTheAllowButtonIsAYes(t *testing.T) {
	for button, want := range map[int]bool{0: false, 1: true, 2: false, -1: false} {
		h := &boxHost{answer: func(f func(int)) { f(button) }}
		got, err := NewConfirmer(h).Confirm(context.Background(), WindowMain, testPrompt)
		if err != nil || got != want {
			t.Errorf("button %d: %v %v", button, got, err)
		}
		if len(h.boxes) != 1 || !reflect.DeepEqual(h.boxes[0].Buttons, []string{"Cancel", "Allow"}) {
			t.Errorf("box: %+v", h.boxes)
		}
	}
}

func TestConfirmer_NoAnswerIsNoAndFreesTheSlot(t *testing.T) {
	h := &boxHost{}
	c := NewConfirmer(h)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	got, err := c.Confirm(ctx, WindowMain, testPrompt)
	if got || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%v %v", got, err)
	}
	h.answer = func(f func(int)) { f(1) }
	if got, err := c.Confirm(context.Background(), WindowMain, testPrompt); err != nil || !got {
		t.Fatalf("slot not freed: %v %v", got, err)
	}
}

func TestConfirmer_OneBoxPerWindowAndErrors(t *testing.T) {
	h := &boxHost{}
	c := NewConfirmer(h).(*boxConfirmer)
	c.open[WindowMain] = true
	if got, err := c.Confirm(context.Background(), WindowMain, testPrompt); got || !errors.Is(err, ErrBox) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := NewConfirmer(&boxHost{err: errors.New("no window")}).Confirm(context.Background(), WindowMain, testPrompt); got || !errors.Is(err, ErrBox) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := NewConfirmer(h).Confirm(context.Background(), "", testPrompt); got || err == nil {
		t.Fatalf("%v %v", got, err)
	}
}
