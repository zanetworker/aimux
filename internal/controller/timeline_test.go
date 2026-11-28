package controller

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func yesNo(v bool) *bool { return &v }

// timelineLedger is one session: the main conversation asks for a built-in tool, an MCP tool and two subagents
// at once; one subagent starts a nested one. A second session shares the start of its id.
func timelineLedger(t *testing.T, base time.Time) string {
	t.Helper()
	at := func(s int) time.Time { return base.Add(time.Duration(s) * time.Second) }
	const s = "0b61f1d5-full-session-id"
	model := func(sec int, agent, call, model string, in, cached, out int64, reasoned *bool, asks ...string) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: s, Agent: agent, Side: agent != ledger.AgentRoot, Turn: "1", Call: call, At: at(sec), Engine: "anthropic",
			RequestModel: model, ResponseModel: model, Effort: "high", InputTokens: in, CacheRead: cached, OutputTokens: out, DurationMs: 900, Outcome: ledger.OutcomeOK,
			Learned: ledger.LearnedSeen, Reasoned: reasoned, Asks: asks}
	}
	tool := func(sec int, agent, call, name, server, outcome string) ledger.Line {
		return ledger.Line{Kind: ledger.KindToolCall, Session: s, Agent: agent, Turn: "1", Call: call, EventID: call + ":returned", At: at(sec),
			ToolName: name, ToolServer: server, Outcome: outcome, Learned: ledger.LearnedSeen}
	}
	agent := func(sec int, id, parent string) ledger.Line {
		return ledger.Line{Kind: ledger.KindAgent, Session: s, Agent: id, AgentParent: parent, At: at(sec), Learned: ledger.LearnedSeen}
	}
	dir := meterLedger(t,
		ledger.Line{Kind: ledger.KindSession, Session: s, Harness: "claude-code", HarnessVersion: "2.1.332", Place: ledger.PlaceHost, At: at(0), Learned: ledger.LearnedSeen},
		model(1, ledger.AgentRoot, "m1", "claude-opus-5-5", 1000, 600, 100, yesNo(true), "t-bash", "t-mcp", "t-a1", "t-a2"),
		tool(3, ledger.AgentRoot, "t-bash", "Bash", "", ledger.OutcomeError),
		tool(3, ledger.AgentRoot, "t-mcp", "search", "slack", ledger.OutcomeOK),
		// Two subagents at once, their calls interleaved.
		agent(4, "a1", ledger.AgentRoot),
		agent(4, "a2", ledger.AgentRoot),
		model(4, "a1", "m-a1-1", "claude-haiku-5-5", 200, 0, 20, yesNo(false), "t-read"),
		model(5, "a2", "m-a2-1", "codex:gpt-6.2-sol", 300, 0, 30, nil, "t-a3"),
		tool(6, "a1", "t-read", "Read", "", ledger.OutcomeOK),
		model(7, "a1", "m-a1-2", "claude-haiku-5-5", 250, 200, 25, yesNo(false)),
		// a2 starts a nested subagent.
		agent(8, "a3", "a2"),
		model(8, "a3", "m-a3-1", "claude-haiku-5-5", 50, 0, 5, yesNo(false), "t-grep"),
		tool(9, "a3", "t-grep", "Grep", "", ledger.OutcomeOK),
		model(10, "a3", "m-a3-2", "claude-haiku-5-5", 60, 0, 6, yesNo(false)),
		tool(11, "a2", "t-a3", "Agent", "", ledger.OutcomeOK),
		model(12, "a2", "m-a2-2", "codex:gpt-6.2-sol", 310, 0, 31, nil),
		tool(13, ledger.AgentRoot, "t-a1", "Agent", "", ledger.OutcomeOK),
		tool(13, ledger.AgentRoot, "t-a2", "Agent", "", ledger.OutcomeOK),
		// The session's last answer asks for a tool that is still running: not "never came back".
		model(14, ledger.AgentRoot, "m2", "claude-opus-5-5", 2000, 1500, 200, yesNo(true), "t-running"),
		ledger.Line{Kind: ledger.KindSession, Session: "0b61f1d5-another", Harness: "codex", At: at(20), Learned: ledger.LearnedSeen},
	)
	// What the harness reported: the kinds of the subagents, how long the Bash call took, and a session the
	// proxy never saw.
	collector, err := ledger.OpenWriter(dir, "collector")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []ledger.Line{
		{Kind: ledger.KindAgent, Session: s, Agent: "a1", AgentType: "general-purpose", At: at(4), Learned: ledger.LearnedReported},
		{Kind: ledger.KindAgent, Session: s, Agent: "a2", AgentType: "code-reviewer", At: at(4), Learned: ledger.LearnedReported},
		{Kind: ledger.KindToolCall, Secondary: true, Session: s, Call: "t-bash", DurationMs: 1800, ErrorType: "ShellError", At: at(3), Learned: ledger.LearnedReported},
		{Kind: ledger.KindSession, Session: "ffff0000-direct", Harness: "claude-code", At: at(30), Learned: ledger.LearnedReported},
		{Kind: ledger.KindToolCall, Secondary: true, Session: "ffff0000-direct", Call: "t-x", ToolName: "Bash", DurationMs: 5, At: at(31), Learned: ledger.LearnedReported},
	} {
		collector.Write(l)
	}
	_ = collector.Close()
	return dir
}

