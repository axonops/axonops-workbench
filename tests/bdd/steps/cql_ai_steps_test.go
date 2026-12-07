//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
)

// cqlModel stands for the AI provider: it answers questions and replies from
// what the scenario set, and remembers what it was asked and on which session
// it was built.
type cqlModel struct {
	mu      sync.Mutex
	answers map[string]cqlai.AIAnswer // by question
	replies map[string]cqlai.AIAnswer // by reply
	err     error
	asked   []string
	builtOn []*cqlSession
}

func (w *world) cqModel() *cqlModel {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.model == nil {
		c.model = &cqlModel{answers: map[string]cqlai.AIAnswer{}, replies: map[string]cqlai.AIAnswer{}}
	}
	return c.model
}

// NewAssistant makes the fake session one the AI query mode can use.
func (s *cqlSession) NewAssistant(cfg cqlai.AIConfig) (cqlai.Assistant, error) {
	s.c.mu.Lock()
	m := s.c.model
	s.c.mu.Unlock()
	if m == nil {
		return nil, errors.New("no model in this scenario")
	}
	m.mu.Lock()
	m.builtOn = append(m.builtOn, s)
	m.mu.Unlock()
	return cqlAssistant{m: m}, nil
}

type cqlAssistant struct{ m *cqlModel }

func (a cqlAssistant) turn(text string, from map[string]cqlai.AIAnswer) (cqlai.AIAnswer, error) {
	a.m.mu.Lock()
	defer a.m.mu.Unlock()
	a.m.asked = append(a.m.asked, text)
	if a.m.err != nil {
		return cqlai.AIAnswer{}, a.m.err
	}
	ans, ok := from[text]
	if !ok {
		return cqlai.AIAnswer{}, fmt.Errorf("the model has no answer for %q", text)
	}
	return ans, nil
}

func (a cqlAssistant) Ask(_ context.Context, q string) (cqlai.AIAnswer, error) {
	return a.turn(q, a.m.answers)
}

func (a cqlAssistant) Reply(_ context.Context, _, r string) (cqlai.AIAnswer, error) {
	return a.turn(r, a.m.replies)
}

func (a cqlAssistant) RefreshSchema() error { return nil }

func cqAIAnswer(cql string, mutating bool) cqlai.AIAnswer {
	return cqlai.AIAnswer{ConversationID: "conv-1", CQL: cql, Explanation: "generated", Mutating: mutating}
}

func (w *world) anAIProviderIsSetUp() error {
	w.cqModel()
	return w.cqConfigure(func(q *cqlState) {
		q.aiSet = true
		q.aiCfg = &cqlai.AIConfig{Provider: "anthropic", Model: "claude-opus-5", APIKey: "sk-ant-do-not-leak"}
	})
}

func (w *world) noAIProviderIsSetUp() error {
	return w.cqConfigure(func(q *cqlState) { q.aiSet, q.aiCfg = true, nil })
}

func (w *world) theModelAnswers(question, kind, cql string) error {
	m := w.cqModel()
	m.mu.Lock()
	m.answers[question] = cqAIAnswer(cql, kind == "change")
	m.mu.Unlock()
	return nil
}

func (w *world) theModelAnswersTheReply(reply, kind, cql string) error {
	m := w.cqModel()
	m.mu.Lock()
	m.replies[reply] = cqAIAnswer(cql, kind == "change")
	m.mu.Unlock()
	return nil
}

func splitOptions(s string) []string {
	var out []string
	for _, o := range strings.Split(s, ",") {
		out = append(out, strings.TrimSpace(o))
	}
	return out
}

func (w *world) theModelAsksBack(question, options, asked string) error {
	m := w.cqModel()
	m.mu.Lock()
	m.answers[asked] = cqlai.AIAnswer{
		ConversationID: "conv-1",
		Clarification:  &cqlai.AIClarification{Question: question, Kind: "table", Options: splitOptions(options)},
	}
	m.mu.Unlock()
	return nil
}

func (w *world) theModelFails(msg string) error {
	m := w.cqModel()
	m.mu.Lock()
	m.err = errors.New(msg)
	m.mu.Unlock()
	return nil
}

