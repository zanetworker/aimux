package controller

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func TestSessionActivity_SpansOnOneClock(t *testing.T) {
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	dir := timelineLedger(t, base)
	act, err := SessionWaterfall(dir, "0b61f1d5-full")
	if err != nil {
		t.Fatal(err)
	}
	if act.Version != WaterfallVersion || act.Session.ID != "0b61f1d5-full-session-id" {
		t.Fatalf("%+v", act.Session)
	}
	// The agents, flat, each with how deep it sits and its totals: the profile's tree, ready to draw.
	var agents []string
	for _, a := range act.Agents {
		agents = append(agents, strings.Repeat(">", a.Depth)+a.ID)
	}
	if got := strings.Join(agents, " "); got != "root >a1 >a2 >>a3" {
		t.Errorf("agents %s", got)
	}
	if act.Agents[0].Total.ModelCalls != 8 || act.Agents[2].Total.ModelCalls != 4 || act.Agents[1].Type != "general-purpose" {
		t.Errorf("agent totals %+v", act.Agents)
	}
	span := func(id string) WaterfallSpan {
		for _, s := range act.Spans {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("no span %s", id)
		return WaterfallSpan{}
	}
	// A model call runs from when it arrived for as long as it took.
	if m := span("m1"); !m.Start.Equal(base.Add(time.Second)) || m.End.Sub(m.Start) != 900*time.Millisecond || !m.Timed || m.Depth != 0 || m.Kind != TimelineModel || m.Name != "claude-opus-5-5" {
		t.Errorf("m1 %+v", m)
	}
	// A tool call is known by when its result came back: with a duration it started that long before, and it
	// sits one step under the agent that made it, named after the model call that asked for it.
	// (the report in the fixture is stamped at(3), when the harness says it finished)
	if b := span("t-bash"); !b.End.Equal(base.Add(3*time.Second)) || b.End.Sub(b.Start) != 1800*time.Millisecond || !b.Timed || b.Depth != 1 || b.AskedBy != "m1" || b.ErrorType != "ShellError" {
		t.Errorf("t-bash %+v", b)
	}
	// Without one it is a moment, not a stretch: nothing is drawn that was not measured.
	if m := span("t-mcp"); m.Timed || !m.Start.Equal(m.End) || m.Server != "slack" {
		t.Errorf("t-mcp %+v", m)
	}
	// A subagent's calls sit under its agent's depth; a nested one's deeper.
	if span("m-a1-1").Depth != 1 || span("t-read").Depth != 2 || span("m-a3-1").Depth != 2 || span("t-grep").Depth != 3 {
		t.Errorf("depths: %d %d %d %d", span("m-a1-1").Depth, span("t-read").Depth, span("m-a3-1").Depth, span("t-grep").Depth)
	}
	if !act.Start.Equal(base.Add(time.Second)) || !act.End.Equal(base.Add(14*time.Second+900*time.Millisecond)) {
		t.Errorf("the session runs %s to %s", act.Start, act.End)
	}
	if len(act.Turns) != 1 || act.Turns[0].Turn != "1" || act.Turns[0].Spans != len(act.Spans) {
		t.Errorf("turns %+v", act.Turns)
	}
	if _, err := SessionWaterfall(dir, "nope"); !errors.Is(err, ErrNoSession) {
		t.Errorf("unknown session: %v", err)
	}
}

func TestActivity_WindowIsOneTurnOrAll(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	call := func(turn, id string, at time.Duration, asks ...string) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: "s-1", Agent: ledger.AgentRoot, Turn: turn, Call: id, At: now.Add(at), DurationMs: 2000, Outcome: ledger.OutcomeOK, Asks: asks}
	}
	dir := meterLedger(t,
		call("1", "m1", 0, "t1"),
		ledger.Line{Kind: ledger.KindToolCall, Session: "s-1", Agent: ledger.AgentRoot, Turn: "1", Call: "t1", At: now.Add(5 * time.Second), ToolName: "Bash", Outcome: ledger.OutcomeOK},
		call("2", "m2", time.Hour),
		call("10", "m3", 2*time.Hour),
	)
	act, err := SessionWaterfall(dir, "s-1")
	if err != nil {
		t.Fatal(err)
	}
	// Turns in the order they happened, not as text sorts them.
	var turns []string
	for _, turn := range act.Turns {
		turns = append(turns, turn.Turn)
	}
	if strings.Join(turns, ",") != "1,2,10" {
		t.Errorf("turns %v", turns)
	}
	// One turn: its own spans, on its own stretch of time, so an hour of waiting does not flatten every bar.
	start, end, spans := act.Window("1")
	if len(spans) != 2 || !start.Equal(now) || !end.Equal(now.Add(5*time.Second)) {
		t.Errorf("turn 1: %d spans, %s to %s", len(spans), start, end)
	}
	if _, _, spans := act.Window("10"); len(spans) != 1 || spans[0].ID != "m3" {
		t.Errorf("turn 10: %+v", spans)
	}
	if start, end, spans := act.Window(""); len(spans) != 4 || !start.Equal(act.Start) || !end.Equal(act.End) {
		t.Errorf("all: %d spans", len(spans))
	}
	if _, _, spans := act.Window("99"); len(spans) != 0 {
		t.Errorf("a turn that is not there: %+v", spans)
	}
}

