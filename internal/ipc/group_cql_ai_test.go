package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
)

// aiRig is a CQL rig with one open session the page calls "proc1".
func aiRig(t *testing.T) *cqlRig {
	t.Helper()
	r := newCQLRig(t, nil)
	r.h.sessions[cqlKey{WindowMain, "proc1"}] = &cqlSession{id: "cqlai-session-1"}
	return r
}

func (r *cqlRig) invoke(t *testing.T, channel, payload string) map[string]any {
	t.Helper()
	v, err := r.svc.Invoke(context.Background(), channel, json.RawMessage(payload))
	if err != nil {
		t.Fatalf("%s: %v", channel, err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(asJSON(t, v)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCQLAI_AskReachesTheSessionAndAnswers(t *testing.T) {
	r := aiRig(t)
	r.cql.aiAnswer = cqlai.AIAnswer{
		ConversationID: "conv-1", CQL: "SELECT * FROM shop.orders LIMIT 10;", Explanation: "ten orders",
		Warnings: []string{}, Clarification: &cqlai.AIClarification{Question: "which table?", Kind: "table", Options: []string{"orders", "orders_by_day"}},
	}
	out := r.invoke(t, CQLAIAsk, `{"id":"proc1","question":"ten orders"}`)
	if out["ok"] != true {
		t.Fatalf("answer = %v", out)
	}
	ans := out["answer"].(map[string]any)
	if ans["cql"] != "SELECT * FROM shop.orders LIMIT 10;" || ans["conversationID"] != "conv-1" {
		t.Fatalf("answer = %v", ans)
	}
	if c := ans["clarification"].(map[string]any); c["kind"] != "table" || len(c["options"].([]any)) != 2 {
		t.Fatalf("clarification = %v", c)
	}
	if want := [][3]string{{"cqlai-session-1", "", "ten orders"}}; !reflect.DeepEqual(r.cql.aiCalls, want) {
		t.Fatalf("calls = %v", r.cql.aiCalls)
	}
}

func TestCQLAI_ReplyCarriesTheConversation(t *testing.T) {
	r := aiRig(t)
	r.invoke(t, CQLAIReply, `{"id":"proc1","conversationID":"conv-1","reply":"orders"}`)
	if want := [][3]string{{"cqlai-session-1", "conv-1", "orders"}}; !reflect.DeepEqual(r.cql.aiCalls, want) {
		t.Fatalf("calls = %v", r.cql.aiCalls)
	}
}

func TestCQLAI_FailuresAreCodes(t *testing.T) {
	for err, code := range map[error]string{
		cqlai.ErrAINotConfigured:                   "not-configured",
		cqlai.ErrAIUnavailable:                     "unavailable",
		cqlai.ErrAIProvider:                        "provider",
		cqlai.ErrAIAuth:                            "provider-auth",
		cqlai.ErrAIModel:                           "provider-model",
		cqlai.ErrAIRateLimit:                       "provider-rate",
		cqlai.ErrBusy:                              "busy",
		cqlai.ErrTimeout:                           "timeout",
		cqlai.ErrNotFound:                          "session",
		cqlai.ErrInvalidRequest:                    "invalid",
		errors.New("401 key sk-ant-1 was refused"): "provider",
	} {
		r := aiRig(t)
		r.cql.aiErr = err
		out := r.invoke(t, CQLAIAsk, `{"id":"proc1","question":"q"}`)
		if out["ok"] != false || out["error"] != code {
			t.Errorf("%v: answer = %v, want %s", err, out, code)
		}
		if strings.Contains(asJSON(t, out), "sk-ant") {
			t.Errorf("%v: the answer carries the error text", err)
		}
	}
}

func TestCQLAI_UnknownSessionIsAnAnswerNotACall(t *testing.T) {
	r := aiRig(t)
	out := r.invoke(t, CQLAIAsk, `{"id":"other","question":"q"}`)
	if out["ok"] != false || out["error"] != "session" {
		t.Fatalf("answer = %v", out)
	}
	if len(r.cql.aiCalls) != 0 {
		t.Fatal("the service was called")
	}
}

func TestCQLAI_AnotherWindowCannotReachTheSession(t *testing.T) {
	r := aiRig(t)
	r.h.sessions[cqlKey{"webview-1", "proc2"}] = &cqlSession{id: "other-window-session"}
	out := r.invoke(t, CQLAIAsk, `{"id":"proc2","question":"q"}`)
	if out["error"] != "session" || len(r.cql.aiCalls) != 0 {
		t.Fatalf("answer = %v, calls = %v", out, r.cql.aiCalls)
	}
}

func TestCQLAI_BadIDIsABadPayload(t *testing.T) {
	r := aiRig(t)
	for _, c := range []struct{ channel, body string }{
		{CQLAIAsk, `{"id":"../x","question":"q"}`},
		{CQLAIReply, `{"id":"","conversationID":"conv-1","reply":"r"}`},
	} {
		if _, err := r.svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", c.channel, err)
		}
	}
}

func TestCQLAI_OnlyTheMainWindow(t *testing.T) {
	r := aiRig(t)
	svc := serviceOf(t, WindowIntro, r.h.entries())
	for _, ch := range []string{CQLAIAsk, CQLAIReply} {
		if _, err := svc.Invoke(context.Background(), ch, json.RawMessage(`{"id":"proc1","question":"q","conversationID":"c","reply":"r"}`)); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s: %v", ch, err)
		}
	}
}

func TestCQLAI_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range (&cqlHandlers{}).aiSpecs() {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"cqlai": reflect.TypeFor[*cqlai.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
}

func TestCQLAI_ProviderWordsReachThePage(t *testing.T) {
	r := aiRig(t)
	r.cql.aiErr = &cqlai.AIFailure{Kind: cqlai.ErrAIAuth, Message: "API key not valid. Please pass a valid API key."}
	out := r.invoke(t, CQLAIAsk, `{"id":"proc1","question":"q"}`)
	if out["error"] != "provider-auth" || out["message"] != "API key not valid. Please pass a valid API key." {
		t.Fatalf("answer = %v", out)
	}
}
