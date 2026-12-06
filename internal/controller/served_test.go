package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func TestSameModel(t *testing.T) {
	for _, c := range []struct {
		asked, served string
		same          bool
	}{
		{"claude-opus-5-5", "claude-opus-5-5", true},
		{"claude-sonnet-5-5", "claude-sonnet-5-5-20261001", true}, // a provider's dated name for it
		{"claude-sonnet-5-5[1m]", "claude-sonnet-5-5", true},      // the window is not another model
		{"codex:gpt-6.2-sol", "codex:gpt-6.2-sol", true},
		{"enmaas:rits/deepseek-ai/DeepSeek-V4", "rits/deepseek-ai/DeepSeek-V4", true}, // the upstream's prefix
		{"claude-opus-5-5", "codex:gpt-6.2-sol", false},
		{"claude-fable-5-2", "claude-opus-5-5", false},
		{"claude-opus-5", "claude-opus-5-5", false}, // a longer name that is another model, not a date
		{"claude-opus-5-5", "", true},               // nothing answered: a failure, not a substitution
		{"", "codex:gpt-6.2-sol", true},             // nothing was named
		// Vertex: the engine's prefix and a version with @, answered by the model's own name.
		{"vertex:claude-opus-5-5", "claude-opus-5-5", true},
		{"vertex:claude-opus-5-5@20261001", "claude-opus-5-5", true},
		{"vertex:claude-opus-5-5@20261001", "claude-opus-5-5-20261001", true},
		{"vertex:claude-opus-5-5@20261001", "claude-opus-5-5@20261001", true},
		{"vertex:claude-opus-5-5@20261001", "claude-opus-5-5-20250101", false}, // another version
		{"vertex:claude-opus-5-5@20261001", "claude-fable-5-2", false},
		// No version asked: any version of the same model is the same model.
		{"vertex:claude-opus-5-5", "claude-opus-5-5@20261001", true},
		{"vertex:claude-opus-5-5", "claude-opus-5-5-20261001", true},
		// @ that is not a Vertex version keeps names apart.
		{"enmaas:model@int8", "model", false},
		// A gateway that keeps its prefix on its dated answer.
		{"gateway:model", "gateway:model-20261001", true},
		{"vertex:claude-opus-5-5@", "claude-opus-5-5", false},
	} {
		if got := SameModel(c.asked, c.served); got != c.same {
			t.Errorf("SameModel(%q, %q) = %v", c.asked, c.served, got)
		}
	}
}

func TestServedMismatches(t *testing.T) {
	now := time.Now().UTC()
	call := func(session, role, agent, asked, served string, ago time.Duration) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: session, Role: role, Agent: agent, Side: role != "main", Call: "m" + session + asked + ago.String(),
			At: now.Add(-ago), RequestModel: asked, ResponseModel: served, Engine: "codex", Outcome: ledger.OutcomeOK}
	}
	var lines []ledger.Line
	for i := range 3 {
		lines = append(lines, call("146917eb-whats-new", "main", ledger.AgentRoot, "claude-opus-5-5", "codex:gpt-6.2-sol", time.Duration(i+1)*time.Hour))
	}
	lines = append(lines,
		call("146917eb-whats-new", "main", ledger.AgentRoot, "claude-fable-5-2", "codex:gpt-6.2-sol", 30*time.Hour),
		call("146917eb-whats-new", "main", ledger.AgentRoot, "codex:gpt-6.2-sol", "codex:gpt-6.2-sol", 40*time.Hour),
		call("0b61f1d5-fine", "main", ledger.AgentRoot, "claude-sonnet-5-5", "claude-sonnet-5-5-20261001", time.Hour),
		call("0b61f1d5-fine", "main", ledger.AgentRoot, "claude-sonnet-5-5", "", time.Hour), // failed: nothing answered
		// Side work answered by another model is allowed, and counted apart.
		call("0b61f1d5-fine", "background", "", "claude-haiku-5-5", "codex:gpt-6.2-sol", time.Hour),
		call("0b61f1d5-fine", "subagent", "a1", "claude-haiku-5-5", "codex:gpt-6.2-sol", time.Hour),
		call("old-session", "main", ledger.AgentRoot, "claude-opus-5-5", "codex:gpt-6.2-sol", 30*24*time.Hour),
	)
	dir := meterLedger(t, lines...)
	got, err := ServedMismatches(dir, now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.MainCalls != 6 || got.MainMismatched != 4 || got.SideMismatched != 2 || len(got.Main) != 2 {
		t.Fatalf("%+v", got)
	}
	// The most recent first, each naming the session in full so it can be looked up.
	if m := got.Main[0]; m.Session != "146917eb-whats-new" || m.Asked != "claude-opus-5-5" || m.Served != "codex:gpt-6.2-sol" || m.Calls != 3 || !m.LastAt.Equal(now.Add(-time.Hour).Truncate(time.Millisecond)) {
		t.Errorf("first %+v", m)
	}
	if m := got.Main[1]; m.Asked != "claude-fable-5-2" || m.Calls != 1 {
		t.Errorf("second %+v", m)
	}
	all, _ := ServedMismatches(dir, time.Time{})
	if all.MainMismatched != 5 || len(all.Main) != 3 {
		t.Errorf("all recorded: %+v", all)
	}
	empty, err := ServedMismatches(t.TempDir()+"/none", time.Time{})
	if err != nil || empty.MainCalls != 0 || empty.Main == nil {
		t.Errorf("no ledger: %+v %v", empty, err)
	}
}

