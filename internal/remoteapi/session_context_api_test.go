package remoteapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestServer serves api's tailnet routes (Handler).
func newTestServer(t *testing.T, api *API) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(api.Handler([]string{testLogin}, []string{"127.0.0.1"}))
	t.Cleanup(srv.Close)
	return srv
}

// The catalog is a local capability: Wingman over its socket, never a
// device (tailnet) request, never a client whose scope turns it off, and
// never a client claiming to be Wingman through the test seam.
func TestSessionCatalog_CapabilityFromTheSocketOnly(t *testing.T) {
	g := newGateRig(t)
	if code, out, _ := g.do("GET", "/v1/session-context/catalog", ""); code != 200 || out["entries"] == nil {
		t.Fatalf("wingman over its socket: %d %v", code, out)
	}
	// A device request (the tailnet routes), even one the seam calls wingman.
	setClientOf(g.api, func(*http.Request) string { return "wingman" })
	srv := newTestServer(t, g.api)
	resp, out := do(t, srv, "GET", "/v1/session-context/catalog", "")
	if resp.StatusCode != http.StatusForbidden || out["code"] != "attachment_not_allowed" {
		t.Fatalf("tailnet request: %d %v, want 403 attachment_not_allowed", resp.StatusCode, out)
	}
	// Wingman with session_context off.
	w := g.api.Scopes.Clients["wingman"]
	w.SessionContext = false
	g.api.Scopes.Clients["wingman"] = w
	if code, out, _ := g.do("GET", "/v1/session-context/catalog", ""); code != 403 || out["code"] != "attachment_not_allowed" {
		t.Fatalf("capability off: %d %v", code, out)
	}
	code, out, _ := g.ask("page", "k-off", "sc_whatever")
	if code != 403 || out["code"] != "attachment_not_allowed" {
		t.Fatalf("ask with capability off: %d %v", code, out)
	}
	// No service configured: not supported.
	w.SessionContext = true
	g.api.Scopes.Clients["wingman"] = w
	g.api.SessionContext = nil
	if code, out, _ := g.do("GET", "/v1/session-context/catalog", ""); code != 403 || out["code"] != "attachment_not_allowed" {
		t.Fatalf("no service: %d %v", code, out)
	}
}

func TestSessionCatalog_RateLimited(t *testing.T) {
	g := newGateRig(t)
	for i := 0; i < catalogsPerMinute; i++ {
		if code, _, _ := g.do("GET", "/v1/session-context/catalog", ""); code != 200 {
			t.Fatalf("call %d: %d", i, code)
		}
	}
	code, out, _ := g.do("GET", "/v1/session-context/catalog", "")
	if code != http.StatusTooManyRequests || out["code"] != "client_limit" {
		t.Fatalf("over the limit: %d %v", code, out)
	}
}

func TestSessionCatalog_BadLimit(t *testing.T) {
	g := newGateRig(t)
	if code, _, _ := g.do("GET", "/v1/session-context/catalog?limit=abc", ""); code != 400 {
		t.Fatalf("bad limit: %d", code)
	}
}

func TestAttachment_MalformedRefused(t *testing.T) {
	g := newGateRig(t)
	for _, att := range []string{`{"type":"file","ref":"sc_x"}`, `{"type":"session","ref":""}`, `{"type":"session"}`} {
		body := `{"profile":"page","text":"q","url":"https://a.example","attachment":` + att + `}`
		code, out, _ := g.do("POST", "/v1/sessions", body)
		if code != 400 || out["code"] != "bad_request" {
			t.Errorf("%s: %d %v, want 400 bad_request", att, code, out)
		}
	}
	if g.model.n != 0 {
		t.Fatalf("a page session started for a malformed attachment")
	}
}