func TestSpanBars(t *testing.T) {
	start := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return start.Add(time.Duration(s * float64(time.Second))) }
	spans := []WaterfallSpan{
		{ID: "whole", Start: at(0), End: at(10), Timed: true},
		{ID: "first-half", Start: at(0), End: at(5), Timed: true},
		{ID: "last-tenth", Start: at(9), End: at(10), Timed: true},
		{ID: "tiny", Start: at(5), End: at(5.001), Timed: true},
		{ID: "moment", Start: at(7.5), End: at(7.5)},
		{ID: "before", Start: at(-5), End: at(2), Timed: true},
		{ID: "after", Start: at(20), End: at(30), Timed: true},
	}
	bars := SpanBars(spans, at(0), at(10), 40)
	want := []Bar{
		{From: 0, Len: 40},
		{From: 0, Len: 20},
		{From: 36, Len: 4},
		{From: 20, Len: 1},              // too short to see is still one column: it happened
		{From: 30, Len: 1, Point: true}, // not measured: a mark where it returned
		{From: 0, Len: 8},               // cut at the window's edges
		{From: 39, Len: 1},
	}
	for i := range want {
		if bars[i] != want[i] {
			t.Errorf("%s: %+v, want %+v", spans[i].ID, bars[i], want[i])
		}
	}
	// A window with no length, and no room, still give a bar inside what there is.
	for _, b := range SpanBars(spans[:1], at(0), at(0), 40) {
		if b.From != 0 || b.Len != 1 {
			t.Errorf("an empty window: %+v", b)
		}
	}
	if got := SpanBars(spans, at(0), at(10), 0); len(got) != len(spans) || got[0].Len != 0 {
		t.Errorf("no columns: %+v", got[0])
	}
}

// Two tools the model asked for together: the proxy sees both results at once, when the slower one is done. Each
// bar ends where the harness said that call finished, so the quick one is not drawn as if it ended with the slow.
func TestSessionWaterfall_ParallelToolsEndWhereEachFinished(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	dir := meterLedger(t,
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-par", Agent: ledger.AgentRoot, Turn: "1", Call: "m1", At: now, DurationMs: 1000, Outcome: ledger.OutcomeOK, Asks: []string{"quick", "slow"}},
		ledger.Line{Kind: ledger.KindToolCall, Session: "s-par", Agent: ledger.AgentRoot, Turn: "1", Call: "quick", At: now.Add(11 * time.Second), ToolName: "Read", Outcome: ledger.OutcomeOK},
		ledger.Line{Kind: ledger.KindToolCall, Session: "s-par", Agent: ledger.AgentRoot, Turn: "1", Call: "slow", At: now.Add(11 * time.Second), ToolName: "Bash", Outcome: ledger.OutcomeOK},
	)
	collector, err := ledger.OpenWriter(dir, "collector")
	if err != nil {
		t.Fatal(err)
	}
	collector.Write(ledger.Line{Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "s-par", Call: "quick", DurationMs: 500, At: now.Add(1500 * time.Millisecond)})
	collector.Write(ledger.Line{Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "s-par", Call: "slow", DurationMs: 10000, At: now.Add(11 * time.Second)})
	_ = collector.Close()
	act, err := SessionWaterfall(dir, "s-par")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range act.Spans {
		switch s.ID {
		case "quick":
			if !s.Start.Equal(now.Add(time.Second)) || !s.End.Equal(now.Add(1500*time.Millisecond)) {
				t.Errorf("the quick tool runs %s to %s", s.Start.Sub(now), s.End.Sub(now))
			}
		case "slow":
			if !s.Start.Equal(now.Add(time.Second)) || !s.End.Equal(now.Add(11*time.Second)) {
				t.Errorf("the slow tool runs %s to %s", s.Start.Sub(now), s.End.Sub(now))
			}
		}
	}
}

