//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

// cqlChannelState is what the pty:* scenarios keep between steps: the call
// that runs in the background (a test that is waiting for the cluster).
type cqlChannelState struct {
	bg chan cqlBackground
}

type cqlBackground struct {
	replies []ipc.Reply
	err     error
}

var cqlErrorKinds = map[string]error{
	"authentication": cqlai.ErrAuth,
	"connect":        cqlai.ErrConnect,
	"TLS":            cqlai.ErrTLS,
}

// theCQLChannelsAreServed puts the cqlai service of the scenario's fake
// cluster behind the registry, next to the real files, crypto and keychain.
// The cluster is configured before this step: the service is built here.
func (w *world) theCQLChannelsAreServed() error {
	w.ip.cqlOn = true
	return w.startConnections(nil)
}

func (w *world) theClusterRefusesSessionsMentioning(kind, text string) error {
	err, ok := cqlErrorKinds[kind]
	if !ok {
		return fmt.Errorf("unknown failure kind %q", kind)
	}
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.openErr = fmt.Errorf("%w: %s", err, text)
	return nil
}

func (w *world) theClusterIsNamed(name, partitioner string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clusterName, c.partitioner = name, partitioner
	return nil
}

func (w *world) theClusterFailsMetadataReadsMentioning(text string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.metaErr = errors.New(text)
	return nil
}

func (w *world) replyOn(channel string) (any, error) {
	if err := w.theCallSucceeds(); err != nil {
		return nil, err
	}
	for _, r := range w.ip.replies {
		if r.Channel == channel {
			b, err := json.Marshal(r.Payload)
			if err != nil {
				return nil, err
			}
			var v any
			if err := json.Unmarshal(b, &v); err != nil {
				return nil, err
			}
			return v, nil
		}
	}
	return nil, fmt.Errorf("no reply on %q; the replies are on %v", channel, w.replyChannels())
}

func (w *world) replyChannels() []string {
	var out []string
	for _, r := range w.ip.replies {
		out = append(out, r.Channel)
	}
	return out
}

// lookup follows a dotted path through objects and, for a number, arrays.
func lookup(v any, path string) (any, bool) {
	for _, part := range strings.Split(path, ".") {
		switch t := v.(type) {
		case map[string]any:
			next, ok := t[part]
			if !ok {
				return nil, false
			}
			v = next
		case []any:
			var i int
			if _, err := fmt.Sscanf(part, "%d", &i); err != nil || i < 0 || i >= len(t) {
				return nil, false
			}
			v = t[i]
		default:
			return nil, false
		}
	}
	return v, true
}

func (w *world) replyHasEntries(channel, path string, want int) error {
	v, err := w.replyOn(channel)
	if err != nil {
		return err
	}
	got, ok := lookup(v, path)
	list, isList := got.([]any)
	if !ok || !isList {
		return fmt.Errorf("the reply on %q has no list at %q", channel, path)
	}
	if len(list) != want {
		return fmt.Errorf("the reply on %q has %d entries at %q, want %d", channel, len(list), path, want)
	}
	return nil
}

func (w *world) callMadeNReplies(n int, channel string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	got := 0
	for _, r := range w.ip.replies {
		if r.Channel == channel {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("the call made %d replies on %q, want %d", got, channel, n)
	}
	return nil
}

func (w *world) clusterReadNoTrace() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.traceReads) != 0 {
		return fmt.Errorf("the cluster was asked for the traces %v", c.traceReads)
	}
	return nil
}

func (w *world) replyHas(channel, path, want string) error {
	v, err := w.replyOn(channel)
	if err != nil {
		return err
	}
	got, ok := lookup(v, path)
	if !ok {
		return fmt.Errorf("the reply on %q has no %q", channel, path)
	}
	var wantV any
	if err := json.Unmarshal([]byte(want), &wantV); err != nil {
		return fmt.Errorf("%s is not JSON: %w", want, err)
	}
	if !reflect.DeepEqual(got, wantV) {
		return fmt.Errorf("the reply on %q has %v at %q, want %v", channel, got, path, wantV)
	}
	return nil
}

// nthReplyOn is the n-th (from 1) reply a call made on a channel.
func (w *world) nthReplyOn(n int, channel string) (any, error) {
	if err := w.theCallSucceeds(); err != nil {
		return nil, err
	}
	seen := 0
	for _, r := range w.ip.replies {
		if r.Channel != channel {
			continue
		}
		if seen++; seen == n {
			b, err := json.Marshal(r.Payload)
			if err != nil {
				return nil, err
			}
			var v any
			err = json.Unmarshal(b, &v)
			return v, err
		}
	}
	return nil, fmt.Errorf("reply %d on %q does not exist; the replies are on %v", n, channel, w.replyChannels())
}