// A follow-up may carry an attachment only on the client's own page
// session; on a Workspace session it is attachment_mode.
func TestAttachment_FollowUp(t *testing.T) {
	g := newGateRig(t)
	entries := g.catalog()
	code, out, _ := g.ask("work-readonly", "k-w", "")
	if code != 202 {
		t.Fatalf("workspace: %d %v", code, out)
	}
	ws := out["id"].(string)
	ref := entries[0]["ref"].(string)
	code, out, _ = g.do("POST", "/v1/sessions/"+ws+"/messages", `{"text":"q2","attachment":{"type":"session","ref":"`+ref+`"}}`)
	if code != 400 || out["code"] != "attachment_mode" {
		t.Fatalf("workspace follow-up with an attachment: %d %v", code, out)
	}
	code, out, _ = g.ask("page", "k-p", "")
	if code != 202 {
		t.Fatalf("page: %d %v", code, out)
	}
	ps := out["id"].(string)
	// Whichever shared session the ref names, the follow-up either runs or is blocked; never a 5xx.
	code, out, _ = g.do("POST", "/v1/sessions/"+ps+"/messages", `{"text":"q3","key":"f1","attachment":{"type":"session","ref":"`+ref+`"}}`)
	if blocked := code == 422 && out["code"] == "attachment_blocked"; code != 202 && !blocked {
		t.Fatalf("page follow-up with an attachment: %d %v", code, out)
	}
	g.wait(ps)
	if code == 202 {
		prompts := g.model.all()[ps]
		if last := prompts[len(prompts)-1]; !strings.Contains(last, gateHostile) {
			t.Fatalf("follow-up prompt lacks the attachment: %q", last)
		}
	}
}

// An attachment without a profile is refused before a host session
// starts, as an image or prior is.
func TestAttachment_NeedsAProfile(t *testing.T) {
	g := newGateRig(t)
	g.api.Projects = func(context.Context) ([]Project, error) { return []Project{{Path: "/w/app", Name: "app"}}, nil }
	created := 0
	g.api.Create = func(context.Context, string, string) (string, error) { created++; return "host-1", nil }
	setClientOf(g.api, func(*http.Request) string { return "device" })
	srv := newTestServer(t, g.api)
	resp, out := do(t, srv, "POST", "/v1/sessions", `{"cwd":"/w/app","text":"q","attachment":{"type":"session","ref":"sc_x"}}`)
	if resp.StatusCode != 400 || out["code"] != "bad_request" || created != 0 {
		t.Fatalf("%d %v, created %d; want 400 and no session", resp.StatusCode, out, created)
	}
}

// A follow-up may attach only on the caller's own page session, also for
// an unconfined local client (cli) that has the capability.
func TestAttachment_FollowUpOnlyOnOwnSession(t *testing.T) {
	g := newGateRig(t)
	code, out, _ := g.ask("page", "k-p", "")
	if code != 202 {
		t.Fatalf("page: %d %v", code, out)
	}
	ps := out["id"].(string)
	g.wait(ps)
	cli := g.api.Scopes.Clients["cli"]
	cli.SessionContext = true
	g.api.Scopes.Clients["cli"] = cli
	before := len(g.model.all()[ps])
	_, cat := localDo(t, g.api.LocalHandler("cli"), "GET", "/v1/session-context/catalog", "", nil)
	cliRef := cat["entries"].([]any)[0].(map[string]any)["ref"].(string) // cli's own reference
	rec, body := localDo(t, g.api.LocalHandler("cli"), "POST", "/v1/sessions/"+ps+"/messages",
		`{"text":"q","attachment":{"type":"session","ref":"`+cliRef+`"}}`, nil)
	if rec.Code != 404 && rec.Code != 403 {
		t.Fatalf("cli attaching to wingman's session: %d %v", rec.Code, body)
	}
	if len(g.model.all()[ps]) != before {
		t.Fatal("a turn ran on another client's session")
	}
}

// When the flag cannot be recorded, the attachment turn does not run.
func TestAttachment_RefusedWhenTheFlagCannotBeRecorded(t *testing.T) {
	g := newGateRig(t)
	entries := g.catalog()
	code, out, _ := g.ask("page", "k-p", "")
	if code != 202 {
		t.Fatalf("page: %d %v", code, out)
	}
	ps := out["id"].(string)
	g.wait(ps)
	before := len(g.model.all()[ps])
	dir := filepath.Dir(g.store.Path)
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // G302: a directory needs x; read-only on purpose to make saving the flag fail
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: restore the test directory
	// Root ignores the mode: then there is no write failure to test.
	if f, err := os.CreateTemp(dir, "probe"); err == nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		t.Skip("the read-only directory is still writable (running as root)")
	}
	for _, e := range entries {
		var raw string
		code, out, raw = g.do("POST", "/v1/sessions/"+ps+"/messages", `{"text":"q","attachment":{"type":"session","ref":"`+e["ref"].(string)+`"}}`)
		if code == 202 {
			t.Fatalf("an attachment turn ran without its flag: %v", out)
		}
		if strings.Contains(raw, dir) {
			t.Fatalf("the refusal names a local path: %s", raw)
		}
	}
	if len(g.model.all()[ps]) != before {
		t.Fatal("a prompt was sent")
	}
}
