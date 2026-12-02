package modelproxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

const ownerLogin = "owner-login-on-the-host"

// entranceProxy is the proxy behind a sandbox entrance, with one live lease for testSession.
type entranceProxy struct {
	twoEngines
	entrance http.Handler
	token    string
}

func newEntranceProxy(t *testing.T) entranceProxy {
	t.Helper()
	p := newTwoEngines(t)
	leases := NewLeases()
	token := newLease(t, leases, time.Now())
	entrance, err := NewEntrance(p.handler, leases, testKey, func() (string, error) { return ownerLogin, nil })
	if err != nil {
		t.Fatal(err)
	}
	return entranceProxy{p, entrance, token}
}

func (p entranceProxy) through(t *testing.T, model, session string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	inner := p.twoEngines
	inner.handler = p.entrance
	return inner.send(t, "/v1/messages?beta=true", model, session, "hello", headers)
}

// A sandbox's call with its lease reaches Anthropic with the owner's login, never the lease, and the ledger
// records it as the lease's session, in the lease's sandbox.
func TestEntrance_LeaseCallIsAnsweredWithTheOwnersLogin(t *testing.T) {
	p := newEntranceProxy(t)
	res := p.through(t, "claude-sonnet-5-5", testSession, map[string]string{"Authorization": "Bearer " + p.token, "anthropic-beta": "claude-code-20250219"})
	if res.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	seen := p.anthropic()
	if len(seen) != 1 {
		t.Fatalf("Anthropic got %d requests", len(seen))
	}
	if got := seen[0].Header.Get("Authorization"); got != "Bearer "+ownerLogin {
		t.Errorf("upstream Authorization %q, want the owner's login", got)
	}
	if beta := seen[0].Header.Get("anthropic-beta"); !strings.Contains(beta, "oauth-2025-04-20") || !strings.Contains(beta, "claude-code-20250219") {
		t.Errorf("upstream anthropic-beta %q, want the caller's betas and oauth", beta)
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
	if session == nil || session.Place != ledger.PlaceSandbox || session.Sandbox != "eng-coding" {
		t.Fatalf("session line %+v, want place sandbox in eng-coding", session)
	}
}

// Without a live lease nothing is forwarded or recorded, and the connection is closed: not the proxy key, not a
// login of the caller's own, not a wrong or empty token.
func TestEntrance_RefusesWithoutALease(t *testing.T) {
	p := newEntranceProxy(t)
	for name, headers := range map[string]map[string]string{
		"nothing":      {},
		"proxy key":    {"x-api-key": testKey},
		"own login":    {"Authorization": "Bearer the-callers-login"},
		"wrong lease":  {"Authorization": "Bearer " + strings.Repeat("0", 64)},
		"empty bearer": {"Authorization": "Bearer "},
	} {
		res := p.through(t, "claude-sonnet-5-5", testSession, headers)
		if res.Code != http.StatusUnauthorized || res.Header().Get("Connection") != "close" {
			t.Errorf("%s: HTTP %d, Connection %q", name, res.Code, res.Header().Get("Connection"))
		}
	}
	if len(p.anthropic()) != 0 || p.codexStarted() || len(p.allLines(t)) != 0 {
		t.Errorf("a refused call went on: Anthropic %d, Codex %v, lines %d", len(p.anthropic()), p.codexStarted(), len(p.allLines(t)))
	}
}

// A lease speaks for its own session only: a request naming another session is refused.
func TestEntrance_RefusesAnotherSession(t *testing.T) {
	p := newEntranceProxy(t)
	res := p.through(t, "claude-sonnet-5-5", "11111111-2222-4333-8444-555555555555", map[string]string{"Authorization": "Bearer " + p.token})
	if res.Code != http.StatusForbidden {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body)
	}
	if len(p.anthropic()) != 0 || len(p.allLines(t)) != 0 {
		t.Error("a call for another session went on")
	}
}

// A Codex model is answered by Codex: the entrance carries the proxy key inside, the sandbox never holds it.
func TestEntrance_CodexModel(t *testing.T) {
	p := newEntranceProxy(t)
	res := p.through(t, "codex:gpt-6.2-sol", testSession, map[string]string{"x-api-key": p.token})
	if res.Code != http.StatusOK || !p.codexStarted() || len(p.anthropic()) != 0 {
		t.Fatalf("HTTP %d, Codex %v, Anthropic %d: %s", res.Code, p.codexStarted(), len(p.anthropic()), res.Body)
	}
}

// An entrance cannot be built without a proxy key or a login: it would run open or forward with nothing.
func TestEntrance_NeedsAKeyAndALogin(t *testing.T) {
	if _, err := NewEntrance(http.NotFoundHandler(), NewLeases(), "", func() (string, error) { return ownerLogin, nil }); err == nil {
		t.Error("an entrance with no proxy key was built")
	}
	if _, err := NewEntrance(http.NotFoundHandler(), nil, testKey, func() (string, error) { return ownerLogin, nil }); err == nil {
		t.Error("an entrance with no leases was built")
	}
	if _, err := NewEntrance(http.NotFoundHandler(), NewLeases(), testKey, nil); err == nil {
		t.Error("an entrance with no login was built")
	}
}