func (w *world) nthReplyHas(n int, channel, path, want string) error {
	v, err := w.nthReplyOn(n, channel)
	if err != nil {
		return err
	}
	got, ok := lookup(v, path)
	if !ok {
		return fmt.Errorf("reply %d on %q has no %q", n, channel, path)
	}
	var wantV any
	if err := json.Unmarshal([]byte(want), &wantV); err != nil {
		return fmt.Errorf("%s is not JSON: %w", want, err)
	}
	if !reflect.DeepEqual(got, wantV) {
		return fmt.Errorf("reply %d on %q has %v at %q, want %v", n, channel, got, path, wantV)
	}
	return nil
}

func (w *world) clusterRanNoStatement() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) != 0 {
		return fmt.Errorf("the cluster ran %d statements", len(c.requests))
	}
	return nil
}

func (w *world) clusterSwitchedKeyspace(ks string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.uses) == 0 || c.uses[len(c.uses)-1] != ks {
		return fmt.Errorf("the keyspace switches were %v, want the last to be %q", c.uses, ks)
	}
	return nil
}

func (w *world) clusterSwitchedNoKeyspace() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.uses) != 0 {
		return fmt.Errorf("the keyspace was switched to %v", c.uses)
	}
	return nil
}

func (w *world) clusterRanOnlyStatement(stmt string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.requests {
		if r.Statement != stmt {
			return fmt.Errorf("the cluster ran %q", r.Statement)
		}
	}
	return nil
}

func (w *world) clusterRanTheStatement(stmt string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.requests {
		if r.Statement == stmt {
			return nil
		}
	}
	return fmt.Errorf("the cluster did not run %q", stmt)
}

func (w *world) clusterDidNotTraceTheLastStatement() error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) == 0 {
		return errors.New("the cluster ran no statement")
	}
	if c.requests[len(c.requests)-1].Trace {
		return errors.New("the last statement was traced")
	}
	return nil
}

func (w *world) clusterRanLastWithPageSize(n int) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.requests) == 0 {
		return errors.New("the cluster ran no statement")
	}
	if got := c.requests[len(c.requests)-1].PageSize; got != n {
		return fmt.Errorf("the last statement ran with a page of %d rows, want %d", got, n)
	}
	return nil
}

func (w *world) replyIsEmpty(channel string) error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	for _, r := range w.ip.replies {
		if r.Channel == channel {
			if r.Payload != nil {
				return fmt.Errorf("the reply on %q is not empty", channel)
			}
			return nil
		}
	}
	return fmt.Errorf("no reply on %q; the replies are on %v", channel, w.replyChannels())
}

func (w *world) clusterSawNoStatementMentioning(text string) error {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.requests {
		if strings.Contains(r.Statement, text) {
			return fmt.Errorf("the cluster ran a statement mentioning %q", text)
		}
	}
	return nil
}

func (w *world) replyHasNo(channel, path string) error {
	v, err := w.replyOn(channel)
	if err != nil {
		return err
	}
	if _, ok := lookup(v, path); ok {
		return fmt.Errorf("the reply on %q has %q", channel, path)
	}
	return nil
}

func (w *world) replyDoesNotContain(channel, text string) error {
	v, err := w.replyOn(channel)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), text) {
		return fmt.Errorf("the reply on %q holds %q", channel, text)
	}
	return nil
}

func (w *world) noReplies() error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	if len(w.ip.replies) != 0 {
		return fmt.Errorf("the call was answered on %v", w.replyChannels())
	}
	return nil
}

func (w *world) clusterSawCredentials(user, pass string) error {
	p, ok := w.cqc().lastParams()
	if !ok {
		return errors.New("the cluster saw no connection")
	}
	if p.Username != user || p.Password != pass {
		return errors.New("the cluster saw other credentials")
	}
	return nil
}

func (w *world) clusterSawNoConnection() error {
	if _, ok := w.cqc().lastParams(); ok {
		return errors.New("the cluster saw a connection attempt")
	}
	return nil
}

func (w *world) clusterOpenedNoSession() error {
	w.cqc().openOpenGate()
	time.Sleep(200 * time.Millisecond) // a held connection that was not abandoned would open now
	return w.clusterHasSessions(0)
}

func (w *world) clusterHasSessions(n int) error {
	if got := w.cqc().openSessions(); got != n {
		return fmt.Errorf("%d sessions are open at the cluster, want %d", got, n)
	}
	return nil
}

func (w *world) callInBackground(verb, channel, payload string) error {
	s := &w.ip
	if s.svc == nil {
		return errors.New("no ipc service in this scenario")
	}
	s.window = ipc.WindowMain
	w.cqx.bg = make(chan cqlBackground, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var r cqlBackground
		r.replies, r.err = s.svc.Send(ctx, channel, json.RawMessage(payload))
		w.cqx.bg <- r
	}()
	// The call has reached the cluster.
	select {
	case <-w.cqc().openStarted:
	case <-time.After(5 * time.Second):
		return errors.New("the call did not reach the cluster")
	}
	return nil
}

