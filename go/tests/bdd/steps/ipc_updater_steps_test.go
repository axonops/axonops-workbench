//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/updater"
)

// updaterState is the update check part of a scenario: a local server in
// place of the GitHub API, and a second one that must never be contacted.
type updaterState struct {
	srv       *httptest.Server
	other     *httptest.Server
	hits      atomic.Int32
	otherHits atomic.Int32
}

func (w *world) startUpdateServer(h http.HandlerFunc) {
	u := &w.upd
	u.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		u.hits.Add(1)
		h(rw, r)
	}))
	w.onCleanup(u.srv.Close)
}

func releaseBody(tag, link string) string {
	return `{"tag_name":"` + tag + `","html_url":"` + link + `","body":"notes","assets":[]}`
}

func (w *world) aReleaseServerWithLatest(tag string) error {
	w.startUpdateServer(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte(releaseBody(tag, "https://github.com/axonops/axonops-workbench/releases/tag/"+tag)))
	})
	return nil
}

func (w *world) aReleaseServerWithLatestAndLink(tag, link string) error {
	w.startUpdateServer(func(rw http.ResponseWriter, _ *http.Request) { _, _ = rw.Write([]byte(releaseBody(tag, link))) })
	return nil
}

func (w *world) aReleaseServerAnswering(status int, text string) error {
	w.startUpdateServer(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(text))
	})
	return nil
}

func (w *world) aReleaseServerAnswering3MiB() error {
	w.startUpdateServer(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte(`{"tag_name":"v9.0.0","body":"` + strings.Repeat("x", 3<<20) + `"}`))
	})
	return nil
}

func (w *world) aReleaseServerRedirectingElsewhere() error {
	u := &w.upd
	u.other = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		u.otherHits.Add(1)
		_, _ = rw.Write([]byte(releaseBody("v9.9.9", "")))
	}))
	w.onCleanup(u.other.Close)
	w.startUpdateServer(func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, u.other.URL, http.StatusFound) })
	return nil
}

func (w *world) theIPCLayerCheckingThatServer(interval time.Duration) error {
	if w.upd.srv == nil {
		return errors.New("no release server in this scenario")
	}
	m := updater.New(updater.WithEndpoint(w.upd.srv.URL), updater.WithLimits(updater.Limits{MinInterval: interval}))
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, Updater: updater.NewService(m)})
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theIPCLayerCheckingThatServerPlain() error {
	return w.theIPCLayerCheckingThatServer(time.Nanosecond)
}

func (w *world) theIPCLayerCheckingThatServerWithAMinute() error {
	return w.theIPCLayerCheckingThatServer(time.Minute)
}

func (w *world) theUpdateAnswer() (map[string]any, error) {
	if err := w.theCallSucceeds(); err != nil {
		return nil, err
	}
	m, ok := w.ip.value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the answer is %T, not a map", w.ip.value)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	if len(keys) != 3 || m["available"] == nil || m["version"] == nil || m["url"] == nil {
		return nil, fmt.Errorf("the answer has keys %v, want available, version and url only", keys)
	}
	return m, nil
}

func (w *world) theUpdateIsAvailableWithVersion(version string) error {
	m, err := w.theUpdateAnswer()
	if err != nil {
		return err
	}
	if m["available"] != true || m["version"] != version {
		return fmt.Errorf("answer = %v", m)
	}
	return nil
}

func (w *world) theUpdateIsNotAvailable() error {
	m, err := w.theUpdateAnswer()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(m, map[string]any{"available": false, "version": "", "url": ""}) {
		return fmt.Errorf("answer = %v", m)
	}
	return nil
}

func (w *world) theUpdateLinkIsTheReleasePage(tag string) error {
	m, err := w.theUpdateAnswer()
	if err != nil {
		return err
	}
	if want := "https://github.com/axonops/axonops-workbench/releases/tag/" + tag; m["url"] != want {
		return fmt.Errorf("url = %v, want %s", m["url"], want)
	}
	return nil
}

func (w *world) theErrorDoesNotMentionTheServer() error {
	if w.ip.err == nil {
		return errors.New("no error")
	}
	host := strings.TrimPrefix(w.upd.srv.URL, "http://")
	for _, bad := range []string{host, "127.0.0.1", "secret-detail-from-server", "http"} {
		if strings.Contains(w.ip.err.Error(), bad) {
			return fmt.Errorf("the error %q contains %q", w.ip.err, bad)
		}
	}
	return nil
}

func (w *world) theReleaseServerWasNotAsked() error {
	if n := w.upd.hits.Load(); n != 0 {
		return fmt.Errorf("the release server was asked %d time(s)", n)
	}
	return nil
}

func (w *world) theReleaseServerWasAsked(n int) error {
	if got := int(w.upd.hits.Load()); got != n {
		return fmt.Errorf("the release server was asked %d time(s), want %d", got, n)
	}
	return nil
}

func (w *world) theOtherHostWasNotContacted() error {
	if n := w.upd.otherHits.Load(); n != 0 {
		return fmt.Errorf("the other host was contacted %d time(s)", n)
	}
	return nil
}

func registerIPCUpdater(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a release server whose latest release is "([^"]*)"$`, w.aReleaseServerWithLatest)
	sc.Step(`^a release server whose latest release is "([^"]*)" with the link "([^"]*)"$`, w.aReleaseServerWithLatestAndLink)
	sc.Step(`^a release server that answers (\d+) with the text "([^"]*)"$`, w.aReleaseServerAnswering)
	sc.Step(`^a release server that answers with 3 MiB of text$`, w.aReleaseServerAnswering3MiB)
	sc.Step(`^a release server that redirects to another host$`, w.aReleaseServerRedirectingElsewhere)
	sc.Step(`^the ipc layer checking that release server$`, w.theIPCLayerCheckingThatServerPlain)
	sc.Step(`^the ipc layer checking that release server with a one minute interval$`, w.theIPCLayerCheckingThatServerWithAMinute)
	sc.Step(`^the update answer is available with version "([^"]*)"$`, w.theUpdateIsAvailableWithVersion)
	sc.Step(`^the update answer is not available$`, w.theUpdateIsNotAvailable)
	sc.Step(`^the update link is the project's release page for "([^"]*)"$`, w.theUpdateLinkIsTheReleasePage)
	sc.Step(`^the error does not mention the server's address or text$`, w.theErrorDoesNotMentionTheServer)
	sc.Step(`^the release server was not asked$`, w.theReleaseServerWasNotAsked)
	sc.Step(`^the release server was asked (\d+) times?$`, w.theReleaseServerWasAsked)
	sc.Step(`^the other host was not contacted$`, w.theOtherHostWasNotContacted)
}
