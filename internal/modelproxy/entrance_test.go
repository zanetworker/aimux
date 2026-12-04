package modelproxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// claudeCodesLogin is the login Claude Code in the sandbox sends itself: its own setup-token.
const claudeCodesLogin = "Bearer claude-codes-own-login"

// entranceProxy is the proxy behind a sandbox entrance, with one live lease for testSession.
type entranceProxy struct {
	twoEngines
	entrance http.Handler
	leases   *Leases
	token    string
}

func newEntranceProxy(t *testing.T) entranceProxy {
	t.Helper()
	p := newTwoEngines(t)
	leases := NewLeases()
	token := newLease(t, leases, time.Now())
	entrance, err := NewEntrance(p.handler, leases, testKey)
	if err != nil {
		t.Fatal(err)
	}
	return entranceProxy{p, entrance, leases, token}
}

// post sends a Messages request to target through the entrance.
func (p entranceProxy) post(t *testing.T, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res := httptest.NewRecorder()
	p.entrance.ServeHTTP(res, req)
	return res
}

// message is a Messages request naming model and, when set, session in its metadata.
func message(model, session string) string {
	body := map[string]any{"model": model, "messages": []conversationMessage{conversation("user", `"hello"`)}}
	if session != "" {
		id, _ := json.Marshal(map[string]string{"session_id": session})
		body["metadata"] = map[string]string{"user_id": string(id)}
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

// through posts a message for session through the entrance, with the lease in the address.
func (p entranceProxy) through(t *testing.T, model, session string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return p.post(t, "/l/"+p.token+"/v1/messages?beta=true", message(model, session), headers)
}

func (p entranceProxy) nothingWentOn(t *testing.T) {
	t.Helper()
	if len(p.anthropic()) != 0 || p.codexStarted() || len(p.allLines(t)) != 0 {
		t.Errorf("a refused call went on: Anthropic %d, Codex %v, lines %d", len(p.anthropic()), p.codexStarted(), len(p.allLines(t)))
	}
}

// Claude Code's own login reaches Anthropic untouched: the entrance adds no credential and swaps none, and the
// lease in the address goes no further than the entrance. The ledger records the call as the lease's session,
// in the lease's sandbox.
func TestEntrance_PassesClaudeCodesOwnLoginThrough(t *testing.T) {
	p := newEntranceProxy(t)
	res := p.through(t, "claude-sonnet-5-5", testSession, map[string]string{"Authorization": claudeCodesLogin, "anthropic-beta": "claude-code-20250219,oauth-2025-04-20"})
	if res.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	seen := p.anthropic()
	if len(seen) != 1 {
		t.Fatalf("Anthropic got %d requests", len(seen))
	}
	if got := seen[0].Header.Get("Authorization"); got != claudeCodesLogin {
		t.Errorf("upstream Authorization %q, want Claude Code's own, untouched", got)
	}
	if got := seen[0].Header.Get("anthropic-beta"); got != "claude-code-20250219,oauth-2025-04-20" {
		t.Errorf("upstream anthropic-beta %q, want it untouched", got)
	}
	if strings.Contains(seen[0].Path, p.token) {
		t.Errorf("the lease went upstream in the path %q", seen[0].Path)
	}
	for name, values := range seen[0].Header {
		for _, v := range values {
			if strings.Contains(v, p.token) || strings.Contains(v, testKey) {
				t.Errorf("upstream header %s carries the lease or the proxy key", name)
			}
		}
	}
	var call, session *ledger.Line
	for _, l := range p.allLines(t) {
		switch l.Kind {
		case ledger.KindModelCall:
			call = &l
		case ledger.KindSession:
			session = &l
		}
	}
	if call == nil || call.Session != testSession {
		t.Fatalf("model call line %+v", call)
	}
	if session == nil || session.Place != ledger.PlaceSandbox || session.Sandbox != "eng-coding" || session.Profile != "coding" {
		t.Fatalf("session line %+v, want place sandbox in eng-coding, profile coding", session)
	}
}

// A Claude model needs Claude Code's own login: without one the entrance refuses, rather than letting the call
// fall to another engine or adding a login of its own.
func TestEntrance_AClaudeModelNeedsItsOwnLogin(t *testing.T) {
	p := newEntranceProxy(t)
	for name, headers := range map[string]map[string]string{
		"no login":     {},
		"x-api-key":    {"x-api-key": "something"},
		"empty bearer": {"Authorization": "Bearer "},
		"basic auth":   {"Authorization": "Basic dXNlcjpwYXNz"},
		"proxy key":    {"Authorization": "Bearer " + testKey},
	} {
		if res := p.through(t, "claude-sonnet-5-5", testSession, headers); res.Code != http.StatusUnauthorized {
			t.Errorf("%s: HTTP %d, want 401", name, res.Code)
		}
	}
	p.nothingWentOn(t)
}

// Without a live lease in the address nothing is forwarded or recorded, and the connection is closed: a lease
// sent as a header, the proxy key, a wrong or empty token, or no prefix at all.
func TestEntrance_RefusesWithoutALease(t *testing.T) {
	p := newEntranceProxy(t)
	body := message("claude-sonnet-5-5", testSession)
	for name, c := range map[string]struct {
		target  string
		headers map[string]string
	}{
		"no prefix":         {"/v1/messages", map[string]string{"Authorization": claudeCodesLogin}},
		"lease as a header": {"/v1/messages", map[string]string{"Authorization": "Bearer " + p.token}},
		"proxy key prefix":  {"/k/" + testKey + "/v1/messages", map[string]string{"Authorization": claudeCodesLogin}},
		"wrong lease":       {"/l/" + strings.Repeat("0", 64) + "/v1/messages", map[string]string{"Authorization": claudeCodesLogin}},
		"empty lease":       {"/l//v1/messages", map[string]string{"Authorization": claudeCodesLogin}},
		"escaped prefix":    {"/l%2F" + p.token + "/v1/messages", map[string]string{"Authorization": claudeCodesLogin}},
	} {
		res := p.post(t, c.target, body, c.headers)
		if res.Code != http.StatusUnauthorized || res.Header().Get("Connection") != "close" {
			t.Errorf("%s: HTTP %d, Connection %q", name, res.Code, res.Header().Get("Connection"))
		}
	}
	p.nothingWentOn(t)
}

// A lease speaks for its own session only, in the body or in the session header.
func TestEntrance_RefusesAnotherSession(t *testing.T) {
	p := newEntranceProxy(t)
	other := "11111111-2222-4333-8444-555555555555"
	if res := p.through(t, "claude-sonnet-5-5", other, map[string]string{"Authorization": claudeCodesLogin}); res.Code != http.StatusForbidden {
		t.Errorf("another session in the body: HTTP %d", res.Code)
	}
	if res := p.through(t, "claude-sonnet-5-5", testSession, map[string]string{"Authorization": claudeCodesLogin, sessionHeader: other}); res.Code != http.StatusForbidden {
		t.Errorf("another session in the header: HTTP %d", res.Code)
	}
	p.nothingWentOn(t)
}

// A codex: model is answered by the Codex on this machine: the entrance carries the proxy key inside, so the
// sandbox holds no OpenAI credential and needs no Claude login for it.
func TestEntrance_CodexModel(t *testing.T) {
	p := newEntranceProxy(t)
	res := p.through(t, "codex:gpt-6.2-sol", testSession, nil)
	if res.Code != http.StatusOK || !p.codexStarted() || len(p.anthropic()) != 0 {
		t.Fatalf("HTTP %d, Codex %v, Anthropic %d: %s", res.Code, p.codexStarted(), len(p.anthropic()), res.Body)
	}
}

// Only the model routes are open, and only Claude models and codex: models: a lease never reaches another route
// of the proxy, nor a named upstream the launcher did not grant. A body that is not a request is refused.
func TestEntrance_OnlyModelRoutesAndEngines(t *testing.T) {
	p := newEntranceProxy(t)
	for _, target := range []string{"/v1/models", "/api/oauth/profile", "/v1/complete", "/health"} {
		req := httptest.NewRequest(http.MethodGet, "/l/"+p.token+target, nil)
		req.Header.Set("Authorization", claudeCodesLogin)
		res := httptest.NewRecorder()
		p.entrance.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", target, res.Code)
		}
	}
	if res := p.through(t, "enmaas:some-model", testSession, map[string]string{"Authorization": claudeCodesLogin}); res.Code != http.StatusForbidden {
		t.Errorf("a named upstream's model: HTTP %d, want 403", res.Code)
	}
	if res := p.post(t, "/l/"+p.token+"/v1/messages", `{"model":"enmaas:x","messages":[`, map[string]string{"Authorization": claudeCodesLogin}); res.Code != http.StatusBadRequest {
		t.Errorf("a body that is not a request: HTTP %d, want 400", res.Code)
	}
	p.nothingWentOn(t)
}

// A lease that ends while its request's body is still arriving does not start the call.
func TestEntrance_RechecksTheLeaseAfterTheBody(t *testing.T) {
	p := newEntranceProxy(t)
	req := httptest.NewRequest(http.MethodPost, "/l/"+p.token+"/v1/messages",
		&endsLeaseWhileRead{r: strings.NewReader(message("claude-sonnet-5-5", testSession)), end: func() { p.leases.deleteSession(testSession) }})
	req.Header.Set("Authorization", claudeCodesLogin)
	res := httptest.NewRecorder()
	p.entrance.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("HTTP %d", res.Code)
	}
	p.nothingWentOn(t)
}

