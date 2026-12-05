package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/updater"
)

type fakeUpdater struct {
	got []string
	res updater.Result
	err error
}

func (f *fakeUpdater) Check(_ context.Context, v string) (updater.Result, error) {
	f.got = append(f.got, v)
	return f.res, f.err
}

func TestUpdater_CheckAnswersFiveValues(t *testing.T) {
	f := &fakeUpdater{res: updater.Result{Available: true, Version: "1.3.0", URL: "https://github.com/axonops/axonops-workbench/releases/tag/v1.3.0", Notes: "* a fix",
		Assets: []updater.Asset{{Name: "a.deb", Size: 7, URL: "https://github.com/axonops/axonops-workbench/releases/download/v1.3.0/a.deb"}}}}
	svc := serviceOf(t, WindowMain, updaterEntries(f))
	v, err := svc.Invoke(context.Background(), UpdaterCheck, json.RawMessage(`{"version":"0.9.3"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if string(b) != `{"assets":[{"name":"a.deb","size":7,"url":"https://github.com/axonops/axonops-workbench/releases/download/v1.3.0/a.deb"}],"available":true,"notes":"* a fix","url":"https://github.com/axonops/axonops-workbench/releases/tag/v1.3.0","version":"1.3.0"}` {
		t.Fatalf("answer = %s", b)
	}
	if len(f.got) != 1 || f.got[0] != "0.9.3" {
		t.Fatalf("service saw %v", f.got)
	}
}

func TestUpdater_OnlyTheMainWindow(t *testing.T) {
	f := &fakeUpdater{}
	for _, w := range []string{WindowIntro, "webview-1", "other", ""} {
		svc := serviceOf(t, w, updaterEntries(f))
		if _, err := svc.Invoke(context.Background(), UpdaterCheck, json.RawMessage(`{"version":"1.0.0"}`)); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("window %q: err = %v", w, err)
		}
	}
	if len(f.got) != 0 {
		t.Fatal("handler ran for a refused window")
	}
}

func TestUpdater_StrictPayload(t *testing.T) {
	f := &fakeUpdater{}
	svc := serviceOf(t, WindowMain, updaterEntries(f))
	for name, payload := range map[string]string{
		"url field":     `{"version":"1.0.0","url":"https://evil.test"}`,
		"endpoint":      `{"version":"1.0.0","endpoint":"x"}`,
		"number":        `{"version":1}`,
		"array":         `[]`,
		"trailing data": `{"version":"1.0.0"} {}`,
		"string":        `"1.0.0"`,
	} {
		if _, err := svc.Invoke(context.Background(), UpdaterCheck, json.RawMessage(payload)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	big := `{"version":"` + strings.Repeat("1", 1000) + `"}`
	if _, err := svc.Invoke(context.Background(), UpdaterCheck, json.RawMessage(big)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("big: err = %v", err)
	}
	if len(f.got) != 0 {
		t.Fatalf("handler ran for a bad payload: %v", f.got)
	}
}

func TestUpdater_ErrorsAreTheSentinels(t *testing.T) {
	for _, e := range []error{updater.ErrInvalidVersion, updater.ErrRateLimited, updater.ErrUnavailable, updater.ErrBadResponse, updater.ErrTooLarge} {
		svc := serviceOf(t, WindowMain, updaterEntries(&fakeUpdater{err: e}))
		_, err := svc.Invoke(context.Background(), UpdaterCheck, json.RawMessage(`{"version":"1.0.0"}`))
		if !errors.Is(err, e) {
			t.Errorf("err = %v, want %v", err, e)
		}
	}
}

func TestUpdater_WithoutAServiceTheChannelFails(t *testing.T) {
	svc := serviceOf(t, WindowMain, updaterEntries(nil))
	if _, err := svc.Invoke(context.Background(), UpdaterCheck, json.RawMessage(`{"version":"1.0.0"}`)); !errors.Is(err, updater.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

type failingKeychain struct{ calls int }

func (f *failingKeychain) Get(context.Context, string, string) (string, error) {
	f.calls++
	return "", keychain.ErrUnavailable
}
func (f *failingKeychain) Set(context.Context, string, string, string) error {
	f.calls++
	return keychain.ErrUnavailable
}
func (f *failingKeychain) Delete(context.Context, string, string) error {
	f.calls++
	return keychain.ErrUnavailable
}

// With no keychain the renderer gets the bare unavailable error, which it
// turns into a message; the password is not in it.
func TestKeychain_UnavailableIsABareSentinel(t *testing.T) {
	svc := serviceOf(t, WindowMain, keychainEntries(&failingKeychain{}))
	_, err := svc.Invoke(context.Background(), KeytarSet, json.RawMessage(`{"service":"AxonOpsWorkbenchClustersSecrets","account":"c1","password":"hunter2"}`))
	if !errors.Is(err, keychain.ErrUnavailable) || err.Error() != "keychain: unavailable" {
		t.Fatalf("err = %v", err)
	}
	if _, err := svc.Invoke(context.Background(), KeytarFind, json.RawMessage(`{"service":"AxonOpsWorkbenchClustersSecrets","account":"c1"}`)); !errors.Is(err, keychain.ErrUnavailable) {
		t.Fatalf("find: err = %v (an unavailable keychain must not look like an empty one)", err)
	}
}

func TestTheme_PushTheme(t *testing.T) {
	for _, dark := range []bool{true, false} {
		h := &fakeHost{dark: dark}
		PushTheme(h)
		if len(h.pushed) != 1 || h.pushTo[0] != WindowMain || h.pushed[0] != (Reply{Channel: "theme:is-dark", Payload: dark}) {
			t.Fatalf("dark=%v: pushed %+v to %v", dark, h.pushed, h.pushTo)
		}
	}
	PushTheme(nil) // no host: nothing happens
}
