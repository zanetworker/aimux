package controller

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func toolLedger(now time.Time) []ledger.Line {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	tool := func(session, call, name, server, outcome string, at time.Time) ledger.Line {
		return ledger.Line{Kind: ledger.KindToolCall, Session: session, Agent: ledger.AgentRoot, Turn: "1", Call: call, EventID: call + ":returned",
			ToolName: name, ToolServer: server, Outcome: outcome, Learned: ledger.LearnedSeen, At: at}
	}
	return []ledger.Line{
		{Kind: ledger.KindSession, Session: "0b61f1d5-one", Harness: "claude-code", HarnessVersion: "2.1.332", Place: ledger.PlaceHost, At: ago(2 * time.Hour)},
		{Kind: ledger.KindModelCall, Session: "0b61f1d5-one", Agent: ledger.AgentRoot, Call: "m1", At: ago(2 * time.Hour), Outcome: ledger.OutcomeOK,
			ResponseModel: "claude-sonnet-5-5", InputTokens: 1000, CacheRead: 600, OutputTokens: 100, Asks: []string{"t1", "t2", "t3", "t-lost"}},
		tool("0b61f1d5-one", "t1", "Bash", "", ledger.OutcomeOK, ago(110*time.Minute)),
		tool("0b61f1d5-one", "t2", "Bash", "", ledger.OutcomeError, ago(110*time.Minute)),
		tool("0b61f1d5-one", "t3", "search", "slack", ledger.OutcomeOK, ago(110*time.Minute)),
		// The session moved on: t-lost was asked for and never came back.
		{Kind: ledger.KindModelCall, Session: "0b61f1d5-one", Agent: ledger.AgentRoot, Call: "m2", At: ago(100 * time.Minute), Outcome: ledger.OutcomeOK,
			ResponseModel: "claude-sonnet-5-5", InputTokens: 2000, OutputTokens: 50, Asks: []string{"t4"}},
		// t4 is still running: asked for by the session's last call, so not "never returned".
		{Kind: ledger.KindAgent, Session: "0b61f1d5-one", Agent: "a1", AgentParent: ledger.AgentRoot, At: ago(100 * time.Minute)},
		{Kind: ledger.KindSession, Session: "7c2a9e11-two", Harness: "claude-code", At: ago(72 * time.Hour)},
		{Kind: ledger.KindModelCall, Session: "7c2a9e11-two", Agent: ledger.AgentRoot, Call: "m9", At: ago(72 * time.Hour), Outcome: ledger.OutcomeOK, InputTokens: 10, Asks: []string{"t9"}},
		tool("7c2a9e11-two", "t9", "search", "slack", ledger.OutcomeOK, ago(72*time.Hour)),
	}
}

// What the proxy now writes beside its model calls changes nothing the meter said before.
func TestMeter_NewLinesDoNotChangeModelCalls(t *testing.T) {
	now := time.Now().UTC()
	var onlyCalls []ledger.Line
	for _, l := range toolLedger(now) {
		if l.Kind == ledger.KindModelCall {
			onlyCalls = append(onlyCalls, l)
		}
	}
	for _, by := range []MeterBy{MeterBySession, MeterByModel, MeterByDay, MeterByRole} {
		opts := MeterOptions{By: by, Zone: time.UTC}
		before, err := Meter(meterLedger(t, onlyCalls...), opts)
		if err != nil {
			t.Fatal(err)
		}
		after, err := Meter(meterLedger(t, toolLedger(now)...), opts)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before.Rows, after.Rows) || !reflect.DeepEqual(before.Total, after.Total) || after.Incomplete || after.Unmatched != 0 {
			t.Errorf("by %s: the meter changed\nbefore %+v\nafter  %+v", by, before, after)
		}
	}
}

func TestToolMeter(t *testing.T) {
	now := time.Now().UTC()
	dir := meterLedger(t, toolLedger(now)...)
	// What the harness reported: how long t1 and t3 took.
	collector, err := ledger.OpenWriter(dir, "collector")
	if err != nil {
		t.Fatal(err)
	}
	for call, ms := range map[string]int64{"t1": 4000, "t3": 250} {
		collector.Write(ledger.Line{Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "0b61f1d5-one", Call: call, DurationMs: ms, At: now.Add(-110 * time.Minute)})
	}
	_ = collector.Close()

	report, err := ToolMeter(dir, MeterOptions{By: MeterByTool, Since: now.Add(-24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	want := []ToolRow{
		{Tool: "Bash", Calls: 2, Failed: 1, Timed: 1, DurationMs: 4000},
		{Server: "slack", Tool: "search", Calls: 1, Timed: 1, DurationMs: 250},
	}
	if !reflect.DeepEqual(report.Rows, want) {
		t.Errorf("rows %+v\nwant %+v", report.Rows, want)
	}
	if report.Total != (ToolRow{Calls: 3, Failed: 1, Timed: 2, DurationMs: 4250}) || report.NotReturned != 1 || report.Files != 2 || report.Incomplete {
		t.Errorf("total %+v, not returned %d, files %d, incomplete %v", report.Total, report.NotReturned, report.Files, report.Incomplete)
	}

	// Everything recorded; one session by the start of its id.
	all, _ := ToolMeter(dir, MeterOptions{By: MeterByTool})
	if all.Total.Calls != 4 || len(all.Rows) != 2 || all.Rows[0].Tool != "Bash" || all.Rows[1].Calls != 2 {
		t.Errorf("all: %+v", all)
	}
	one, err := ToolMeter(dir, MeterOptions{By: MeterByTool, Session: "7c2a"})
	if err != nil || one.Total.Calls != 1 || one.Rows[0].Server != "slack" {
		t.Errorf("one session: %+v, %v", one, err)
	}
	// A start that names two sessions is refused, as the meter refuses it.
	two := meterLedger(t,
		ledger.Line{Kind: ledger.KindToolCall, Session: "abc-1", Call: "x", ToolName: "Bash", Outcome: ledger.OutcomeOK, At: now},
		ledger.Line{Kind: ledger.KindToolCall, Session: "abc-2", Call: "y", ToolName: "Bash", Outcome: ledger.OutcomeOK, At: now})
	if _, err := ToolMeter(two, MeterOptions{By: MeterByTool, Session: "abc"}); !errors.Is(err, ErrAmbiguousSession) {
		t.Errorf("two sessions under one start: %v", err)
	}
	// No ledger yet: an empty report, and no folder made by asking.
	none := filepath.Join(t.TempDir(), "ledger")
	empty, err := ToolMeter(none, MeterOptions{By: MeterByTool})
	if err != nil || empty.Files != 0 || empty.Rows == nil || len(empty.Rows) != 0 {
		t.Errorf("no ledger: %+v, %v", empty, err)
	}
	if _, err := ToolMeter(none, MeterOptions{}); err != nil {
		t.Error(err)
	}
	if opts, err := ParseMeterOptions("7d", "tool", "", now); err != nil || opts.By != MeterByTool {
		t.Errorf("by tool: %+v, %v", opts, err)
	}
}
