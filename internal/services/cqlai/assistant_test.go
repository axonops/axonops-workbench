package cqlai

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// aiSession is a fake session that can build an assistant.
type aiSession struct {
	*fakeSession
	builds  atomic.Int32
	built   []AIConfig
	buildMu sync.Mutex
	newErr  error
	asst    *fakeAssistant
}

func (s *aiSession) NewAssistant(cfg AIConfig) (Assistant, error) {
	defer s.enter()()
	s.builds.Add(1)
	s.buildMu.Lock()
	s.built = append(s.built, cfg)
	s.buildMu.Unlock()
	if s.newErr != nil {
		return nil, s.newErr
	}
	return s.asst, nil
}

type fakeAssistant struct {
	answer    AIAnswer
	err       error
	refreshes atomic.Int32
	// turn, when set, runs instead of answering at once.
	turn func(ctx context.Context) error

	mu      sync.Mutex
	asked   []string
	replies [][2]string
}

func (a *fakeAssistant) Ask(ctx context.Context, q string) (AIAnswer, error) {
	a.mu.Lock()
	a.asked = append(a.asked, q)
	a.mu.Unlock()
	if a.turn != nil {
		if err := a.turn(ctx); err != nil {
			return AIAnswer{}, err
		}
	}
	return a.answer, a.err
}

func (a *fakeAssistant) Reply(_ context.Context, id, r string) (AIAnswer, error) {
	a.mu.Lock()
	a.replies = append(a.replies, [2]string{id, r})
	a.mu.Unlock()
	return a.answer, a.err
}

func (a *fakeAssistant) RefreshSchema() error {
	a.refreshes.Add(1)
	return nil
}

var testAIConfig = AIConfig{Provider: "anthropic", Model: "claude-opus-5", APIKey: "sk-ant-secret-1"}

// aiSetup connects one session that can build the given assistant, with the
// AI settings cfg points at.
func aiSetup(t *testing.T, asst *fakeAssistant, cfg *AIConfig, opts ...Option) (*Manager, string, *aiSession) {
	t.Helper()
	var as *aiSession
	d := &fakeDriver{}
	d.open = func(context.Context, ConnectParams) (Session, error) {
		as = &aiSession{fakeSession: d.add(&fakeSession{version: "5.0.4"}), asst: asst}
		return as, nil
	}
	src := func(context.Context) (AIConfig, error) {
		if cfg == nil {
			return AIConfig{}, ErrAINotConfigured
		}
		return *cfg, nil
	}
	m := newTestManager(t, d, append([]Option{WithAIConfig(src)}, opts...)...)
	r, err := m.Connect(context.Background(), okReq())
	if err != nil {
		t.Fatal(err)
	}
	return m, r.ID, as
}

func TestAsk_ReturnsTheAnswerAndRunsNothing(t *testing.T) {
	asst := &fakeAssistant{answer: AIAnswer{ConversationID: "conv-1", CQL: "SELECT * FROM shop.orders LIMIT 10;", Explanation: "the ten orders"}}
	cfg := testAIConfig
	m, id, s := aiSetup(t, asst, &cfg)
	ran := atomic.Int32{}
	s.query = func(context.Context, PageRequest) (Page, error) { ran.Add(1); return Page{}, nil }

	ans, err := m.Ask(context.Background(), id, "ten orders please")
	if err != nil {
		t.Fatal(err)
	}
	if ans.CQL != asst.answer.CQL || ans.ConversationID != "conv-1" || ans.Warnings == nil {
		t.Fatalf("answer = %+v", ans)
	}
	if ran.Load() != 0 {
		t.Fatal("the generated CQL was run")
	}
	if s.built[0] != cfg {
		t.Fatalf("built with %+v", s.built[0])
	}
}

func TestAsk_AssistantIsBuiltOnceAndRebuiltWhenSettingsChange(t *testing.T) {
	asst := &fakeAssistant{answer: AIAnswer{ConversationID: "conv-1"}}
	cfg := testAIConfig
	m, id, s := aiSetup(t, asst, &cfg)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := m.Ask(ctx, id, "q"); err != nil {
			t.Fatal(err)
		}
	}
	if s.builds.Load() != 1 {
		t.Fatalf("%d builds, want 1", s.builds.Load())
	}
	cfg.Model = "claude-sonnet-5-5"
	if _, err := m.Ask(ctx, id, "q"); err != nil {
		t.Fatal(err)
	}
	if s.builds.Load() != 2 || s.built[1].Model != "claude-sonnet-5-5" {
		t.Fatalf("builds = %d, last = %+v", s.builds.Load(), s.built[len(s.built)-1])
	}
}