func (w *world) backgroundAnswered(channel, path, want string) error {
	if w.cqx.bg == nil {
		return errors.New("no call runs in the background")
	}
	select {
	case r := <-w.cqx.bg:
		w.ip.replies, w.ip.err, w.ip.called = r.replies, r.err, true
	case <-time.After(10 * time.Second):
		return errors.New("the background call did not finish")
	}
	return w.replyHas(channel, path, want)
}

// fetchNextFromLastReply asks for the page after the one in the last pty:data
// reply, using the cursor that reply carried.
func (w *world) fetchNextFromLastReply(id, block, sub string) error {
	v, err := w.replyOn("pty:data:" + id)
	if err != nil {
		return err
	}
	cur, ok := lookup(v, "output.data.queryId")
	if !ok {
		return errors.New("the last reply holds no cursor")
	}
	payload, _ := json.Marshal(map[string]string{"id": id, "queryID": fmt.Sprint(cur), "blockID": block, "subOutputID": sub})
	return w.ipcCall("main", "sends", ipc.PtyFetchNext, string(payload), false)
}

func registerIPCCQL(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer serves the cql channels over that cluster$`, w.theCQLChannelsAreServed)
	sc.Step(`^the cluster refuses sessions with an? (authentication|connect|TLS) error mentioning "([^"]*)"$`, w.theClusterRefusesSessionsMentioning)
	sc.Step(`^the cluster is named "([^"]*)" and uses the partitioner "([^"]*)"$`, w.theClusterIsNamed)
	sc.Step(`^the cluster fails metadata reads with an error mentioning "([^"]*)"$`, w.theClusterFailsMetadataReadsMentioning)
	sc.Step(`^the reply on "([^"]*)" has "([^"]*)" equal to (.+)$`, w.replyHas)
	sc.Step(`^the reply on "([^"]*)" has no "([^"]*)"$`, w.replyHasNo)
	sc.Step(`^the reply on "([^"]*)" has (\d+) entries at "([^"]*)"$`, func(ch string, n int, path string) error { return w.replyHasEntries(ch, path, n) })
	sc.Step(`^the call made (\d+) repl(?:y|ies) on "([^"]*)"$`, w.callMadeNReplies)
	sc.Step(`^the cluster was asked for no trace session$`, w.clusterReadNoTrace)
	sc.Step(`^reply (\d+) on "([^"]*)" has "([^"]*)" equal to (.+)$`, w.nthReplyHas)
	sc.Step(`^the cluster ran no statement$`, w.clusterRanNoStatement)
	sc.Step(`^the cluster switched the session to the keyspace "([^"]*)"$`, w.clusterSwitchedKeyspace)
	sc.Step(`^the cluster switched no keyspace$`, w.clusterSwitchedNoKeyspace)
	sc.Step(`^the cluster ran only the statement "([^"]*)"$`, w.clusterRanOnlyStatement)
	sc.Step(`^the cluster ran the statement "([^"]*)"$`, w.clusterRanTheStatement)
	sc.Step(`^the cluster did not trace the last statement$`, w.clusterDidNotTraceTheLastStatement)
	sc.Step(`^the cluster ran the last statement with a page of (\d+) rows$`, w.clusterRanLastWithPageSize)
	sc.Step(`^the reply on "([^"]*)" is empty$`, w.replyIsEmpty)
	sc.Step(`^the cluster saw no statement mentioning "([^"]*)"$`, w.clusterSawNoStatementMentioning)
	sc.Step(`^the reply on "([^"]*)" does not contain "([^"]*)"$`, w.replyDoesNotContain)
	sc.Step(`^the main window fetches the next page of "([^"]*)" for the block "([^"]*)" and the sub-output "([^"]*)"$`, w.fetchNextFromLastReply)
	sc.Step(`^the call has no replies$`, w.noReplies)
	sc.Step(`^the cluster saw the username "([^"]*)" and the password "([^"]*)"$`, w.clusterSawCredentials)
	sc.Step(`^the cluster saw no connection attempt$`, w.clusterSawNoConnection)
	sc.Step(`^the cluster saw no connection attempt that succeeded$`, w.clusterOpenedNoSession)
	sc.Step(`^(\d+) sessions? (?:is|are) open at the cluster through the pty channels$`, w.clusterHasSessions)
	sc.Step(`^the main window (sends) "([^"]*)" in the background with the payload (.*)$`, w.callInBackground)
	sc.Step(`^the background call answers on "([^"]*)" with "([^"]*)" equal to (.+)$`, w.backgroundAnswered)
}
