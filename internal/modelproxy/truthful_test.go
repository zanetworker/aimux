package modelproxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/ledger"
)

// A session's main conversation that names a Claude model, from a shell whose only credential is the proxy key,
// cannot be answered by Claude. It was answered by the default Codex model under the Claude name: the owner chose
// Fable in /model and got Codex for two days. It is refused now, with what to do, and nothing reaches an engine.
func TestMainConversation_IsNeverAnsweredByAnotherModelThanItNamed(t *testing.T) {
	for _, model := range []string{"claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5[1m]", "gpt-6.2-sol"} {
		p := newLedgerProxy(t)
		res := mainCall(t, p, model, "0b61f1d5-main-session")
		if res.Code != 400 {
			t.Fatalf("%s: HTTP %d %s, want a refusal", model, res.Code, res.Body)
		}
		body := res.Body.String()
		shown := model
		if strings.Contains(model, "[") {
			shown = "the model this session names" // not a plain model name: it is not repeated back
		}
		for _, want := range []string{"invalid_request_error", shown, "not answered by another model", "/model", "codex:" + defaultModel, "aimux model proxy env", "aimux engine list"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the refusal lacks %q: %s", model, want, body)
			}
		}
		if lines := p.lines(t); len(lines) != 0 {
			t.Errorf("%s: a refused request wrote %d ledger lines", model, len(lines))
		}
	}
}

// mainCall posts what a session's main conversation posts: its session id in the body, and the tools it offers.
func mainCall(t *testing.T, p ledgerProxy, model, session string) *httptest.ResponseRecorder {
	t.Helper()
	id, _ := json.Marshal(map[string]string{"session_id": session})
	raw, _ := json.Marshal(map[string]any{
		"model": model, "messages": []conversationMessage{conversation("user", `"hello"`)},
		"metadata": map[string]string{"user_id": string(id)},
		"tools":    []map[string]any{{"name": "Bash", "description": "run a command", "input_schema": map[string]any{"type": "object"}}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(string(raw)))
	req.Header.Set("x-api-key", testKey)
	res := httptest.NewRecorder()
	p.handler.ServeHTTP(res, req)
	return res
}

// The model that answers is the model the answer names, whatever name the request used: a transcript and a status
// line built from answers then cannot say Claude for what Codex wrote.
func TestCodexAnswers_NameTheModelThatAnswered(t *testing.T) {
	p := newLedgerProxy(t)
	// The harness's own side work (no session in its body) and a subagent's call may still name a Claude model
	// in a shell that has only the proxy key; Codex answers them, and says so.
	for name, c := range map[string]struct {
		session string
		headers map[string]string
	}{
		"background":          {"", nil},
		"the session's title": {"0b61f1d5-main-session", nil}, // names the session, offers no tools
		"subagent":            {"", map[string]string{agentHeader: "a5cc4826e23", sessionHeader: "0b61f1d5-main-session"}},
	} {
		res := p.call(t, "claude-haiku-5-5", c.session, "hello", c.headers)
		var answer struct {
			Model string `json:"model"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &answer) != nil || answer.Model != "codex:"+defaultModel {
			t.Errorf("%s: HTTP %d, answer names %q, want codex:%s", name, res.Code, answer.Model, defaultModel)
		}
	}
	// A main conversation that names the Codex model is answered, and gets that name back, as before.
	res := mainCall(t, p, "codex:"+defaultModel, "0b61f1d5-main-session")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"model":"codex:`+defaultModel+`"`) {
		t.Errorf("a codex request: HTTP %d %s", res.Code, res.Body)
	}
	// The ledger keeps both names for the calls that were answered: what was asked and what answered.
	var asked []string
	for _, l := range p.lines(t) {
		if l.Kind == ledger.KindModelCall {
			asked = append(asked, l.RequestModel+">"+l.ResponseModel)
			// What another model answered is never recorded as a main conversation's call: the check that main
			// conversations got the model they named must not count the harness's own title for the session.
			if l.RequestModel != l.ResponseModel && (l.Role == RoleMain || !l.Side) {
				t.Errorf("a call answered by another model is recorded as %q, side %v", l.Role, l.Side)
			}
		}
	}
	want := "claude-haiku-5-5>codex:" + defaultModel
	if len(asked) != 4 || asked[0] != want || asked[1] != want || asked[2] != want || asked[3] != "codex:"+defaultModel+">codex:"+defaultModel {
		t.Errorf("ledger: %v", asked)
	}
}