// The diagnosis says whether every main-conversation call was answered by the model it named.
func TestDiagnoseProxy_SaysWhetherModelsWereSubstituted(t *testing.T) {
	now := time.Now()
	finding := func(f ProxyFacts) ProxyFinding {
		for _, x := range DiagnoseProxy(f) {
			if x.ID == "served" {
				return x
			}
		}
		return ProxyFinding{}
	}
	base := ProxyFacts{Port: 7385, Now: now, Answers: ProxyNoAnswer}
	if got := finding(base); got.ID != "" {
		t.Errorf("nothing was read and a finding was made: %+v", got)
	}
	base.Served = &ServedReport{MainCalls: 120, Main: []ServedMismatch{}}
	if got := finding(base); got.Level != FindingOK || !strings.Contains(got.Detail, "all 120") || got.Fix != "" {
		t.Errorf("clean: %+v", got)
	}
	base.Served = &ServedReport{MainCalls: 0, Main: []ServedMismatch{}}
	if got := finding(base); got.Level != FindingOK || !strings.Contains(got.Detail, "no main-conversation calls") {
		t.Errorf("nothing recorded: %+v", got)
	}
	base.Served = &ServedReport{MainCalls: 300, MainMismatched: 52, Main: []ServedMismatch{
		{Session: "146917eb-1666-4076-9ba6-9c7cf9ccbf7a", Asked: "claude-opus-5-5", Served: "codex:gpt-6.2-sol", Calls: 49, LastAt: now},
		{Session: "7fa75cf6-aaaa", Asked: "claude-sonnet-5-5", Served: "codex:gpt-6.2-sol", Calls: 3, LastAt: now},
	}}
	got := finding(base)
	for _, want := range []string{"52 of 300", "2 sessions", "146917eb", "claude-opus-5-5", "codex:gpt-6.2-sol", "49"} {
		if got.Level != FindingFail || !strings.Contains(got.Detail, want) {
			t.Errorf("substituted: lacks %q: %+v", want, got)
		}
	}
	if !strings.Contains(got.Fix, "aimux timeline 146917eb") {
		t.Errorf("fix: %q", got.Fix)
	}
	// All of it from before the running proxy started: said, and not a thing to fix. One since then is.
	base.StartedAt = now.Add(time.Minute)
	if got := finding(base); got.Level != FindingOK || !strings.Contains(got.Detail, "52 of 300") || !strings.Contains(got.Detail, "none since the running proxy started") || strings.Contains(got.Fix, "upgrade") {
		t.Errorf("history: %+v", got)
	}
	base.StartedAt = now.Add(-time.Minute)
	if got := finding(base); got.Level != FindingFail {
		t.Errorf("since the start: %+v", got)
	}
	base.StartedAt = time.Time{}
	base.Served, base.ServedError = nil, "the index could not be opened"
	if got := finding(base); got.Level != FindingWarn || !strings.Contains(got.Detail, "could not be checked") {
		t.Errorf("unreadable: %+v", got)
	}
}

