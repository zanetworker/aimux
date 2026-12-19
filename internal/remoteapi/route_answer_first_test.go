package remoteapi

import (
	"os"
	"testing"
)

func unsureDecision() *fakeDecision {
	return &fakeDecision{choice: "web", confidence: 0.05, probs: map[string]float64{"page": 0.3, "web": 0.36, "workspace": 0.34}}
}

// run tells the client to answer without asking: always for a decided
// route, and for an undecided one only when Page is the suggestion.
func TestRoute_RunWhenPageIsTheSuggestion(t *testing.T) {
	r, _ := routeRig(t, unsureDecision())
	r.serve()
	_, out := r.do("POST", "/v1/route", `{"text":"what does this say?","facts":{"pageReadable":true,"usePage":true}}`)
	if out["decided"] != false || out["mode"] != "page" || out["run"] != true {
		t.Fatalf("unsure with a readable page: %v", out)
	}
	_, out = r.do("POST", "/v1/route", `{"text":"what does this say?","facts":{"pageReadable":false}}`)
	if out["decided"] != false || out["mode"] == "page" || out["run"] != false {
		t.Fatalf("unsure with tools only: %v", out)
	}
	pageFirst := &fakeDecision{choice: "page", confidence: 0.05, probs: map[string]float64{"page": 0.4, "web": 0.3, "workspace": 0.3}}
	r3, _ := routeRig(t, pageFirst)
	r3.serve()
	_, out = r3.do("POST", "/v1/route", `{"text":"what does this say?","facts":{"pageReadable":true,"usePage":false}}`)
	if out["decided"] != false || out["mode"] != "page" || out["run"] != false {
		t.Fatalf("unsure, page suggested but not attached: %v", out)
	}
	r2, _ := routeRig(t, webDecision())
	r2.serve()
	_, out = r2.do("POST", "/v1/route", `{"text":"latest Go release?","facts":{"pageReadable":true}}`)
	if out["decided"] != true || out["run"] != true {
		t.Fatalf("decided: %v", out)
	}
}

// POST /v1/route/label records a thumbs up or down for a routed answer;
// an unknown decision is 404, a bad body 400.
func TestRouteLabel(t *testing.T) {
	r, logPath := routeRig(t, webDecision())
	r.serve()
	_, out := r.do("POST", "/v1/route", `{"text":"latest Go release?","facts":{"pageReadable":true}}`)
	id, _ := out["decisionId"].(string)
	resp, out := r.do("POST", "/v1/route/label", `{"decisionId":"`+id+`","label":"down","mode":"web"}`)
	if resp.StatusCode != 204 {
		t.Fatalf("label: %d %v", resp.StatusCode, out)
	}
	var got map[string]any
	for _, l := range allLines(t, logPath) {
		if l["label"] != nil {
			got = l
		}
	}
	if got == nil || got["id"] != id || got["label"] != "down" || got["client"] != "wingman" || got["mode"] != "web" {
		t.Fatalf("label line %v", got)
	}
	if resp, out := r.do("POST", "/v1/route/label", `{"decisionId":"dec_made_up","label":"up"}`); resp.StatusCode != 404 || out["code"] != "unknown_decision" {
		t.Fatalf("unknown: %d %v", resp.StatusCode, out)
	}
	for _, body := range []string{`{"decisionId":"` + id + `","label":"meh"}`, `{"label":"up"}`, `{"decisionId":"` + id + `","label":"up","text":"q"}`, `{"decisionId":"` + id + `","label":"up","mode":"sneaky"}`} {
		if resp, out := r.do("POST", "/v1/route/label", body); resp.StatusCode != 400 {
			t.Fatalf("%s: %d %v", body, resp.StatusCode, out)
		}
	}
}

// routed.how says how the session's mode was reached; the feedback line
// records it. An unknown how is left out.
func TestNewSession_RoutedHowRecorded(t *testing.T) {
	r, logPath := routeRig(t, unsureDecision())
	r.serve()
	_, out := r.do("POST", "/v1/route", `{"text":"what does this say?","facts":{"pageReadable":true,"usePage":true}}`)
	id, _ := out["decisionId"].(string)
	resp, out := r.do("POST", "/v1/sessions", `{"profile":"page","text":"what does this say?","url":"https://a.example/1","routed":{"decisionId":"`+id+`","mode":"page","source":"model","how":"unsure"}}`)
	if resp.StatusCode != 202 {
		t.Fatalf("%d %v", resp.StatusCode, out)
	}
	r.idle(out["id"].(string))
	_, out = r.do("POST", "/v1/route", `{"text":"what does this say?","facts":{"pageReadable":true,"usePage":true}}`)
	id2, _ := out["decisionId"].(string)
	resp, out = r.do("POST", "/v1/sessions", `{"profile":"page","text":"what does this say?","url":"https://a.example/2","routed":{"decisionId":"`+id2+`","mode":"page","source":"model","how":"override"}}`)
	if resp.StatusCode != 202 {
		t.Fatalf("%d %v", resp.StatusCode, out)
	}
	r.idle(out["id"].(string))
	lines := feedbackLines(t, logPath)
	if len(lines) != 2 || lines[0]["how"] != "unsure" || lines[0]["suggested"] != "page" || lines[1]["how"] != nil {
		t.Fatalf("feedback lines %v", lines)
	}
}

// A bad label is 400 even when this aimux keeps no decision log.
func TestRouteLabel_ValidatedBeforeTheLog(t *testing.T) {
	r, _ := routeRig(t, webDecision())
	r.api.ModeRouter = nil
	r.serve()
	if resp, out := r.do("POST", "/v1/route/label", `{"decisionId":"dec_x","label":"meh"}`); resp.StatusCode != 400 {
		t.Fatalf("%d %v", resp.StatusCode, out)
	}
	if resp, out := r.do("POST", "/v1/route/label", `{"decisionId":"dec_x","label":"up"}`); resp.StatusCode != 404 {
		t.Fatalf("%d %v", resp.StatusCode, out)
	}
}

func allLines(t *testing.T, logPath string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(logPath) //nolint:gosec // G304: test temp dir
	if err != nil {
		t.Fatal(err)
	}
	return auditLines(t, string(raw))
}