// Only the model routes are open, and only plain Claude models and codex: models: a lease never reaches another
// route of the proxy, nor a named upstream the launcher did not grant.
func TestEntrance_OnlyModelRoutesAndEngines(t *testing.T) {
	p := newEntranceProxy(t)
	for _, target := range []string{"/v1/models", "/api/oauth/profile", "/v1/complete"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+p.token)
		res := httptest.NewRecorder()
		p.entrance.ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", target, res.Code)
		}
	}
	res := p.through(t, "enmaas:some-model", testSession, map[string]string{"Authorization": "Bearer " + p.token})
	if res.Code != http.StatusForbidden {
		t.Errorf("a named upstream's model: HTTP %d, want 403", res.Code)
	}
	if len(p.anthropic()) != 0 || p.codexStarted() || len(p.allLines(t)) != 0 {
		t.Error("a refused route or engine went on")
	}
}

// A session header that names another session is refused, even when the body names the lease's.
func TestEntrance_RefusesAConflictingSessionHeader(t *testing.T) {
	p := newEntranceProxy(t)
	res := p.through(t, "claude-sonnet-5-5", testSession, map[string]string{"Authorization": "Bearer " + p.token, sessionHeader: "11111111-2222-4333-8444-555555555555"})
	if res.Code != http.StatusForbidden {
		t.Fatalf("HTTP %d", res.Code)
	}
}

// A Codex model needs no Claude login: an unreadable login stops only the calls that need it.
func TestEntrance_CodexWithoutALogin(t *testing.T) {
	p := newTwoEngines(t)
	leases := NewLeases()
	token := newLease(t, leases, time.Now())
	entrance, err := NewEntrance(p.handler, leases, testKey, func() (string, error) { return "", errors.New("locked") })
	if err != nil {
		t.Fatal(err)
	}
	p.handler = entrance
	if res := p.send(t, "/v1/messages", "codex:gpt-6.2-sol", testSession, "hello", map[string]string{"Authorization": "Bearer " + token}); res.Code != http.StatusOK {
		t.Errorf("codex with no login: HTTP %d %s", res.Code, res.Body)
	}
	if res := p.send(t, "/v1/messages", "claude-sonnet-5-5", testSession, "hello", map[string]string{"Authorization": "Bearer " + token}); res.Code != http.StatusServiceUnavailable {
		t.Errorf("claude with no login: HTTP %d", res.Code)
	}
}

// A lease that ends while its request's body is still arriving does not start the call.
func TestEntrance_RechecksTheLeaseAfterTheBody(t *testing.T) {
	p := newTwoEngines(t)
	leases := NewLeases()
	token := newLease(t, leases, time.Now())
	entrance, _ := NewEntrance(p.handler, leases, testKey, func() (string, error) { return ownerLogin, nil })
	body := `{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"hello"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", &endsLeaseWhileRead{r: strings.NewReader(body), end: func() { leases.Delete(testSession) }})
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	entrance.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized || len(p.anthropic()) != 0 {
		t.Fatalf("HTTP %d, Anthropic %d", res.Code, len(p.anthropic()))
	}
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

// A caller that names no session in its body (the harness's side work) still has its sandbox and profile
// recorded, from the lease.
func TestEntrance_SideWorkIsRecordedAsTheSandbox(t *testing.T) {
	p := newEntranceProxy(t)
	if res := p.through(t, "claude-sonnet-5-5", "", map[string]string{"Authorization": "Bearer " + p.token}); res.Code != http.StatusOK {
		t.Fatalf("HTTP %d %s", res.Code, res.Body)
	}
	var session *ledger.Line
	for _, l := range p.allLines(t) {
		if l.Kind == ledger.KindSession {
			session = &l
		}
	}
	if session == nil || session.Session != testSession || session.Place != ledger.PlaceSandbox || session.Sandbox != "eng-coding" || session.Profile != "coding" {
		t.Fatalf("session line %+v", session)
	}
}

// A body that is not a request is refused before anything is added to it: what a later reader of it might take
// for a model must not decide which credential it carries.
func TestEntrance_RefusesABodyThatIsNotARequest(t *testing.T) {
	p := newEntranceProxy(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"enmaas:x","messages":[`))
	req.Header.Set("Authorization", "Bearer "+p.token)
	res := httptest.NewRecorder()
	p.entrance.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest || len(p.anthropic()) != 0 || p.codexStarted() {
		t.Fatalf("HTTP %d, Anthropic %d, Codex %v", res.Code, len(p.anthropic()), p.codexStarted())
	}
}