// The last answer of a session's main conversation: what it asked for, what answered, and whether they are the same.
func TestLastAnswer(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	call := func(role, asked, served, engine string, ago time.Duration) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: "146917eb-whats-new", Role: role, Side: role != "main", Call: "m" + ago.String(),
			At: now.Add(-ago), RequestModel: asked, ResponseModel: served, Engine: engine, Outcome: ledger.OutcomeOK}
	}
	dir := meterLedger(t,
		call("main", "claude-fable-5-2", "codex:gpt-6.2-sol", "codex", 3*time.Hour),
		call("main", "claude-opus-5-5", "claude-opus-5-5-20261001", "anthropic", time.Hour),
		call("main", "claude-opus-5-5", "", "anthropic", 30*time.Minute),                  // failed: nothing answered
		call("background", "claude-haiku-5-5", "codex:gpt-6.2-sol", "codex", time.Minute), // side work is not the conversation
	)
	got, ok, err := LastAnswer(dir, "146917eb")
	want := ServedLast{Asked: "claude-opus-5-5", Answered: "claude-opus-5-5-20261001", Engine: "anthropic", At: now.Add(-time.Hour), Same: true}
	if err != nil || !ok || got != want {
		t.Fatalf("%+v %v %v, want %+v", got, ok, err, want)
	}
	if _, ok, err := LastAnswer(dir, "nope"); ok || err != nil {
		t.Errorf("an unknown session: %v %v", ok, err)
	}
	if _, ok, err := LastAnswer(t.TempDir()+"/none", "146917eb"); ok || err != nil {
		t.Errorf("no ledger: %v %v", ok, err)
	}
	other := meterLedger(t, call("main", "claude-fable-5-2", "codex:gpt-6.2-sol", "codex", time.Hour))
	if got, ok, _ := LastAnswer(other, "146917eb-whats-new"); !ok || got.Same || got.Answered != "codex:gpt-6.2-sol" {
		t.Errorf("a substitution: %+v", got)
	}
}

// The newest call each engine answered, for doctor's "last answered": a failed call, or one with no answer, is
// not an answer; an engine with none is left out; no ledger is no answers, not an error.
func TestEnginesLastAnswered(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	call := func(engine, served string, outcome string, ago time.Duration) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: "s1", Role: "main", Call: engine + ago.String(),
			At: now.Add(-ago), RequestModel: "vertex:claude-opus-5-5", ResponseModel: served, Engine: engine, Outcome: outcome}
	}
	dir := meterLedger(t,
		call("vertex", "claude-opus-5-5", ledger.OutcomeOK, 2*time.Hour),
		call("vertex", "claude-opus-5-5", ledger.OutcomeOK, 10*time.Minute),
		call("vertex", "", ledger.OutcomeError, time.Minute), // failed: not an answer
		call("lab", "", ledger.OutcomeError, time.Minute),
	)
	got, err := EnginesLastAnswered(dir, "model-proxy", now.Add(-3*time.Hour))
	if err != nil || !got["vertex"].Equal(now.Add(-10*time.Minute)) {
		t.Fatalf("%v %v", got, err)
	}
	// Only calls since the proxy started show access to the target it has now.
	if got, _ := EnginesLastAnswered(dir, "model-proxy", now.Add(-5*time.Minute)); len(got) != 0 {
		t.Errorf("a call from before the start counted: %v", got)
	}
	if got, _ := EnginesLastAnswered(dir, "model-proxy", now.Add(-10*time.Minute)); !got["vertex"].Equal(now.Add(-10 * time.Minute)) {
		t.Errorf("a call at the start itself did not count: %v", got)
	}
	// Only the proxy asked about: another port's proxy may give the same name to another target.
	if got, _ := EnginesLastAnswered(dir, "model-proxy-7386", now.Add(-3*time.Hour)); len(got) != 0 {
		t.Errorf("another proxy's calls counted: %v", got)
	}
	if _, has := got["lab"]; has {
		t.Errorf("an engine with only failures has an answer: %v", got)
	}
	if got, err := EnginesLastAnswered(t.TempDir()+"/none", "model-proxy", now.Add(-time.Hour)); err != nil || len(got) != 0 {
		t.Errorf("no ledger: %v %v", got, err)
	}
}
