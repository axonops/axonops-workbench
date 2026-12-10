package ipc

import (
	"context"
	"errors"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
)

// The AI query mode of a session's editor. The page sends a question in plain
// language and gets CQL back; nothing generated is run here. The provider and
// its API key are read in Go from the AI settings, never from the page.
//
//	cql:ai:ask   {id, question}                -> {ok: true, answer} | {ok: false, error}
//	cql:ai:reply {id, conversationID, reply}   -> the same
//
// answer is {conversationID, cql, explanation, mutating, warnings,
// clarification?: {question, kind, options}, notRelevant}. A failure may
// carry message, the provider's own words with the key taken out. error is a short
// code the page turns into text: not-configured, unavailable, provider,
// provider-auth, provider-model, provider-rate, provider-network,
// provider-request,
// busy, timeout, canceled, session or invalid.
const (
	CQLAIAsk   = "cql:ai:ask"
	CQLAIReply = "cql:ai:reply"

	cqlAIMaxPayload = 8 << 10
)

type cqlAIAskPayload struct {
	ID       string `json:"id"`
	Question string `json:"question"`
}

type cqlAIReplyPayload struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationID"`
	Reply          string `json:"reply"`
}

// cqlAIErrorCode is the code of a failed turn. Unknown failures are
// "provider": the provider's own text stays in Go.
func cqlAIErrorCode(err error) string {
	for _, r := range []struct {
		is   error
		code string
	}{
		{cqlai.ErrAINotConfigured, "not-configured"},
		{cqlai.ErrAIUnavailable, "unavailable"},
		{cqlai.ErrAIAuth, "provider-auth"},
		{cqlai.ErrAIModel, "provider-model"},
		{cqlai.ErrAIRateLimit, "provider-rate"},
		{cqlai.ErrAINetwork, "provider-network"},
		{cqlai.ErrAIRequest, "provider-request"},
		{cqlai.ErrBusy, "busy"},
		{cqlai.ErrTimeout, "timeout"},
		{cqlai.ErrCanceled, "canceled"},
		{context.Canceled, "canceled"},
		{context.DeadlineExceeded, "timeout"},
		{cqlai.ErrNotFound, "session"},
		{cqlai.ErrClosed, "session"},
		{cqlai.ErrInvalidRequest, "invalid"},
	} {
		if errors.Is(err, r.is) {
			return r.code
		}
	}
	return "provider"
}

func cqlAIResult(ans cqlai.AIAnswer, err error) (Result, error) {
	if err != nil {
		v := map[string]any{"ok": false, "error": cqlAIErrorCode(err)}
		// The provider's words, with the key taken out in Go
		var f *cqlai.AIFailure
		if errors.As(err, &f) && f.Message != "" {
			v["message"] = f.Message
		}
		return Result{Value: v}, nil
	}
	return Result{Value: map[string]any{"ok": true, "answer": ans}}, nil
}

func (h *cqlHandlers) aiSpecs() []Entry {
	ask := Spec{
		Channel: CQLAIAsk, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: cqlAIMaxPayload,
		Timeout: cqlExecTimeout, Targets: []string{"cqlai.Service.Ask"},
		Note: "a question in plain language on the session's schema; answers CQL, an explanation, whether it changes data, or a question back. " +
			"Nothing is run. The provider and key are those saved in Settings, read in Go",
	}
	reply := Spec{
		Channel: CQLAIReply, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: cqlAIMaxPayload,
		Timeout: cqlExecTimeout, Targets: []string{"cqlai.Service.Reply"},
		Note: "answers the model's question, or asks a follow-up, in a conversation cql:ai:ask started on the same session",
	}
	return []Entry{Handle(ask, h.aiAsk), Handle(reply, h.aiReply)}
}

func (h *cqlHandlers) aiAsk(ctx context.Context, c Call, p cqlAIAskPayload) (Result, error) {
	if !cqlIDRe.MatchString(p.ID) {
		return Result{}, ErrBadPayload
	}
	s, ok := h.session(c, p.ID)
	if !ok || h.cql == nil {
		return cqlAIResult(cqlai.AIAnswer{}, cqlai.ErrNotFound)
	}
	return cqlAIResult(h.cql.Ask(ctx, s.id, p.Question))
}

func (h *cqlHandlers) aiReply(ctx context.Context, c Call, p cqlAIReplyPayload) (Result, error) {
	if !cqlIDRe.MatchString(p.ID) {
		return Result{}, ErrBadPayload
	}
	s, ok := h.session(c, p.ID)
	if !ok || h.cql == nil {
		return cqlAIResult(cqlai.AIAnswer{}, cqlai.ErrNotFound)
	}
	return cqlAIResult(h.cql.Reply(ctx, s.id, p.ConversationID, p.Reply))
}
