package controller

import (
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// Why a call failed, in words, from the facts the ledger holds: the outcome, the HTTP status the session was
// given and the kind of limit met. A tool call's own class of failure (ShellError) is kept as the harness says it.
func TestFailureReason(t *testing.T) {
	cases := []struct {
		outcome   string
		status    int
		limit     string
		errorType string
		want      string
	}{
		{"ok", 0, "", "", ""},
		{"", 0, "", "", ""},
		{"upstream_error", 429, "short", "", "429 rate limited (short-term limit)"},
		{"upstream_error", 429, "plan", "", "429 plan limit reached"},
		{"upstream_error", 429, "", "", "429 rate limited"},
		{"upstream_error", 529, "", "", "529 overloaded"},
		{"upstream_error", 500, "", "", "500 server error"},
		{"upstream_error", 503, "", "", "503 server error"},
		{"upstream_error", 401, "", "", "401 login refused"},
		{"upstream_error", 403, "", "", "403 not allowed"},
		{"upstream_error", 404, "", "", "404 not found"},
		{"upstream_error", 400, "", "", "400 request refused"},
		{"upstream_error", 413, "", "", "413 request refused"},
		{"upstream_error", 0, "", "", "upstream error"},
		{"upstream_unreachable", 0, "", "", "engine unreachable"},
		{"context_too_long", 400, "", "", "context too long"},
		{"client_gone", 0, "", "", "client hung up"},
		{"timeout", 0, "", "", "timed out"},
		{"turn_failed", 0, "", "", "turn failed"},
		{"error", 0, "", "ShellError", "ShellError"},
		{"some_new_kind", 0, "", "", "some new kind"},
	}
	for _, c := range cases {
		if got := FailureReason(c.outcome, c.status, c.limit, c.errorType); got != c.want {
			t.Errorf("FailureReason(%q, %d, %q, %q) = %q; want %q", c.outcome, c.status, c.limit, c.errorType, got, c.want)
		}
	}
}

// A failed call's span carries what the ledger knows of it, so a screen can say why it failed and with what.
// Measured on the owner's ledger: a session's only call, refused by Anthropic with a short-term rate limit.
func TestSessionWaterfall_FailedCallCarriesWhy(t *testing.T) {
	now := time.Date(2026, 12, 6, 11, 53, 24, 0, time.UTC)
	dir := meterLedger(t, ledger.Line{Kind: ledger.KindModelCall, Session: "s-429", Agent: ledger.AgentRoot, Turn: "1", Call: "m1", At: now,
		RequestModel: "claude-opus-5-5", Engine: "anthropic", Request: "req_011Chk", TTFBMillis: 163, DurationMs: 163,
		Outcome: "upstream_error", Status: 429, Limit: "short", UsageUnknown: true})
	act, err := SessionWaterfall(dir, "s-429")
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Spans) != 1 {
		t.Fatalf("spans %+v", act.Spans)
	}
	s := act.Spans[0]
	// No model answered, so the span is named by the model asked for, and Asked (another model answered) is empty.
	if s.Status != 429 || s.Limit != "short" || s.RequestID != "req_011Chk" || s.TTFBMs != 163 || s.Name != "claude-opus-5-5" || s.Asked != "" {
		t.Fatalf("span %+v; want status 429, limit short, the request id, 163 ms to first byte, named by the model asked for", s)
	}
	if s.Reason != "429 rate limited (short-term limit)" {
		t.Fatalf("reason %q", s.Reason)
	}
}

// An answered call has no reason, and its asked model is left out when it is the one that answered.
func TestSessionWaterfall_AnsweredCallHasNoReason(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t, ledger.Line{Kind: ledger.KindModelCall, Session: "s-ok", Agent: ledger.AgentRoot, Turn: "1", Call: "m1", At: now,
		RequestModel: "claude-opus-5-5", ResponseModel: "claude-opus-5-5", DurationMs: 900, Outcome: ledger.OutcomeOK})
	act, err := SessionWaterfall(dir, "s-ok")
	if err != nil {
		t.Fatal(err)
	}
	if s := act.Spans[0]; s.Reason != "" || s.Status != 0 || s.Asked != "" {
		t.Fatalf("span %+v; want no reason, no status, no separate asked model", s)
	}
}

// A no-byte marker (-1) is not a time to first byte, and a model asked for by its engine's name
// (vertex:claude-opus-5-5) answered by that model is not another model.
func TestSessionWaterfall_EnginePrefixAndNoByteMarker(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t, ledger.Line{Kind: ledger.KindModelCall, Session: "s-vx", Agent: ledger.AgentRoot, Turn: "1", Call: "m1", At: now,
		RequestModel: "vertex:claude-opus-5-5", ResponseModel: "claude-opus-5-5", Engine: "vertex", TTFBMillis: -1, DurationMs: 900, Outcome: ledger.OutcomeOK})
	act, err := SessionWaterfall(dir, "s-vx")
	if err != nil {
		t.Fatal(err)
	}
	if s := act.Spans[0]; s.Asked != "" || s.TTFBMs != 0 {
		t.Fatalf("span %+v; want no asked model and no first-byte time", s)
	}
}

// When another model answered than the one asked for, the span says what was asked for.
func TestSessionWaterfall_AnotherModelAnswered(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t, ledger.Line{Kind: ledger.KindModelCall, Session: "s-sub", Agent: ledger.AgentRoot, Turn: "1", Call: "m1", At: now,
		RequestModel: "claude-sonnet-5-5", ResponseModel: "codex:gpt-6.2-sol", DurationMs: 900, Outcome: ledger.OutcomeOK})
	act, err := SessionWaterfall(dir, "s-sub")
	if err != nil {
		t.Fatal(err)
	}
	if s := act.Spans[0]; s.Name != "codex:gpt-6.2-sol" || s.Asked != "claude-sonnet-5-5" {
		t.Fatalf("span %+v; want named by the answering model, asked for claude-sonnet-5-5", s)
	}
}