// endsLeaseWhileRead runs end once the body has been read to its end.
type endsLeaseWhileRead struct {
	r   io.Reader
	end func()
}

func (e *endsLeaseWhileRead) Read(b []byte) (int, error) {
	n, err := e.r.Read(b)
	if err == io.EOF && e.end != nil {
		e.end()
		e.end = nil
	}
	return n, err
}

// A call with no session of its own (the harness's side work) is still recorded as the lease's sandbox.
func TestEntrance_SideWorkIsRecordedAsTheSandbox(t *testing.T) {
	p := newEntranceProxy(t)
	if res := p.through(t, "claude-sonnet-5-5", "", map[string]string{"Authorization": claudeCodesLogin}); res.Code != http.StatusOK {
		t.Fatalf("HTTP %d %s", res.Code, res.Body)
	}
	var session *ledger.Line
	for _, l := range p.allLines(t) {
		if l.Kind == ledger.KindSession {
			session = &l
		}
	}
	if session == nil || session.Session != testSession || session.Place != ledger.PlaceSandbox || session.Sandbox != "eng-coding" {
		t.Fatalf("session line %+v", session)
	}
}

// An entrance cannot be built without a proxy key or a lease table.
func TestEntrance_NeedsAKeyAndLeases(t *testing.T) {
	if _, err := NewEntrance(http.NotFoundHandler(), NewLeases(), ""); err == nil {
		t.Error("an entrance with no proxy key was built")
	}
	if _, err := NewEntrance(http.NotFoundHandler(), nil, testKey); err == nil {
		t.Error("an entrance with no leases was built")
	}
}