func (w *world) cqStatementsRun() int {
	c := w.cqc()
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

func (w *world) iAskTheSession(question string) error {
	q := &w.cq
	id := ""
	if len(q.ids) > 0 {
		id = q.ids[q.cur]
	}
	q.aiMark = w.cqStatementsRun()
	ans, err := w.cqService().Ask(w.cqCtx(), id, question)
	q.aiAns = ans
	return w.cqRecord(ans, err)
}

func (w *world) iAskTheSessionDescribed(desc string) error {
	switch desc {
	case "empty":
		return w.iAskTheSession("   ")
	case "longer than the size limit":
		return w.iAskTheSession(strings.Repeat("a", 4<<10+1))
	case "holding a NUL character":
		return w.iAskTheSession("ten\x00orders")
	}
	return fmt.Errorf("unknown question %q", desc)
}

func (w *world) iReplyInTheConversation(reply string) error {
	q := &w.cq
	id, err := w.cqSessionID()
	if err != nil {
		return err
	}
	ans, err := w.cqService().Reply(w.cqCtx(), id, q.aiAns.ConversationID, reply)
	q.aiAns = ans
	return w.cqRecord(ans, err)
}

func (w *world) theAnswerIsTheCQL(cql string) error {
	if got := w.cq.aiAns.CQL; got != cql {
		return fmt.Errorf("the answer is %q, want %q", got, cql)
	}
	return nil
}

func (w *world) theAnswerIsMarked(not string) error {
	want := not == ""
	if w.cq.aiAns.Mutating != want {
		return fmt.Errorf("the answer is marked as changing data: %v, want %v", w.cq.aiAns.Mutating, want)
	}
	return nil
}

func (w *world) theAnswerAsks(question, options string) error {
	c := w.cq.aiAns.Clarification
	if c == nil {
		return fmt.Errorf("the answer asks nothing: %+v", w.cq.aiAns)
	}
	if c.Question != question || strings.Join(c.Options, ", ") != strings.Join(splitOptions(options), ", ") {
		return fmt.Errorf("the answer asks %q with %v", c.Question, c.Options)
	}
	return nil
}

func (w *world) theClusterRanNoStatementSinceTheQuestion() error {
	if n := w.cqStatementsRun() - w.cq.aiMark; n != 0 {
		return fmt.Errorf("the cluster ran %d statements after the question", n)
	}
	return nil
}

func (w *world) theModelWasBuiltOnTheConnectionsSession() error {
	m := w.cqModel()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.builtOn) != 1 {
		return fmt.Errorf("the model was built %d times, want once", len(m.builtOn))
	}
	p, ok := w.cqc().lastParams()
	if !ok {
		return errors.New("no connection was opened")
	}
	got := m.builtOn[0].params
	if got.Host != p.Host || got.Port != p.Port || got.SSL.Enabled != p.SSL.Enabled || got.Username != p.Username {
		return fmt.Errorf("the model was built on a session opened with %+v, the connection used %+v", got, p)
	}
	return nil
}

func (w *world) theModelWasNotAsked() error {
	m := w.cqModel()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.asked) != 0 || len(m.builtOn) != 0 {
		return fmt.Errorf("the model was asked %v", m.asked)
	}
	return nil
}

func registerCQLAI(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^an AI provider is set up$`, w.anAIProviderIsSetUp)
	sc.Step(`^no AI provider is set up$`, w.noAIProviderIsSetUp)
	sc.Step(`^the model answers "([^"]*)" with the (read|change) "([^"]*)"$`, w.theModelAnswers)
	sc.Step(`^the model answers the reply "([^"]*)" with the (read|change) "([^"]*)"$`, w.theModelAnswersTheReply)
	sc.Step(`^the model asks "([^"]*)" with the options "([^"]*)" when asked "([^"]*)"$`, w.theModelAsksBack)
	sc.Step(`^the model fails with "([^"]*)"$`, w.theModelFails)

	sc.Step(`^I ask the session "([^"]*)"$`, w.iAskTheSession)
	sc.Step(`^I ask the session a question described as "([^"]*)"$`, w.iAskTheSessionDescribed)
	sc.Step(`^I reply "([^"]*)" in the conversation$`, w.iReplyInTheConversation)

	sc.Step(`^the answer is the CQL "([^"]*)"$`, w.theAnswerIsTheCQL)
	sc.Step(`^the answer is (not )?marked as changing data$`, w.theAnswerIsMarked)
	sc.Step(`^the answer asks "([^"]*)" with the options "([^"]*)"$`, w.theAnswerAsks)
	sc.Step(`^the cluster ran no statement since the question$`, w.theClusterRanNoStatementSinceTheQuestion)
	sc.Step(`^the model was built on the session the connection opened$`, w.theModelWasBuiltOnTheConnectionsSession)
	sc.Step(`^the model was not asked$`, w.theModelWasNotAsked)
}