func TestAsk_SchemaIsReadAgainAfterDDL(t *testing.T) {
	asst := &fakeAssistant{answer: AIAnswer{ConversationID: "conv-1"}}
	cfg := testAIConfig
	m, id, _ := aiSetup(t, asst, &cfg)
	ctx := context.Background()
	if _, err := m.Ask(ctx, id, "q"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Execute(ctx, id, ExecuteRequest{Statement: "SELECT * FROM t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Ask(ctx, id, "q"); err != nil {
		t.Fatal(err)
	}
	if n := asst.refreshes.Load(); n != 0 {
		t.Fatalf("%d refreshes after a SELECT, want 0", n)
	}
	if _, err := m.Execute(ctx, id, ExecuteRequest{Statement: "  create TABLE ks.t2 (id int PRIMARY KEY)"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Ask(ctx, id, "q"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Ask(ctx, id, "q"); err != nil {
		t.Fatal(err)
	}
	if n := asst.refreshes.Load(); n != 1 {
		t.Fatalf("%d refreshes after DDL, want 1", n)
	}
}

func TestAsk_NotConfigured(t *testing.T) {
	m, id, s := aiSetup(t, &fakeAssistant{}, nil)
	if _, err := m.Ask(context.Background(), id, "q"); !errors.Is(err, ErrAINotConfigured) {
		t.Fatalf("err = %v", err)
	}
	if s.builds.Load() != 0 {
		t.Fatal("an assistant was built without settings")
	}

	d := &fakeDriver{}
	m2 := newTestManager(t, d)
	id2, _ := connect(t, m2, d)
	if _, err := m2.Ask(context.Background(), id2, "q"); !errors.Is(err, ErrAINotConfigured) {
		t.Fatalf("without a source: %v", err)
	}
}

func TestAsk_DriverWithoutAssistants(t *testing.T) {
	d := &fakeDriver{}
	m := newTestManager(t, d, WithAIConfig(func(context.Context) (AIConfig, error) { return testAIConfig, nil }))
	id, _ := connect(t, m, d)
	if _, err := m.Ask(context.Background(), id, "q"); !errors.Is(err, ErrAIUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestAsk_ProviderFailureHidesItsText(t *testing.T) {
	asst := &fakeAssistant{err: errors.New("401 invalid x-api-key sk-ant-secret-1 for https://api.anthropic.com")}
	cfg := testAIConfig
	m, id, _ := aiSetup(t, asst, &cfg)
	svc := NewService(m)
	_, err := svc.Ask(context.Background(), id, "q")
	if !errors.Is(err, ErrAIProvider) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "sk-ant") || strings.Contains(err.Error(), "anthropic.com") {
		t.Fatalf("the error carries the provider's text: %v", err)
	}
}

func TestAsk_TurnIsBoundedByTheAITimeout(t *testing.T) {
	asst := &fakeAssistant{turn: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	cfg := testAIConfig
	m, id, _ := aiSetup(t, asst, &cfg, WithLimits(Limits{AITimeout: 20 * time.Millisecond}))
	if _, err := m.Ask(context.Background(), id, "q"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestAsk_StatementsRunWhileTheModelThinks(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	asst := &fakeAssistant{turn: func(ctx context.Context) error {
		close(started)
		<-release
		return nil
	}}
	cfg := testAIConfig
	m, id, _ := aiSetup(t, asst, &cfg)
	done := make(chan error, 1)
	go func() { _, err := m.Ask(context.Background(), id, "q"); done <- err }()
	<-started
	if _, err := m.Execute(context.Background(), id, ExecuteRequest{Statement: "SELECT now() FROM system.local"}); err != nil {
		t.Fatalf("a statement during a turn: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAsk_RefusesBadInput(t *testing.T) {
	cfg := testAIConfig
	m, id, _ := aiSetup(t, &fakeAssistant{}, &cfg)
	ctx := context.Background()
	for name, q := range map[string]string{
		"empty":    "  \n",
		"too long": strings.Repeat("a", maxQuestionBytes+1),
		"NUL":      "a\x00b",
		"not UTF8": "\xff",
	} {
		if _, err := m.Ask(ctx, id, q); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, conv := range map[string]string{"empty": "", "slash": "conv/1", "space": "conv 1", "too long": strings.Repeat("c", 129)} {
		if _, err := m.Reply(ctx, id, conv, "yes"); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("conversation %s: %v", name, err)
		}
	}
	if _, err := m.Ask(ctx, "nope", "q"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown session: %v", err)
	}
}

func TestReply_GoesToTheConversation(t *testing.T) {
	asst := &fakeAssistant{answer: AIAnswer{ConversationID: "conv-7", CQL: "SELECT 1"}}
	cfg := testAIConfig
	m, id, _ := aiSetup(t, asst, &cfg)
	if _, err := m.Reply(context.Background(), id, "conv-7", "the orders table"); err != nil {
		t.Fatal(err)
	}
	if len(asst.replies) != 1 || asst.replies[0] != [2]string{"conv-7", "the orders table"} {
		t.Fatalf("replies = %v", asst.replies)
	}
}

func TestChangesSchema(t *testing.T) {
	for stmt, want := range map[string]bool{
		"CREATE TABLE t (a int PRIMARY KEY)": true,
		"  alter table t add b int":          true,
		"DROP KEYSPACE ks":                   true,
		"SELECT * FROM t":                    false,
		"INSERT INTO t (a) VALUES (1)":       false,
		"":                                   false,

		"/* add index */ CREATE INDEX i ON t (a)":              true,
		"-- add b\nALTER TABLE t ADD b int":                    true,
		"// gone\nDROP TABLE t":                                true,
		"-- don't remove\nALTER TABLE t ADD b int":             true,
		"/* c */ ALTER TABLE t WITH comment = 'a'":             true,
		"/* a */ -- b\n// c\n  create/* d */table t (a int)":   true,
		"-- CREATE TABLE t\nSELECT * FROM t":                   false,
		"/* DROP */ INSERT INTO t (a) VALUES ('CREATE TABLE')": false,
		"-- DROP TABLE t":                                      false,
		"/* DROP TABLE t":                                      false,
	} {
		if got := changesSchema(stmt); got != want {
			t.Errorf("%q = %v", stmt, got)
		}
	}
}

func TestAsk_ProviderStatusIsSortedAndLoggedWithoutTheKey(t *testing.T) {
	for msg, want := range map[string]error{
		`openai API error: POST "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions": 401 Unauthorized {"message":"bad key sk-ant-secret-1"}`: ErrAIAuth,
		`gemini API error: failed after 3 retries: POST "https://x/chat/completions": 403 Forbidden {}`:                                                             ErrAIAuth,
		`openai API error: POST "https://x/chat/completions": 404 Not Found {"message":"models/gemini-9 is not found"}`:                                             ErrAIModel,
		`openai API error: POST "https://x/chat/completions": 429 Too Many Requests {}`:                                                                             ErrAIRateLimit,
		`openai API error: POST "https://x/chat/completions": 500 Internal Server Error {}`:                                                                         ErrAIProvider,
		`dial tcp: lookup api.example: no such host`:                                                                                                                ErrAIProvider,
	} {
		log := &memLog{}
		asst := &fakeAssistant{err: errors.New(msg)}
		cfg := testAIConfig
		m, id, _ := aiSetup(t, asst, &cfg, WithLogger(log))
		_, err := NewService(m).Ask(context.Background(), id, "q")
		if !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", msg, err, want)
		}
		if strings.Contains(err.Error(), "googleapis") || strings.Contains(err.Error(), "sk-ant") {
			t.Errorf("%s: the error carries the provider's text: %v", msg, err)
		}
		logged := log.text()
		if strings.Contains(logged, "sk-ant-secret-1") {
			t.Errorf("the log carries the key: %s", logged)
		}
		if !strings.Contains(logged, "AI provider request failed: ") || !strings.Contains(logged, msg[:20]) {
			t.Errorf("the log does not say why: %s", logged)
		}
	}
}

func TestAsk_FailureIsExplainedByAPlainRequest(t *testing.T) {
	failed := errors.New(`gemini API error: POST "https://x/chat/completions": 400 Bad Request`)
	for name, c := range map[string]struct {
		d        AIDiagnosis
		kind     error
		message  string
		logClaim string
	}{
		"the key":         {AIDiagnosis{Kind: ErrAIAuth, Message: "API key not valid"}, ErrAIAuth, "API key not valid", "a plain request also fails: API key not valid"},
		"cqlai's request": {AIDiagnosis{OK: true}, ErrAIRequest, "gemini API error: POST", "refused the request cqlai built"},
	} {
		log := &memLog{}
		cfg := testAIConfig
		d := c.d
		m, id, _ := aiSetup(t, &fakeAssistant{err: failed}, &cfg, WithLogger(log),
			WithAIDiagnose(func(context.Context) AIDiagnosis { return d }))
		_, err := NewService(m).Ask(context.Background(), id, "q")
		var f *AIFailure
		if !errors.As(err, &f) || !errors.Is(err, c.kind) || !strings.Contains(f.Message, c.message) {
			t.Errorf("%s: err = %v (%+v)", name, err, f)
		}
		if !strings.Contains(log.text(), c.logClaim) {
			t.Errorf("%s: log = %s", name, log.text())
		}
	}
}

func TestAsk_ASortedFailureIsNotCheckedAgain(t *testing.T) {
	log := &memLog{}
	cfg := testAIConfig
	asked := 0
	m, id, _ := aiSetup(t, &fakeAssistant{err: &AIFailure{Kind: ErrAIModel, Status: 404, Message: "model not found"}}, &cfg,
		WithLogger(log), WithAIDiagnose(func(context.Context) AIDiagnosis { asked++; return AIDiagnosis{OK: true} }))
	_, err := NewService(m).Ask(context.Background(), id, "q")
	var f *AIFailure
	if !errors.As(err, &f) || !errors.Is(err, ErrAIModel) || f.Status != 404 || f.Message != "model not found" {
		t.Fatalf("err = %v (%+v)", err, f)
	}
	if asked != 0 {
		t.Fatal("the provider was checked again")
	}
	if !strings.Contains(log.text(), "404 model not found") {
		t.Fatalf("log = %s", log.text())
	}
}
