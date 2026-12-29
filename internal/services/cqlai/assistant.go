package cqlai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// AI query mode: a question in plain language is turned into CQL by cqlai's
// pkg/ai, on the session's own schema. Nothing generated is run here; the
// answer goes back to the page, which runs a read itself and asks before it
// runs anything that changes data.
//
// The provider, model, URL and API key come from AIConfigSource, in Go: the
// webview names a session and a question, never a key.

// Errors of the AI query mode. Like the others they carry no provider text.
var (
	// ErrAINotConfigured means no provider is chosen, or the chosen one has
	// no key or URL.
	ErrAINotConfigured = errors.New("cqlai: AI provider not configured")
	// ErrAIUnavailable means the driver cannot answer questions (a build
	// without cqlai).
	ErrAIUnavailable = errors.New("cqlai: AI query mode not available")
	// ErrAIProvider means the provider refused or failed the request (a wrong
	// key, a model it does not have, a network failure).
	ErrAIProvider = errors.New("cqlai: AI provider failed")
	// ErrAIAuth means the provider refused the API key.
	ErrAIAuth = errors.New("cqlai: AI provider refused the key")
	// ErrAIModel means the provider does not have the model, or the URL is
	// not one of its endpoints.
	ErrAIModel = errors.New("cqlai: AI provider has no such model")
	// ErrAIRateLimit means the provider is limiting requests or the quota
	// is used up.
	ErrAIRateLimit = errors.New("cqlai: AI provider rate limit")
	// ErrAINetwork means the provider could not be reached.
	ErrAINetwork = errors.New("cqlai: AI provider unreachable")
	// ErrAIRequest means the provider answers a plain request but refused the
	// one cqlai built (its tools or its prompt).
	ErrAIRequest = errors.New("cqlai: AI provider refused the request")
)

// AIFailure is a failed turn with the provider's own words, the key taken
// out, for the user to act on. Kind is one of the ErrAI sentinels.
type AIFailure struct {
	Kind    error
	Status  int // the provider's HTTP status, 0 when nothing answered
	Message string
}

func (f *AIFailure) Error() string { return f.Kind.Error() }
func (f *AIFailure) Unwrap() error { return f.Kind }

// AIDiagnosis is what a plain request to the provider found: whether it
// answered, and if not the kind of failure (one of the ErrAI sentinels) and
// the provider's message.
type AIDiagnosis struct {
	OK      bool
	Kind    error
	Message string
}

// AIDiagnose sends a plain request to the provider of the saved settings.
type AIDiagnose func(ctx context.Context) AIDiagnosis

// WithAIDiagnose sets how a failed turn is explained. Without it the failure
// is sorted from the error text alone.
func WithAIDiagnose(d AIDiagnose) Option { return func(m *Manager) { m.aiDiagnose = d } }

// AIConfig is what an assistant needs to reach a provider.
type AIConfig struct {
	Provider string
	Model    string
	URL      string
	APIKey   string
	// HTTPClient carries every request to the provider, so the proxy and CA
	// settings of the application apply. Nil uses the SDKs' own.
	HTTPClient *http.Client
}

// AIConfigSource reads the AI settings the user saved. It returns
// ErrAINotConfigured when they cannot reach a provider.
type AIConfigSource func(ctx context.Context) (AIConfig, error)

// WithAIConfig sets where the AI settings are read from. Without it every
// question is refused with ErrAINotConfigured.
func WithAIConfig(src AIConfigSource) Option { return func(m *Manager) { m.aiConfig = src } }

