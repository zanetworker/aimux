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
	// An entrance that has been running a while: past its restart window, an unknown lease is refused.
	entrance, err := newEntrance(p.handler, leases, testKey, time.Now, time.Now().Add(-EntranceRestartGrace))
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

// through posts a message for session through the entrance, with the lease in its header.
func (p entranceProxy) through(t *testing.T, model, session string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	with := map[string]string{LeaseHeader: p.token}
	for k, v := range headers {
		with[k] = v
	}
	return p.post(t, "/v1/messages?beta=true", message(model, session), with)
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
	if seen[0].Header.Get(LeaseHeader) != "" {
		t.Errorf("the lease went upstream in %s", LeaseHeader)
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
	login := map[string]string{"Authorization": claudeCodesLogin}
	for name, c := range map[string]struct {
		target  string
		headers map[string]string
		lease   []string
	}{
		"no lease":                 {"/v1/messages", login, nil},
		"wrong lease":              {"/v1/messages", login, []string{strings.Repeat("0", 64)}},
		"empty lease":              {"/v1/messages", login, []string{""}},
		"two lease headers":        {"/v1/messages", login, []string{p.token, p.token}},
		"lease in the address":     {"/l/" + p.token + "/v1/messages", login, nil},
		"lease as the login":       {"/v1/messages", map[string]string{"Authorization": "Bearer " + p.token}, nil},
		"proxy key as the address": {"/k/" + testKey + "/v1/messages", login, nil},
	} {
		req := httptest.NewRequest(http.MethodPost, c.target, strings.NewReader(body))
		for k, v := range c.headers {
			req.Header.Set(k, v)
		}
		for _, v := range c.lease {
			req.Header.Add(LeaseHeader, v)
		}
		res := httptest.NewRecorder()
		p.entrance.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized || res.Header().Get("Connection") != "close" {
			t.Errorf("%s: HTTP %d, Connection %q", name, res.Code, res.Header().Get("Connection"))
		}
		if !strings.Contains(res.Body.String(), "aimux spawn --profile") {
			t.Errorf("%s: the refusal does not say what to do: %s", name, res.Body)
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
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", claudeCodesLogin)
		req.Header.Set(LeaseHeader, p.token)
		res := httptest.NewRecorder()
		p.entrance.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", target, res.Code)
		}
	}
	if res := p.through(t, "enmaas:some-model", testSession, map[string]string{"Authorization": claudeCodesLogin}); res.Code != http.StatusForbidden {
		t.Errorf("a named upstream's model: HTTP %d, want 403", res.Code)
	}
	if res := p.post(t, "/v1/messages", `{"model":"enmaas:x","messages":[`, map[string]string{"Authorization": claudeCodesLogin, LeaseHeader: p.token}); res.Code != http.StatusBadRequest {
		t.Errorf("a body that is not a request: HTTP %d, want 400", res.Code)
	}
	p.nothingWentOn(t)
}

// A lease that ends while its request's body is still arriving does not start the call.
func TestEntrance_RechecksTheLeaseAfterTheBody(t *testing.T) {
	p := newEntranceProxy(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages",
		&endsLeaseWhileRead{r: strings.NewReader(message("claude-sonnet-5-5", testSession)), end: func() { p.leases.deleteSession(testSession) }})
	req.Header.Set("Authorization", claudeCodesLogin)
	req.Header.Set(LeaseHeader, p.token)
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

// The lease never leaves the host: on both model routes the upstream gets Claude Code's login and no lease header.
func TestEntrance_LeaseHeaderNeverGoesUpstream(t *testing.T) {
	p := newEntranceProxy(t)
	for _, target := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		res := p.post(t, target, message("claude-sonnet-5-5", testSession), map[string]string{"Authorization": claudeCodesLogin, LeaseHeader: p.token})
		if res.Code/100 != 2 {
			t.Fatalf("%s: HTTP %d %s", target, res.Code, res.Body)
		}
	}
	seen := p.anthropic()
	if len(seen) == 0 {
		t.Fatal("nothing reached the upstream")
	}
	for _, r := range seen {
		if r.Header.Get(LeaseHeader) != "" || r.Header.Get("Authorization") != claudeCodesLogin {
			t.Errorf("%s upstream headers: lease %q, Authorization %q", r.Path, r.Header.Get(LeaseHeader), r.Header.Get("Authorization"))
		}
		for name, values := range r.Header {
			for _, v := range values {
				if strings.Contains(v, p.token) {
					t.Errorf("%s: the lease is in upstream header %s", r.Path, name)
				}
			}
		}
	}
}

// A restarted proxy has no leases. Claude Code gives up at a 401 but retries a 503, so for a short window after
// the entrance starts an unknown lease is "restarting, retry" (503 with Retry-After) while its holder puts it back;
// after the window it is 401. Nothing is let through either way.
func TestEntrance_RestartIsRetryableForAWhile(t *testing.T) {
	p := newTwoEngines(t)
	leases := NewLeases()
	token, _ := NewLeaseToken()
	started := time.Now()
	clock := started
	entrance, err := newEntrance(p.handler, leases, testKey, func() time.Time { return clock }, started)
	if err != nil {
		t.Fatal(err)
	}
	ep := entranceProxy{p, entrance, leases, token}
	login := map[string]string{"Authorization": claudeCodesLogin}

	clock = started.Add(5 * time.Second)
	res := ep.through(t, "claude-sonnet-5-5", testSession, login)
	if res.Code != http.StatusServiceUnavailable || res.Header().Get("Retry-After") == "" {
		t.Fatalf("unknown lease just after a start: HTTP %d, Retry-After %q", res.Code, res.Header().Get("Retry-After"))
	}
	if err := leases.PutAgain(Lease{Session: testSession, Sandbox: "eng-coding", Profile: "coding"}, token, clock); err != nil {
		t.Fatal(err)
	}
	if res := ep.through(t, "claude-sonnet-5-5", testSession, login); res.Code != http.StatusOK {
		t.Fatalf("after the re-put: HTTP %d %s", res.Code, res.Body)
	}
	leases.deleteSession(testSession)
	clock = started.Add(EntranceRestartGrace + time.Second)
	if res := ep.through(t, "claude-sonnet-5-5", testSession, login); res.Code != http.StatusUnauthorized {
		t.Fatalf("unknown lease after the window: HTTP %d", res.Code)
	}
	// A malformed lease is never "restarting".
	clock = started.Add(time.Second)
	if res := ep.post(t, "/v1/messages", message("claude-sonnet-5-5", testSession), map[string]string{"Authorization": claudeCodesLogin, LeaseHeader: "nope"}); res.Code != http.StatusUnauthorized {
		t.Errorf("malformed lease in the window: HTTP %d", res.Code)
	}
}