// A screen that draws in fractions (the dashboard) and one that draws in columns (the TUI) place a span the same:
// the columns are the fractions, rounded outward.
func TestWaterfall_PlaceAgreesWithTheColumns(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	call := func(turn, id string, at, took time.Duration) ledger.Line {
		return ledger.Line{Kind: ledger.KindModelCall, Session: "s-1", Agent: ledger.AgentRoot, Turn: turn, Call: id, At: now.Add(at), DurationMs: took.Milliseconds(), Outcome: ledger.OutcomeOK}
	}
	dir := meterLedger(t,
		call("1", "m1", 0, 4*time.Second),
		ledger.Line{Kind: ledger.KindToolCall, Session: "s-1", Agent: ledger.AgentRoot, Turn: "1", Call: "t1", At: now.Add(7 * time.Second), ToolName: "Bash", Outcome: ledger.OutcomeOK},
		call("1", "m2", 8*time.Second, 2*time.Second),
		call("2", "m3", time.Hour, time.Second),
	)
	act, err := SessionWaterfall(dir, "s-1")
	if err != nil {
		t.Fatal(err)
	}
	win := act.Place("1")
	if win.Turn != "1" || win.Index != 1 || win.Of != 2 || len(win.Spans) != 3 || !win.Start.Equal(now) || !win.End.Equal(now.Add(10*time.Second)) {
		t.Fatalf("window %+v", win)
	}
	if m := win.Spans[0]; m.ID != "m1" || m.Left != 0 || m.Width != 0.4 {
		t.Errorf("m1 at %v for %v", m.Left, m.Width)
	}
	if p := win.Spans[1]; p.ID != "t1" || p.Left != 0.7 || p.Width != 0 || p.Timed {
		t.Errorf("an untimed call is a point: %+v", p)
	}
	if m := win.Spans[2]; m.Left != 0.8 || m.Width < 0.199 || m.Width > 0.201 {
		t.Errorf("m2 at %v for %v", m.Left, m.Width)
	}
	_, _, spans := act.Window("1")
	for _, cols := range []int{40, 77, 120} {
		for i, bar := range SpanBars(spans, win.Start, win.End, cols) {
			p := win.Spans[i]
			if from := min(int(p.Left*float64(cols)), max(cols-1, 0)); cols > 0 && bar.From != from {
				t.Errorf("%d columns, %s: column %d, fraction %v gives %d", cols, p.ID, bar.From, p.Left, from)
			}
		}
	}
	// "latest" is the last turn, where a running session is; empty is the whole session; an unknown turn is empty.
	if win := act.Place("latest"); win.Turn != "2" || win.Index != 2 || len(win.Spans) != 1 || !win.Latest {
		t.Errorf("latest: %+v", win)
	}
	if win := act.Place(""); win.Turn != "" || len(win.Spans) != 4 || win.Index != 0 || win.Of != 2 {
		t.Errorf("all: %+v", win)
	}
	if win := act.Place("99"); len(win.Spans) != 0 || win.Spans == nil {
		t.Errorf("unknown turn: %+v", win)
	}
	page, err := SessionWaterfallPage(dir, "s-1", "latest")
	if err != nil || page.Window.Turn != "2" || len(page.Spans) != 4 || page.Version != WaterfallVersion {
		t.Errorf("page: %+v %v", page.Window, err)
	}
}
