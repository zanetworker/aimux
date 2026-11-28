package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
)

func TestTimeline_Table(t *testing.T) {
	at := time.Date(2026, 11, 28, 9, 0, 0, 0, time.Local)
	yes := true
	report := controller.TimelineReport{
		Session: controller.TimelineSession{ID: "0b61f1d5-full-session-id", Harness: "claude-code", HarnessVersion: "2.1.332", Place: "host", FirstAt: at, LastAt: at.Add(5 * time.Minute)},
		Agents:  []controller.TimelineAgent{{ID: "a1", Parent: "root", Type: "general-purpose"}},
		Entries: []controller.TimelineEntry{
			{At: at, Kind: controller.TimelineModel, Agent: "root", Call: "m1", What: "claude-opus-5-5", Outcome: "ok", DurationMs: 900, DurationKnown: true, Learned: "seen", Reasoned: &yes, InputTokens: 400, CachedTokens: 600, OutputTokens: 100},
			{At: at.Add(2 * time.Second), Kind: controller.TimelineTool, Agent: "root", Call: "t1", What: "Bash", Outcome: "error", DurationMs: 1800, DurationKnown: true, Learned: "seen", AskedBy: "m1"},
			{At: at.Add(2 * time.Second), Kind: controller.TimelineTool, Agent: "root", Call: "t2", What: "search", Server: "slack", Outcome: "ok", Learned: "seen", AskedBy: "m1"},
			{At: at.Add(3 * time.Second), Kind: controller.TimelineModel, Agent: "a1", Call: "m2", What: "codex:gpt-6.2-sol", Effort: "high", Outcome: "ok", DurationMs: 61000, DurationKnown: true, Learned: "seen", InputTokens: 12000},
		},
		NotReturned: []string{"t9"}, Reported: 2,
	}
	var out bytes.Buffer
	if err := writeTimeline(&out, report, false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"Session 0b61f1d5-full-session-id · claude-code 2.1.332 · host · 2026-11-28 09:00 to 09:05",
		"  a1 (general-purpose), started by root",
		"TIME      AGENT  WHAT                        OUTCOME  TOOK       TOKENS                       LEARNED",
		"09:00:00  root   claude-opus-5-5 · reasoned  ok       900ms      400 in, 600 cached, 100 out  seen",
		"09:00:02  root     Bash                      error    1.8s       -                            seen",
		"09:00:02  root     slack: search             ok       not known  -                            seen",
		"09:00:03  a1     codex:gpt-6.2-sol · high    ok       1.0m       12.0k in, 0 cached, 0 out    seen",
		"1 tool call a model asked for never came back.",
		"2 tool calls reported by the harness with no record of the call (not listed).",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	// A session the proxy never saw says so in place of a table.
	out.Reset()
	_ = writeTimeline(&out, controller.TimelineReport{Session: controller.TimelineSession{ID: "ffff"}, NotSeen: []string{"model calls", "tool calls"}}, false)
	if !strings.Contains(out.String(), "has no record of this session's model calls or tool calls") || strings.Contains(out.String(), "TIME") {
		t.Errorf("not seen: %s", out.String())
	}
	out.Reset()
	_ = writeTimeline(&out, report, true)
	var decoded controller.TimelineReport
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || len(decoded.Entries) != 4 || decoded.Entries[1].AskedBy != "m1" {
		t.Errorf("JSON: %v", err)
	}
}

func TestTimeline_ByAgentTable(t *testing.T) {
	own := controller.ProfileSums{ModelCalls: 2, Reasoned: 2, InputTokens: 900, CachedTokens: 2100, OutputTokens: 300, ToolCalls: 4, ToolFailed: 1, ToolTimed: 1, ToolMs: 1800}
	child := controller.ProfileSums{ModelCalls: 2, ReasonedUnknown: 2, InputTokens: 610, OutputTokens: 61, ToolCalls: 1}
	lost := controller.ProfileSums{ModelCalls: 1, NotReasoned: 1}
	total := controller.ProfileSums{ModelCalls: 5, Reasoned: 2, NotReasoned: 1, ReasonedUnknown: 2, InputTokens: 1510, CachedTokens: 2100, OutputTokens: 361, ToolCalls: 5, ToolFailed: 1, ToolTimed: 1, ToolMs: 1800}
	profile := controller.Profile{
		Session: controller.TimelineSession{ID: "0b61f1d5-full-session-id", Harness: "claude-code"},
		Total:   total,
		Agents: []*controller.ProfileAgent{{
			ID: "root", Own: own, Total: total,
			Models: []controller.NameCount{{Name: "claude-opus-5-5", Count: 2}}, Efforts: []controller.NameCount{{Name: "high", Count: 2}},
			Tools:   []controller.ToolRow{{Tool: "Agent", Calls: 2}, {Tool: "Bash", Calls: 1, Failed: 1}, {Server: "slack", Tool: "search", Calls: 1}},
			Servers: []controller.NameCount{{Name: "slack", Count: 1}},
			Agents: []*controller.ProfileAgent{
				{ID: "a2", Parent: "root", Type: "code-reviewer", Own: child, Total: child, Models: []controller.NameCount{{Name: "codex:gpt-6.2-sol", Count: 2}}, Tools: []controller.ToolRow{{Tool: "Read", Calls: 1}}},
				{ID: "a9", ParentAssumed: true, Own: lost, Total: lost},
			},
		}},
		NotReturned: 1,
	}
	var out bytes.Buffer
	if err := writeProfile(&out, profile, false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"AGENT    KIND           MODEL CALLS  REASONED               IN    CACHED  OUT  TOOLS  FAILED  TOOL TIME",
		"root     -              5            2 of 3 (+2 not known)  1.5k  2.1k    361  5      1       1.8s (1 of 5)",
		"  a2     code-reviewer  2            not known              610   0       61   1      0       not known",
		"  a9 *   -              1            0 of 1                 0     0       0    0      0       -",
		"session                 5            2 of 3 (+2 not known)  1.5k  2.1k    361  5      1       1.8s (1 of 5)",
		"A row includes the agents listed under it.",
		"* nothing said which agent started it",
		"root\n  models: claude-opus-5-5 ×2\n  effort: high ×2\n  tools: Agent ×2, Bash ×1 (1 failed), slack: search ×1\n  MCP servers: slack ×1",
		"a2\n  models: codex:gpt-6.2-sol ×2\n  tools: Read ×1",
		"1 tool call a model asked for never came back.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	out.Reset()
	_ = writeProfile(&out, profile, true)
	var decoded controller.Profile
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded.Total != total || len(decoded.Agents[0].Agents) != 2 {
		t.Errorf("JSON: %v", err)
	}
}
