//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/docker"
)

// theIPCLayerOverTheLocalClustersService serves the docker:* channels over the
// scenario's docker service (and its stand-in containers tool).
func (w *world) theIPCLayerOverTheLocalClustersService() error {
	svc, err := w.dockerService()
	if err != nil {
		return err
	}
	reg, err := ipc.NewRegistry(&ipc.Deps{Host: quietHost{}, Docker: svc})
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) theCallFailsWithTheError(text string) error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if w.ip.err == nil || w.ip.err.Error() != text {
		return fmt.Errorf("expected the error %q, got %v", text, w.ip.err)
	}
	return nil
}

func (w *world) theReturnedClusterIs(name string, nodes int, version string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	p, ok := w.ip.value.(docker.Project)
	if !ok {
		return fmt.Errorf("the returned value is %T, not a cluster", w.ip.value)
	}
	if p.Name != name || p.Nodes != nodes || p.CassandraVersion != version || len(p.Folder) != 5 {
		return fmt.Errorf("cluster = %+v", p)
	}
	b, _ := json.Marshal(p)
	if strings.ContainsAny(string(b), `/\`) || strings.Contains(string(b), w.dir) {
		return fmt.Errorf("the cluster holds a path: %s", b)
	}
	return nil
}

func (w *world) theRefusalNamesNoPath() error {
	if err := w.ipcRan(); err != nil {
		return err
	}
	if w.ip.err == nil {
		return errors.New("there was no error")
	}
	if t := w.ip.err.Error(); strings.ContainsAny(t, `/\`) || strings.Contains(t, w.dir) {
		return fmt.Errorf("the error text %q names a path", t)
	}
	return nil
}

func registerIPCDocker(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over the local clusters service$`, w.theIPCLayerOverTheLocalClustersService)
	sc.Step(`^the call fails with the error "([^"]*)"$`, w.theCallFailsWithTheError)
	sc.Step(`^the returned cluster is "([^"]*)" with (\d+) nodes for Cassandra version "([^"]*)" and holds no path$`, w.theReturnedClusterIs)
	sc.Step(`^the refusal names no path$`, w.theRefusalNamesNoPath)
}