// AIClarification is a question the model asks back. When it offers a choice,
// Kind says what is chosen ("keyspace", "table"...) and Options lists them.
type AIClarification struct {
	Question string   `json:"question"`
	Kind     string   `json:"kind,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// AIAnswer is one turn of a conversation: CQL with an explanation, or a
// clarification. Mutating is true when the CQL would change data or schema.
type AIAnswer struct {
	ConversationID string           `json:"conversationID"`
	CQL            string           `json:"cql"`
	Explanation    string           `json:"explanation"`
	Mutating       bool             `json:"mutating"`
	Warnings       []string         `json:"warnings"`
	Clarification  *AIClarification `json:"clarification,omitempty"`
	NotRelevant    bool             `json:"notRelevant"`
}

// Assistant answers questions on one session. Its turns do not use the
// driver session (the model reads the schema from the assistant's cache);
// only building it and RefreshSchema do.
type Assistant interface {
	Ask(ctx context.Context, question string) (AIAnswer, error)
	Reply(ctx context.Context, conversationID, reply string) (AIAnswer, error)
	RefreshSchema() error
}

// AssistantSession is a Session that can build an Assistant on itself.
type AssistantSession interface {
	NewAssistant(cfg AIConfig) (Assistant, error)
}

const (
	maxQuestionBytes       = 4 << 10
	maxConversationIDBytes = 128
	defaultAITimeout       = 3 * time.Minute
)

// sessionAI is the assistant of one session and the settings it was built
// with. stale is set when DDL ran, so the next turn reads the schema again.
type sessionAI struct {
	mu    sync.Mutex
	cfg   AIConfig
	a     Assistant
	stale bool
}

func (m *Manager) aiTimeout() time.Duration {
	if m.limits.AITimeout > 0 {
		return m.limits.AITimeout
	}
	return defaultAITimeout
}

// assistant returns the session's assistant, building it on first use or
// when the settings changed, and reading the schema again when DDL ran since.
// Building and refreshing use the driver, so they hold the session's gate.
func (m *Manager) assistant(ctx context.Context, ss *session) (Assistant, AIConfig, error) {
	if m.aiConfig == nil {
		return nil, AIConfig{}, ErrAINotConfigured
	}
	cfg, err := m.aiConfig(ctx)
	if err != nil {
		if errors.Is(err, ErrAINotConfigured) {
			return nil, AIConfig{}, ErrAINotConfigured
		}
		return nil, AIConfig{}, public(err)
	}
	if cfg.Provider == "" {
		return nil, AIConfig{}, ErrAINotConfigured
	}
	src, ok := ss.s.(AssistantSession)
	if !ok {
		return nil, AIConfig{}, ErrAIUnavailable
	}
	a, err := m.sessionAssistant(ctx, ss, src, cfg)
	return a, cfg, err
}

func (m *Manager) sessionAssistant(ctx context.Context, ss *session, src AssistantSession, cfg AIConfig) (Assistant, error) {

	ss.ai.mu.Lock()
	defer ss.ai.mu.Unlock()
	if ss.ai.a != nil && ss.ai.cfg == cfg && !ss.ai.stale {
		return ss.ai.a, nil
	}
	if ss.ai.a != nil && ss.ai.cfg == cfg {
		_, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(context.Context) (struct{}, error) {
			return struct{}{}, ss.ai.a.RefreshSchema()
		})
		if err != nil {
			return nil, err
		}
		ss.ai.stale = false
		return ss.ai.a, nil
	}
	a, err := call(m, ctx, ss, m.limits.MetadataTimeout, func(context.Context) (Assistant, error) {
		return src.NewAssistant(cfg)
	})
	if err != nil {
		return nil, err
	}
	ss.ai.cfg, ss.ai.a, ss.ai.stale = cfg, a, false
	return a, nil
}

// markSchemaChanged makes the next question read the schema again.
func (ss *session) markSchemaChanged() {
	ss.ai.mu.Lock()
	ss.ai.stale = true
	ss.ai.mu.Unlock()
}

// changesSchema reports whether a statement is DDL, whatever comments it
// starts with.
func changesSchema(stmt string) bool {
	// The caps are the statement's own size: it was run, so it is not too long.
	st, err := SplitStatements(stmt, SplitLimits{MaxStatements: len(stmt) + 1, MaxStatementBytes: len(stmt) + 1})
	if err != nil || len(st) == 0 {
		return false
	}
	f := strings.Fields(st[0].Text)
	if len(f) == 0 {
		return false
	}
	switch strings.ToUpper(f[0]) {
	case "CREATE", "ALTER", "DROP":
		return true
	}
	return false
}

func validQuestion(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= maxQuestionBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validConversationID(s string) bool {
	if s == "" || len(s) > maxConversationIDBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// aiTurn runs one turn of a conversation under the AI timeout. The turn does
// not hold the session's gate: statements can run while the model thinks.
func (m *Manager) aiTurn(ctx context.Context, id string, turn func(context.Context, Assistant) (AIAnswer, error)) (AIAnswer, error) {
	ss, err := m.get(id)
	if err != nil {
		return AIAnswer{}, err
	}
	a, cfg, err := m.assistant(ctx, ss)
	if err != nil {
		return AIAnswer{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, m.aiTimeout())
	defer cancel()
	ans, err := turn(tctx, a)
	if err != nil {
		if perr := ctx.Err(); perr != nil {
			return AIAnswer{}, perr
		}
		if tctx.Err() != nil {
			return AIAnswer{}, ErrTimeout
		}
		if errors.Is(err, ErrAINotConfigured) {
			return AIAnswer{}, ErrAINotConfigured
		}
		return AIAnswer{}, m.explain(ctx, err, cfg)
	}
	if ans.Warnings == nil {
		ans.Warnings = []string{}
	}
	return ans, nil
}

// Ask starts a conversation on a session with a question in plain language.
func (m *Manager) Ask(ctx context.Context, id, question string) (AIAnswer, error) {
	if !validQuestion(question) {
		return AIAnswer{}, ErrInvalidRequest
	}
	return m.aiTurn(ctx, id, func(c context.Context, a Assistant) (AIAnswer, error) {
		return a.Ask(c, question)
	})
}

// Reply answers a clarification, or asks a follow-up, in a conversation Ask
// started on the same session.
func (m *Manager) Reply(ctx context.Context, id, conversationID, reply string) (AIAnswer, error) {
	if !validConversationID(conversationID) || !validQuestion(reply) {
		return AIAnswer{}, ErrInvalidRequest
	}
	return m.aiTurn(ctx, id, func(c context.Context, a Assistant) (AIAnswer, error) {
		return a.Reply(c, conversationID, reply)
	})
}

// providerStatusRe finds the HTTP status in the SDKs' error text, such as
// `POST "https://...": 404 Not Found {...}`.
var providerStatusRe = regexp.MustCompile(`(?:^|[\s:"])([45]\d\d)\s+[A-Z][A-Za-z]`)

const maxProviderDetail = 500

// providerFailure sorts a failed turn by the provider's HTTP status, and gives
// the provider's text for the log with the key taken out. The text never goes
// to the webview.
func providerFailure(err error, apiKey string) (error, string) {
	text := err.Error()
	if k := strings.TrimSpace(apiKey); len(k) >= 4 {
		text = strings.ReplaceAll(text, k, "[key]")
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxProviderDetail {
		text = text[:maxProviderDetail] + "..."
	}
	failure := ErrAIProvider
	if m := providerStatusRe.FindStringSubmatch(err.Error()); m != nil {
		switch m[1] {
		case "401", "403":
			failure = ErrAIAuth
		case "404":
			failure = ErrAIModel
		case "429":
			failure = ErrAIRateLimit
		}
	}
	return failure, text
}

// explain turns a failed turn into an AIFailure. A plain request to the
// provider tells a refused key, an unknown model or an unreachable endpoint
// from a request the provider refuses for what cqlai put in it.
func (m *Manager) explain(ctx context.Context, err error, cfg AIConfig) error {
	var f *AIFailure
	if !errors.As(err, &f) {
		kind, detail := providerFailure(err, cfg.APIKey)
		f = &AIFailure{Kind: kind, Message: detail}
	}
	detail := f.Message
	if f.Status > 0 {
		detail = fmt.Sprintf("%d %s", f.Status, detail)
	}
	// A failure the provider's answer sorted needs no second request
	if !errors.Is(f.Kind, ErrAIProvider) {
		m.logf(ctx, "cqlai: AI provider request failed: "+f.Kind.Error()+": "+detail)
		return f
	}
	if m.aiDiagnose != nil {
		d := m.aiDiagnose(ctx)
		switch {
		case d.OK:
			f.Kind = ErrAIRequest
			m.logf(ctx, "cqlai: AI provider request failed: "+detail+"; a plain request to the provider succeeds, so it refused the request cqlai built")
		case d.Kind != nil:
			f = &AIFailure{Kind: d.Kind, Message: d.Message}
			m.logf(ctx, "cqlai: AI provider request failed: "+detail+"; a plain request also fails: "+d.Message)
		default:
			m.logf(ctx, "cqlai: AI provider request failed: "+detail)
		}
		return f
	}
	m.logf(ctx, "cqlai: AI provider request failed: "+detail)
	return f
}

// AIProbe reaches a provider without a session: to check a key and a model,
// and to list the models. The real driver provides it.
type AIProbe interface {
	// Check sends one short request without tools. It returns nil, an
	// *AIFailure, ErrAINotConfigured or ErrAIUnavailable.
	Check(ctx context.Context, cfg AIConfig) error
	// Models lists the models the provider offers, with the same errors.
	Models(ctx context.Context, cfg AIConfig) ([]string, error)
}