func TestTimeline(t *testing.T) {
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	dir := timelineLedger(t, base)
	tl, err := Timeline(dir, "0b61f1d5-full")
	if err != nil {
		t.Fatal(err)
	}
	if tl.Version != TimelineVersion || tl.Session.ID != "0b61f1d5-full-session-id" || tl.Session.Harness != "claude-code" || tl.Session.HarnessVersion != "2.1.332" || tl.Session.Place != "host" {
		t.Errorf("session: %+v", tl.Session)
	}
	var agents []string
	for _, a := range tl.Agents {
		agents = append(agents, a.ID+"<"+a.Parent+":"+a.Type)
	}
	if got := strings.Join(agents, " "); got != "a1<root:general-purpose a2<root:code-reviewer a3<a2:" {
		t.Errorf("agents: %s", got)
	}
	// In order, each tool call under the model call that asked for it.
	var order []string
	for _, e := range tl.Entries {
		mark := e.Call
		if e.Kind == TimelineTool {
			mark = "  " + e.Call + "<" + e.AskedBy
		}
		order = append(order, mark)
		if e.Learned != ledger.LearnedSeen {
			t.Errorf("%s: learned %q", e.Call, e.Learned)
		}
	}
	want := []string{"m1", "  t-bash<m1", "  t-mcp<m1", "  t-a1<m1", "  t-a2<m1", "m-a1-1", "  t-read<m-a1-1", "m-a2-1", "  t-a3<m-a2-1", "m-a1-2", "m-a3-1", "  t-grep<m-a3-1", "m-a3-2", "m-a2-2", "m2"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Errorf("order:\n%s\nwant\n%s", strings.Join(order, "\n"), strings.Join(want, "\n"))
	}
	entry := func(call string) TimelineEntry {
		for _, e := range tl.Entries {
			if e.Call == call {
				return e
			}
		}
		t.Fatalf("no entry %s", call)
		return TimelineEntry{}
	}
	if e := entry("t-bash"); e.What != "Bash" || e.Outcome != ledger.OutcomeError || e.ErrorType != "ShellError" || !e.DurationKnown || e.DurationMs != 1800 || e.Agent != "root" {
		t.Errorf("t-bash: %+v", e)
	}
	if e := entry("t-mcp"); e.What != "search" || e.Server != "slack" || e.DurationKnown {
		t.Errorf("t-mcp: %+v, want its duration not known", e)
	}
	if e := entry("m1"); e.What != "claude-opus-5-5" || e.Reasoned == nil || !*e.Reasoned || e.InputTokens != 400 || e.CachedTokens != 600 || !e.DurationKnown {
		t.Errorf("m1: %+v", e)
	}
	if e := entry("m-a2-1"); e.Reasoned != nil || e.Agent != "a2" {
		t.Errorf("m-a2-1: %+v, want reasoning not known", e)
	}
	if len(tl.NotSeen) != 0 || len(tl.NotReturned) != 0 {
		t.Errorf("not seen %v, not returned %v", tl.NotSeen, tl.NotReturned)
	}

	// One that an earlier answer asked for and that never came is named, once its agent has moved on.
	lost := meterLedger(t,
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-lost", Agent: ledger.AgentRoot, Call: "m1", At: base, Outcome: ledger.OutcomeOK, Asks: []string{"t-lost"}},
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-lost", Agent: ledger.AgentRoot, Call: "m2", At: base.Add(time.Second), Outcome: ledger.OutcomeOK, Asks: []string{"t-now"}})
	if got, err := Timeline(lost, "s-lost"); err != nil || strings.Join(got.NotReturned, ",") != "t-lost" {
		t.Errorf("not returned: %v %v", got.NotReturned, err)
	}

	// A session the proxy never saw says so, and shows what was reported.
	direct, err := Timeline(dir, "ffff0000-direct")
	if err != nil {
		t.Fatal(err)
	}
	if len(direct.Entries) != 0 || strings.Join(direct.NotSeen, ",") != "model calls,tool calls" || direct.Reported != 1 {
		t.Errorf("direct session: %+v", direct)
	}
	// A start that names two sessions is an error naming them; one that names none says so.
	if _, err := Timeline(dir, "0b61f1d5"); !errors.Is(err, ErrAmbiguousSession) || !strings.Contains(err.Error(), "0b61f1d5-another") || !strings.Contains(err.Error(), "0b61f1d5-full-session-id") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := Timeline(dir, "nope"); !errors.Is(err, ErrNoSession) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := Timeline(dir, ""); !errors.Is(err, ErrNoSession) {
		t.Errorf("empty: %v", err)
	}
}

func TestSessionProfile(t *testing.T) {
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	dir := timelineLedger(t, base)
	p, err := SessionProfile(dir, "0b61f1d5-full")
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != ProfileVersion || p.Session.ID != "0b61f1d5-full-session-id" {
		t.Errorf("%+v", p.Session)
	}
	// Four agents in a tree: root, its two subagents, and the nested one under a2.
	if len(p.Agents) != 1 || p.Agents[0].ID != "root" || len(p.Agents[0].Agents) != 2 {
		t.Fatalf("tree: %+v", p.Agents)
	}
	root := p.Agents[0]
	a1, a2 := root.Agents[0], root.Agents[1]
	if a1.ParentAssumed || a2.ParentAssumed {
		t.Error("a parent that was said is not an assumed one")
	}
	if a1.ID != "a1" || a1.Type != "general-purpose" || a2.ID != "a2" || a2.Type != "code-reviewer" || len(a2.Agents) != 1 || a2.Agents[0].ID != "a3" || a2.Agents[0].Parent != "a2" {
		t.Fatalf("tree: a1 %+v a2 %+v", a1, a2)
	}
	a3 := a2.Agents[0]

	// Each level is the sum of the one below, and the session the sum of its agents.
	if root.Own.ModelCalls != 2 || a1.Own.ModelCalls != 2 || a2.Own.ModelCalls != 2 || a3.Own.ModelCalls != 2 || a2.Total.ModelCalls != 4 || root.Total.ModelCalls != 8 || p.Total.ModelCalls != 8 {
		t.Errorf("model calls: root %+v a2 %+v", root.Total, a2.Total)
	}
	if p.Total != root.Total {
		t.Errorf("session total %+v, the sum of its agents %+v", p.Total, root.Total)
	}
	var sum ProfileSums
	for _, a := range []*ProfileAgent{root, a1, a2, a3} {
		sum = sum.plus(a.Own)
	}
	if sum != p.Total {
		t.Errorf("own sums add to %+v, total %+v", sum, p.Total)
	}
	if p.Total.InputTokens != (400+500)+(200+50)+(300+310)+(50+60) || p.Total.CachedTokens != 600+1500+200 || p.Total.OutputTokens != 100+200+20+25+30+31+5+6 {
		t.Errorf("tokens: %+v", p.Total)
	}
	if p.Total.ToolCalls != 7 || p.Total.ToolFailed != 1 || p.Total.ToolTimed != 1 || p.Total.ToolMs != 1800 {
		t.Errorf("tools: %+v", p.Total)
	}
	// Reasoning: said yes, said no, and not shown, each apart.
	if root.Own.Reasoned != 2 || root.Own.NotReasoned != 0 || a1.Own.NotReasoned != 2 || a2.Own.ReasonedUnknown != 2 || a2.Own.Reasoned != 0 || a2.Own.NotReasoned != 0 {
		t.Errorf("reasoned: root %+v a1 %+v a2 %+v", root.Own, a1.Own, a2.Own)
	}
	if len(root.Models) != 1 || root.Models[0] != (NameCount{"claude-opus-5-5", 2}) || len(root.Efforts) != 1 || root.Efforts[0] != (NameCount{"high", 2}) {
		t.Errorf("root models %+v efforts %+v", root.Models, root.Efforts)
	}
	if len(root.Tools) != 3 || root.Tools[0] != (ToolRow{Tool: "Agent", Calls: 2}) || root.Tools[1] != (ToolRow{Tool: "Bash", Calls: 1, Failed: 1, Timed: 1, DurationMs: 1800}) || root.Tools[2] != (ToolRow{Server: "slack", Tool: "search", Calls: 1}) {
		t.Errorf("root tools %+v", root.Tools)
	}
	if len(root.Servers) != 1 || root.Servers[0] != (NameCount{"slack", 1}) || len(a1.Servers) != 0 {
		t.Errorf("servers %+v", root.Servers)
	}
	if _, err := SessionProfile(dir, "0b61f1d5"); !errors.Is(err, ErrAmbiguousSession) {
		t.Errorf("ambiguous: %v", err)
	}
}

// Lines from before agents were named: a main call has no agent and belongs to root; side work with no agent is
// the harness's own, kept apart.
func TestSessionProfile_OlderLines(t *testing.T) {
	now := time.Now().UTC()
	dir := meterLedger(t,
		ledger.Line{Kind: ledger.KindModelCall, Session: "old-1", Role: "main", Call: "m1", At: now, InputTokens: 10, Outcome: ledger.OutcomeOK},
		ledger.Line{Kind: ledger.KindModelCall, Session: "old-1", Role: "background", Side: true, Call: "m2", At: now, InputTokens: 5, Outcome: "error"},
		ledger.Line{Kind: ledger.KindModelCall, Session: "old-1", Role: "subagent", Agent: "a9", Side: true, Call: "m3", At: now, InputTokens: 7, Outcome: ledger.OutcomeOK},
	)
	p, err := SessionProfile(dir, "old-1")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range p.Agents {
		ids = append(ids, a.ID)
	}
	// a9's parent was never said: it is placed under root, where a subagent is started from, and marked as assumed.
	if strings.Join(ids, ",") != "root,background" || p.Total.ModelCalls != 3 || p.Total.ModelFailed != 1 || p.Total.InputTokens != 22 {
		t.Errorf("agents %v total %+v", ids, p.Total)
	}
	if root := p.Agents[0]; len(root.Agents) != 1 || root.Agents[0].ID != "a9" || !root.Agents[0].ParentAssumed || root.Agents[0].Parent != "" || root.Total.ModelCalls != 2 {
		t.Errorf("root: %+v", root)
	}
	if p.Incomplete || p.NoUsage != 0 {
		t.Errorf("incomplete %v, no usage %d", p.Incomplete, p.NoUsage)
	}
	if p.Session.Harness != "" || p.Agents[0].Own.ReasonedUnknown != 1 {
		t.Errorf("%+v", p)
	}
}

// A call whose answer carried no token figures says so, and a ledger with a line that cannot be read marks the
// report as possibly short.
func TestTimeline_UnknownUsageAndUnreadableLines(t *testing.T) {
	now := time.Now().UTC()
	dir := meterLedger(t,
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-1", Agent: ledger.AgentRoot, Call: "m1", At: now, UsageUnknown: true, Outcome: ledger.OutcomeOK},
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-1", Agent: ledger.AgentRoot, Call: "m2", At: now.Add(time.Second), InputTokens: 5, Outcome: ledger.OutcomeOK},
	)
	tl, err := Timeline(dir, "s-1")
	if err != nil || !tl.Entries[0].UsageUnknown || tl.Entries[1].UsageUnknown || tl.Incomplete {
		t.Fatalf("%+v %v", tl, err)
	}
	if p, _ := SessionProfile(dir, "s-1"); p.NoUsage != 1 || p.Incomplete {
		t.Errorf("profile: no usage %d, incomplete %v", p.NoUsage, p.Incomplete)
	}
	f, err := os.OpenFile(filepath.Join(dir, "model-proxy.jsonl"), os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: the test's temp folder
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{not json\n")
	_ = f.Close()
	if tl, _ = Timeline(dir, "s-1"); !tl.Incomplete {
		t.Error("a ledger with an unreadable line: the timeline does not say it may be short")
	}
	if p, _ := SessionProfile(dir, "s-1"); !p.Incomplete {
		t.Error("a ledger with an unreadable line: the profile does not say it may be short")
	}
}
