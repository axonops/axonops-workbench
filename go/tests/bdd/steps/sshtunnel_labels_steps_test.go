//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

func init() {
	failureKinds["a terminated error"] = sshtunnel.ErrTerminated
	failureKinds["an invalid request error"] = sshtunnel.ErrInvalidRequest
}

func (w *world) openLabeled(label string) (sshtunnel.OpenResult, error) {
	if _, err := w.tunnelService(); err != nil {
		return sshtunnel.OpenResult{}, err
	}
	w.noteBaseline()
	ctx, cancel := w.ctx()
	defer cancel()
	res, err := w.tun.mgr.OpenLabeled(ctx, label, *w.tun.request())
	w.tun.last = res
	if err == nil {
		w.tun.tunnels = append(w.tun.tunnels, res)
	}
	return res, err
}

func (w *world) iOpenTheTunnelUnderTheLabel(label string) error {
	_, err := w.openLabeled(label)
	return w.record(err)
}

func (w *world) iTerminateTheLabel(label string) error {
	if _, err := w.tunnelService(); err != nil {
		return err
	}
	w.tun.mgr.Terminate(label)
	return nil
}

func (w *world) iStartOpeningALabelledTunnelToTheSilentServer(label string) error {
	s := &w.tun
	if s.silent == nil {
		return errors.New("start the silent server first")
	}
	if _, err := w.tunnelService(); err != nil {
		return err
	}
	w.noteBaseline()
	req := *s.request()
	req.Port = s.silent.port
	ctx, cancel := context.WithCancel(context.Background())
	p := &pendingTunnel{cancel: cancel, done: make(chan struct{})}
	s.pending = p
	w.onCleanup(cancel)
	go func() {
		defer close(p.done)
		p.res, p.err = s.mgr.OpenLabeled(ctx, label, req)
	}()
	select {
	case <-s.silent.accepted:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("the attempt never reached the silent server")
	}
}

func (w *world) openingUnderTheLabelFailsWith(label, kind string) error {
	_, err := w.openLabeled(label)
	return kindError(err, kind)
}

func (w *world) aTunnelCanThenBeOpenedUnderTheLabel(label string) error {
	_, err := w.openLabeled(label)
	return err
}

func (w *world) iRenameTheLabel(from, to string) error {
	if _, err := w.tunnelService(); err != nil {
		return err
	}
	w.tun.renamed = w.tun.mgr.Relabel(from, to)
	return nil
}

func (w *world) theRenameIs(what string) error {
	if w.tun.renamed != (what == "accepted") {
		return fmt.Errorf("rename accepted = %v", w.tun.renamed)
	}
	return nil
}

func (w *world) iTryToOpenUnderALabelWithALineBreak() error {
	_, err := w.openLabeled("main/a\nb")
	return w.record(err)
}

func (w *world) theOpenFailsWith(kind string) error {
	return kindError(w.err, kind)
}

func (w *world) theWebViewsRequestHasNoLabelField() error {
	var fields []string
	rt := reflect.TypeOf(sshtunnel.OpenRequest{})
	for i := 0; i < rt.NumField(); i++ {
		fields = append(fields, rt.Field(i).Name)
	}
	sort.Strings(fields)
	want := []string{"DstAddr", "DstPort", "Host", "KeyGrant", "Passphrase", "Password", "Port", "PrivateKey", "Username"}
	if !reflect.DeepEqual(fields, want) {
		return fmt.Errorf("request fields are %v", fields)
	}
	return nil
}

func (w *world) theWebViewsServiceHasNoLabelMethod() error {
	st := reflect.TypeOf(&sshtunnel.Service{})
	for _, name := range []string{"OpenLabeled", "Relabel", "Terminate"} {
		if _, ok := st.MethodByName(name); ok {
			return fmt.Errorf("the bound service has %s", name)
		}
	}
	return nil
}

func registerSSHTunnelLabels(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^I open the tunnel under the label "([^"]*)"$`, w.iOpenTheTunnelUnderTheLabel)
	sc.Step(`^I terminate the label "([^"]*)"$`, w.iTerminateTheLabel)
	sc.Step(`^I start opening a labelled tunnel to the silent server under the label "([^"]*)"$`, w.iStartOpeningALabelledTunnelToTheSilentServer)
	sc.Step(`^opening a tunnel under the label "([^"]*)" fails with (an? [a-z ]+ error)$`, w.openingUnderTheLabelFailsWith)
	sc.Step(`^a tunnel can then be opened under the label "([^"]*)"$`, w.aTunnelCanThenBeOpenedUnderTheLabel)
	sc.Step(`^I rename the label "([^"]*)" to "([^"]*)"$`, w.iRenameTheLabel)
	sc.Step(`^the rename is (accepted|refused)$`, w.theRenameIs)
	sc.Step(`^I try to open a tunnel under a label with a line break$`, w.iTryToOpenUnderALabelWithALineBreak)
	sc.Step(`^the open fails with (an? [a-z ]+ error)$`, w.theOpenFailsWith)
	sc.Step(`^the web view's tunnel request has no label field$`, w.theWebViewsRequestHasNoLabelField)
	sc.Step(`^the web view's tunnel service has no method that takes a label$`, w.theWebViewsServiceHasNoLabelMethod)
}
