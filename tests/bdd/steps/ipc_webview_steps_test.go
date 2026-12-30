//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/ipc"
	"github.com/axonops/axonops-workbench/internal/services/docker"
	"github.com/axonops/axonops-workbench/internal/services/files"
)

// recordingWebWindows stands in for the windows the app opens: it keeps the
// addresses it was asked to show and opens nothing.
type recordingWebWindows struct {
	mu      sync.Mutex
	opened  []string
	closers []func()
}

func (r *recordingWebWindows) OpenWebview(_ context.Context, address string, onClosed func()) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.opened = append(r.opened, address)
	r.closers = append(r.closers, onClosed)
	return nil
}

func (r *recordingWebWindows) addresses() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.opened...)
}

// fakeWebSources are the saved AxonOps servers and local cluster ports of a
// scenario that does not save real connections.
type fakeWebSources struct {
	urls  []string
	ports []int
}

func (f *fakeWebSources) AxonOpsURLs(context.Context) []string { return f.urls }
func (f *fakeWebSources) LoopbackPorts(context.Context) []int  { return f.ports }

func (w *world) theIPCLayerOverARecordingWebWindowMaker() error {
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, Webviews: &w.ip.webviews, WebviewSources: &w.ip.wvSources})
	if err != nil {
		return err
	}
	s := &w.ip
	s.registry = reg
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theSavedAxonOpsServersAre(list string) error {
	return json.Unmarshal([]byte(list), &w.ip.wvSources.urls)
}

func (w *world) theLocalClustersHaveAxonOpsPorts(list string) error {
	return json.Unmarshal([]byte("["+list+"]"), &w.ip.wvSources.ports)
}

// aSavedLocalClusterWithAStalePort writes a cluster as the Electron app left it
// and puts the ipc layer over the real files.
func (w *world) aSavedLocalClusterWithAStalePort(folder string, listed, published int) error {
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	root := filepath.Join(w.dir, "localclusters")
	if err := os.MkdirAll(filepath.Join(root, folder), 0o700); err != nil {
		return err
	}
	list := fmt.Sprintf(`[{"folder":%q,"axonops":true,"nodes":1,"ports":{"axonops":%d,"cassandra":53972}}]`, folder, listed)
	if err := os.WriteFile(filepath.Join(root, "localclusters.json"), []byte(list), 0o600); err != nil {
		return err
	}
	compose := fmt.Sprintf("services:\n  axon-dash:\n    ports:\n      - '%d:3000'\n", published)
	if err := os.WriteFile(filepath.Join(root, folder, "docker-compose.yml"), []byte(compose), 0o600); err != nil {
		return err
	}
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootLocalClusters, Dir: root}})
	if err != nil {
		return err
	}
	s := &w.ip
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, Webviews: &s.webviews, Docker: docker.NewService(docker.NewManager(mgr))})
	if err != nil {
		return err
	}
	s.registry = reg
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theWebWindowMakerOpened(n int) error {
	if got := len(w.ip.webviews.addresses()); got != n {
		return fmt.Errorf("the window maker opened %d windows %v, want %d", got, w.ip.webviews.addresses(), n)
	}
	return nil
}

func (w *world) theWebWindowMakerOpenedAddress(address string) error {
	for _, a := range w.ip.webviews.addresses() {
		if a == address {
			return nil
		}
	}
	return fmt.Errorf("the window maker opened %v, not %q", w.ip.webviews.addresses(), address)
}

func (w *world) theCallIsRefusedAsAnAddress(kind string) error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	want := map[string]error{
		"an address that is not allowed": ipc.ErrWebviewURL,
		"too many windows":               ipc.ErrWebviewBusy,
		"a window that could not open":   ipc.ErrWebviewFailed,
	}[kind]
	if !errors.Is(w.ip.err, want) {
		return fmt.Errorf("expected %v, got %v", want, w.ip.err)
	}
	return nil
}

func (w *world) theRefusalSaysNothingAboutTheAddress(text string) error {
	if w.ip.err == nil {
		return errors.New("the call was not refused")
	}
	if strings.Contains(w.ip.err.Error(), text) {
		return fmt.Errorf("the refusal %q repeats %q", w.ip.err, text)
	}
	return nil
}

func (w *world) aPauseLongerThanTheOpenInterval() error {
	time.Sleep(700 * time.Millisecond)
	return nil
}

func (w *world) aWebWindowClosed() error {
	r := &w.ip.webviews
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.closers) == 0 {
		return errors.New("no web window is open")
	}
	r.closers[0]()
	r.closers = r.closers[1:]
	return nil
}

// everyChannelRefusesAWebWindow calls each registered channel as a window
// that shows a remote page.
func (w *world) everyChannelRefusesAWebWindow() error {
	s := &w.ip
	if s.registry == nil {
		return errors.New("no registry in this scenario")
	}
	s.window = ipc.WebviewWindowPrefix + "3"
	specs := s.registry.Specs()
	if len(specs) < 10 {
		return fmt.Errorf("only %d channels are registered", len(specs))
	}
	var open []string
	for _, spec := range specs {
		var err error
		if spec.Kind == ipc.KindInvoke {
			_, err = s.svc.Invoke(context.Background(), spec.Channel, json.RawMessage("null"))
		} else {
			_, err = s.svc.Send(context.Background(), spec.Channel, json.RawMessage("null"))
		}
		if !errors.Is(err, ipc.ErrForbiddenWindow) {
			open = append(open, spec.Channel)
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("a web window may call %v", open)
	}
	return nil
}

func registerIPCWebview(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over a recording web window maker$`, w.theIPCLayerOverARecordingWebWindowMaker)
	sc.Step(`^the saved AxonOps servers are (\[.*\])$`, w.theSavedAxonOpsServersAre)
	sc.Step(`^the saved local clusters have the AxonOps ports? (.*)$`, w.theLocalClustersHaveAxonOpsPorts)
	sc.Step(`^a saved local cluster "([^"]*)" listed with the AxonOps port (\d+) and published on (\d+)$`, w.aSavedLocalClusterWithAStalePort)
	sc.Step(`^the web window maker opened (\d+) windows?$`, w.theWebWindowMakerOpened)
	sc.Step(`^the web window maker opened "([^"]*)"$`, w.theWebWindowMakerOpenedAddress)
	sc.Step(`^the call is refused as (an address that is not allowed|too many windows|a window that could not open)$`, w.theCallIsRefusedAsAnAddress)
	sc.Step(`^the refusal says nothing about "([^"]*)"$`, w.theRefusalSaysNothingAboutTheAddress)
	sc.Step(`^a pause longer than the open interval$`, w.aPauseLongerThanTheOpenInterval)
	sc.Step(`^the first web window is closed$`, w.aWebWindowClosed)
	sc.Step(`^every registered channel refuses a window that shows a remote page$`, w.everyChannelRefusesAWebWindow)
}
