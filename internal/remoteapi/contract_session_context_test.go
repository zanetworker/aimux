package remoteapi

import (
	"net/http"
	"testing"
)

// The @session routes and fields, over Wingman's socket, against the spec.
func TestContract_SessionContext(t *testing.T) {
	g := newGateRig(t)
	local := g.api.LocalHandler("wingman")
	c := newContract(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = LocalHost // as the socket client sends it
		local.ServeHTTP(w, r)
	}))
	expect := func(want, got int, body map[string]any, what string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: %d %v, want %d", what, got, body, want)
		}
	}
	st, body := c.call("GET", "/v1/session-context/catalog?limit=10", "", "")
	expect(200, st, body, "catalog")
	entries := body["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries %v", entries)
	}
	st, body = c.call("GET", "/v1/session-context/catalog?q=queue&limit=5", "", "")
	expect(200, st, body, "catalog search")
	st, body = c.call("GET", "/v1/session-context/catalog?limit=x", "", "")
	expect(400, st, body, "catalog bad limit")

	ask := func(profileName, ref, key string) (int, map[string]any) {
		return c.call("POST", "/v1/sessions", `{"profile":"`+profileName+`","text":"`+gateQuestion+`","key":"`+key+`","url":"https://docs.example/a","attachment":{"type":"session","ref":"`+ref+`"}}`, "")
	}
	st, body = ask("work-readonly", entries[0].(map[string]any)["ref"].(string), "k0")
	expect(400, st, body, "workspace with an attachment")
	if body["code"] != "attachment_mode" {
		t.Fatalf("code %v", body["code"])
	}
	st, body = ask("page", "sc_unknown", "k1")
	expect(410, st, body, "unknown ref")
	var session string
	for i, e := range entries {
		st, body = ask("page", e.(map[string]any)["ref"].(string), "k-"+string(rune('a'+i)))
		switch st {
		case 202:
			session = body["id"].(string)
		case 422:
			if body["code"] != "attachment_blocked" {
				t.Fatalf("blocked code %v", body["code"])
			}
		default:
			t.Fatalf("page with an attachment: %d %v", st, body)
		}
	}
	if session == "" {
		t.Fatal("no attachment turn ran")
	}
	g.wait(session)
	st, body = c.call("POST", "/v1/sessions/"+session+"/messages", `{"text":"more","attachment":{"type":"session","ref":"sc_gone"}}`, "")
	expect(410, st, body, "follow-up with an unknown ref")
	st, body = c.call("GET", "/v1/sessions/"+session, "", "")
	expect(200, st, body, "history")
	if turn := body["turns"].([]any)[0].(map[string]any); turn["attachment"] != true {
		t.Fatalf("turn %v", turn)
	}

	// Any other caller: 403 attachment_not_allowed, and 429 past the limit.
	dev := newContract(t, g.api.Handler([]string{testLogin}, []string{"127.0.0.1"}))
	st, body = dev.call("GET", "/v1/session-context/catalog", "", testLogin)
	expect(403, st, body, "device catalog")
	for i := 0; i < catalogsPerMinute; i++ {
		c.call("GET", "/v1/session-context/catalog?limit=1", "", "")
	}
	st, body = c.call("GET", "/v1/session-context/catalog", "", "")
	expect(429, st, body, "catalog over the limit")
}
