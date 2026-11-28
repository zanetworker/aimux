package controller

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func TestSubagentWork(t *testing.T) {
	now := time.Now().UTC()
	const s = "0b61f1d5-one"
	var lines []ledger.Line
	n := 0
	run := func(session, agent, kind string, when time.Time, tools ...[3]string) {
		lines = append(lines, ledger.Line{Kind: ledger.KindAgent, Session: session, Agent: agent, AgentParent: ledger.AgentRoot, AgentType: kind, At: when})
		for i := range 2 {
			n++
			lines = append(lines, ledger.Line{Kind: ledger.KindModelCall, Session: session, Agent: agent, Side: true, Call: "m" + agent + string(rune('0'+i)), At: when,
				InputTokens: 1000, CacheRead: 900, OutputTokens: 10, Outcome: ledger.OutcomeOK})
		}
		for i, tool := range tools {
			lines = append(lines, ledger.Line{Kind: ledger.KindToolCall, Session: session, Agent: agent, Call: "t" + agent + string(rune('0'+i)), At: when,
				ToolName: tool[0], ToolServer: tool[1], Outcome: tool[2]})
		}
	}
	recent := now.Add(-time.Hour)
	// The main conversation is not a subagent run, whatever it does.
	lines = append(lines,
		ledger.Line{Kind: ledger.KindModelCall, Session: s, Agent: ledger.AgentRoot, Call: "m-root", At: recent, InputTokens: 5, Outcome: ledger.OutcomeOK},
		ledger.Line{Kind: ledger.KindToolCall, Session: s, Agent: ledger.AgentRoot, Call: "t-root", At: recent, ToolName: "Edit", Outcome: ledger.OutcomeOK})
	run(s, "edits", "general-purpose", recent, [3]string{"Read", "", "ok"}, [3]string{"Edit", "", "ok"}, [3]string{"Bash", "", "ok"})
	run(s, "edit-failed", "general-purpose", recent, [3]string{"Write", "", "error"}, [3]string{"Bash", "", "ok"}) // its only write failed: it ran commands
	run(s, "web", "general-purpose", recent, [3]string{"WebSearch", "", "ok"}, [3]string{"Bash", "", "ok"})
	run(s, "mcp", "general-purpose", recent, [3]string{"search", "slack", "ok"})
	run(s, "bash", "Explore", recent, [3]string{"Bash", "", "ok"}, [3]string{"Read", "", "ok"})
	run(s, "reads", "Explore", recent, [3]string{"Read", "", "ok"}, [3]string{"Grep", "", "ok"})
	run(s, "no-tools", "", recent) // nothing said its kind, and no tool call of it is recorded
	run("7c2a9e11-two", "old", "Explore", now.Add(-72*time.Hour), [3]string{"Read", "", "ok"})
	dir := meterLedger(t, lines...)

	report, err := SubagentWork(dir, MeterOptions{By: MeterBySubagent, Since: now.Add(-24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	did := map[string]string{}
	for _, r := range report.Runs {
		did[r.Agent] = r.Type + "/" + r.Did
		if r.Session != s || r.AgentParent != ledger.AgentRoot || r.ModelCalls != 2 || r.Tokens != 2020 {
			t.Errorf("run %+v", r)
		}
	}
	want := map[string]string{
		"edits": "general-purpose/" + DidChangesFiles, "edit-failed": "general-purpose/" + DidRunsCommands, "web": "general-purpose/" + DidGathers,
		"mcp": "general-purpose/" + DidGathers, "bash": "Explore/" + DidRunsCommands, "reads": "Explore/" + DidReads, "no-tools": "unknown/" + DidNotRecorded,
	}
	if !reflect.DeepEqual(did, want) {
		t.Errorf("runs %v\nwant %v", did, want)
	}
	wantRows := []SubagentWorkRow{
		{Type: "general-purpose", Did: DidGathers, Runs: 2, ModelCalls: 4, ToolCalls: 3, Tokens: 4040},
		{Type: "Explore", Did: DidReads, Runs: 1, ModelCalls: 2, ToolCalls: 2, Tokens: 2020},
		{Type: "Explore", Did: DidRunsCommands, Runs: 1, ModelCalls: 2, ToolCalls: 2, Tokens: 2020},
		{Type: "general-purpose", Did: DidChangesFiles, Runs: 1, ModelCalls: 2, ToolCalls: 3, Tokens: 2020},
		{Type: "general-purpose", Did: DidRunsCommands, Runs: 1, ModelCalls: 2, ToolCalls: 2, Tokens: 2020},
		{Type: "unknown", Did: DidNotRecorded, Runs: 1, ModelCalls: 2, Tokens: 2020},
	}
	if !reflect.DeepEqual(report.Rows, wantRows) {
		t.Errorf("rows %+v\nwant %+v", report.Rows, wantRows)
	}
	if report.Total != (SubagentWorkRow{Runs: 7, ModelCalls: 14, ToolCalls: 12, Tokens: 14140}) || report.Files != 1 {
		t.Errorf("total %+v files %d", report.Total, report.Files)
	}

	all, _ := SubagentWork(dir, MeterOptions{})
	if all.Total.Runs != 8 {
		t.Errorf("all recorded: %d runs", all.Total.Runs)
	}
	one, err := SubagentWork(dir, MeterOptions{Session: "7c2a"})
	if err != nil || one.Total.Runs != 1 || one.Runs[0].Agent != "old" {
		t.Errorf("one session: %+v %v", one, err)
	}
	if _, err := SubagentWork(dir, MeterOptions{Session: "nope"}); !errors.Is(err, ErrNoSession) {
		t.Errorf("unknown session: %v", err)
	}
	empty, err := SubagentWork(t.TempDir()+"/none", MeterOptions{})
	if err != nil || empty.Rows == nil || empty.Runs == nil || empty.Files != 0 {
		t.Errorf("no ledger: %+v %v", empty, err)
	}
	if opts, err := ParseMeterOptions("7d", "subagent", "", now); err != nil || opts.By != MeterBySubagent {
		t.Errorf("by subagent: %+v %v", opts, err)
	}
}
