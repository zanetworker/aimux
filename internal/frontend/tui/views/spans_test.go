package views

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
)

func testWaterfall() controller.Waterfall {
	t0 := time.Date(2026, 11, 28, 13, 49, 34, 0, time.Local)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	yes := true
	return controller.Waterfall{
		Session: controller.TimelineSession{ID: "0b61f1d5-full-session-id", Harness: "claude-code", HarnessVersion: "2.1.332", Place: "host"},
		Agents: []controller.WaterfallAgent{
			{ID: "root", Total: controller.ProfileSums{ModelCalls: 3, Reasoned: 1, NotReasoned: 2, InputTokens: 149000, OutputTokens: 646, ToolCalls: 4, ToolFailed: 1, ToolTimed: 3, ToolMs: 7130}},
			{ID: "a5cc4826e23", Parent: "root", Type: "general-purpose", Depth: 1, Total: controller.ProfileSums{ModelCalls: 1, NotReasoned: 1, InputTokens: 71000, OutputTokens: 80, ToolCalls: 1, ToolTimed: 1, ToolMs: 30}},
		},
		Spans: []controller.WaterfallSpan{
			{ID: "m1", Kind: controller.TimelineModel, Agent: "root", Name: "claude-sonnet-5-5", Turn: "1", Start: at(0), End: at(4), Timed: true, Outcome: "ok", Reasoned: &yes, InputTokens: 67000, OutputTokens: 161, Learned: "seen"},
			{ID: "t1", Kind: controller.TimelineTool, Agent: "root", Depth: 1, Name: "Bash", Turn: "1", Start: at(4), End: at(8), Timed: true, Outcome: "ok", AskedBy: "m1", Learned: "seen"},
			{ID: "t2", Kind: controller.TimelineTool, Agent: "root", Depth: 1, Name: "Bash", Turn: "1", Start: at(4), End: at(7), Timed: true, Outcome: "error", ErrorType: "ShellError", AskedBy: "m1"},
			{ID: "t3", Kind: controller.TimelineTool, Agent: "root", Depth: 1, Name: "list_sessions", Server: "aimux", Turn: "1", Start: at(12), End: at(12), Outcome: "ok", AskedBy: "m1"},
			{ID: "m2", Kind: controller.TimelineModel, Agent: "a5cc4826e23", Depth: 1, Name: "claude-haiku-5-5", Turn: "1", Start: at(12), End: at(14), Timed: true, Outcome: "ok", InputTokens: 71000, OutputTokens: 80},
			{ID: "m3", Kind: controller.TimelineModel, Agent: "root", Name: "claude-sonnet-5-5", Turn: "2", Start: at(3600), End: at(3602), Timed: true, Outcome: "ok", InputTokens: 428, OutputTokens: 3},
		},
		Turns: []controller.WaterfallTurn{{Turn: "1", Start: at(0), End: at(16), Spans: 5}, {Turn: "2", Start: at(3600), End: at(3602), Spans: 1}},
		Start: at(0), End: at(3602), NotSeen: []string{}, NotReturned: []string{"t9"},
	}
}

// barOf is the bar part of the line that holds label: where its marks start and how many there are.
func barOf(t *testing.T, view, label string) (from, n int, mark string) {
	t.Helper()
	for _, line := range strings.Split(view, "\n") {
		if !strings.Contains(line, label) {
			continue
		}
		runes := []rune(line)
		for i, r := range runes {
			if r == '█' {
				if n == 0 {
					from, mark = i, string(r)
				}
				n++
			}
		}
		return from, n, mark
	}
	t.Fatalf("no line with %q in:\n%s", label, view)
	return 0, 0, ""
}

func TestActivityView_DrawsTheTurnAsAWaterfall(t *testing.T) {
	v := NewWaterfallView()
	v.SetSize(140, 40)
	v.SetWaterfall(testWaterfall())
	v.ShowTurn("1")
	view := v.View()
	for _, want := range []string{
		"0b61f1d5-full-session-id", "claude-code 2.1.332", "host",
		"AGENT", "MODEL CALLS", "REASONED", "TOOL TIME",
		"general-purpose", "1 of 3", "7.1s (3 of 4)",
		"Turn 1 of 2", "16.0s",
		"claude-sonnet-5-5 · reasoned", "aimux: list_sessions", "ShellError",
		"1 tool call a model asked for never came back",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q in:\n%s", want, view)
		}
	}
	// The second turn's call is not in this window.
	if strings.Count(view, "claude-sonnet-5-5") != 1 {
		t.Errorf("another turn's call is drawn:\n%s", view)
	}
	// Bars sit on one axis: the model call first, both tools it asked for starting where it ended and overlapping
	// each other, the longer one longer.
	mFrom, mLen, _ := barOf(t, view, "claude-sonnet-5-5")
	okFrom, okLen, _ := barOf(t, view, "Bash  ")
	errFrom, errLen, _ := barOf(t, view, "ShellError")
	near := func(a, b int) bool { return a-b <= 1 && b-a <= 1 } // a column either way is rounding
	if mLen == 0 || !near(okFrom, mFrom+mLen) || errFrom != okFrom || okLen <= errLen || !near(okLen, mLen) {
		t.Errorf("model %d+%d, bash %d+%d, failed bash %d+%d", mFrom, mLen, okFrom, okLen, errFrom, errLen)
	}
	// A call nobody timed is a mark, not a bar.
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "aimux: list_sessions") && (strings.Contains(line, "█") || !strings.HasSuffix(strings.TrimRight(line, " "), "·")) {
			t.Errorf("an untimed call is not a single mark: %q", line)
		}
	}
	// Whole session: both turns on one axis.
	v.ShowTurn("")
	if view = v.View(); strings.Count(view, "claude-sonnet-5-5") != 2 || !strings.Contains(view, "Whole session") {
		t.Errorf("whole session:\n%s", view)
	}
}

func TestActivityView_FollowsMovesAndFits(t *testing.T) {
	v := NewWaterfallView()
	v.SetSize(140, 40)
	if !strings.Contains(v.View(), "Reading") {
		t.Errorf("before anything is read: %q", v.View())
	}
	act := testWaterfall()
	v.SetWaterfall(act)
	// It opens on the latest turn, and stays on the latest as the session goes on.
	if !strings.Contains(v.View(), "Turn 2 of 2") {
		t.Errorf("it did not open on the latest turn:\n%s", v.View())
	}
	act.Turns = append(act.Turns, controller.WaterfallTurn{Turn: "3", Start: act.End, End: act.End.Add(time.Second), Spans: 1})
	act.Spans = append(act.Spans, controller.WaterfallSpan{ID: "m4", Kind: controller.TimelineModel, Agent: "root", Name: "claude-opus-5-5", Turn: "3", Start: act.End, End: act.End.Add(time.Second), Timed: true})
	v.SetWaterfall(act)
	if !strings.Contains(v.View(), "Turn 3 of 3") || !strings.Contains(v.View(), "claude-opus-5-5") {
		t.Errorf("it did not follow the new turn:\n%s", v.View())
	}
	// Once the owner steps back it stays where they put it.
	v.StepTurn(-1)
	v.SetWaterfall(act)
	if !strings.Contains(v.View(), "Turn 2 of 3") {
		t.Errorf("it left the turn the owner chose:\n%s", v.View())
	}
	v.StepTurn(-5)
	if !strings.Contains(v.View(), "Turn 1 of 3") {
		t.Errorf("stepping past the first turn:\n%s", v.View())
	}
	// The cursor names a span, for the detail line and for jumping to it in the trace.
	v.Move(1)
	if sel := v.Selected(); sel == nil || sel.ID != "t1" || !strings.Contains(v.View(), "asked by m1") {
		t.Errorf("selected %+v\n%s", v.Selected(), v.View())
	}
	v.Move(100)
	if sel := v.Selected(); sel == nil || sel.ID != "m2" {
		t.Errorf("past the end: %+v", v.Selected())
	}
	// A short and narrow screen: every line fits, and the selected row is on it.
	v.SetSize(60, 12)
	lines := strings.Split(strings.TrimRight(v.View(), "\n"), "\n")
	if len(lines) > 12 {
		t.Errorf("%d lines on a 12-line screen", len(lines))
	}
	for _, line := range lines {
		if n := len([]rune(line)); n > 60 {
			t.Errorf("a %d-column line on a 60-column screen: %q", n, line)
		}
	}
	if !strings.Contains(v.View(), "claude-ha") {
		t.Errorf("the selected row is off the screen:\n%s", v.View())
	}
	// A session the proxy never saw says so.
	v.SetSize(140, 40)
	v.SetWaterfall(controller.Waterfall{Session: controller.TimelineSession{ID: "ffff"}, NotSeen: []string{"model calls", "tool calls"}})
	if !strings.Contains(v.View(), "no record of this session's model calls or tool calls") {
		t.Errorf("not seen:\n%s", v.View())
	}
	v.SetError("no such session in the ledger: \"abc\"")
	if !strings.Contains(v.View(), "no such session in the ledger") {
		t.Errorf("an error:\n%s", v.View())
	}
}

// A session with many subagents keeps the table short and says how many it left out.
func TestWaterfallView_ManyAgentsDoNotPushTheCallsOff(t *testing.T) {
	act := testWaterfall()
	for i := range 20 {
		act.Agents = append(act.Agents, controller.WaterfallAgent{ID: "sub-" + string(rune('a'+i)), Parent: "root", Depth: 1})
	}
	v := NewWaterfallView()
	v.SetSize(140, 30)
	v.SetWaterfall(act)
	view := v.View()
	if !strings.Contains(view, "and 16 more agents") || strings.Contains(view, "sub-t") || !strings.Contains(view, "claude-sonnet-5-5") {
		t.Errorf("many agents:\n%s", view)
	}
	if n := len(strings.Split(strings.TrimRight(view, "\n"), "\n")); n > 30 {
		t.Errorf("%d lines on a 30-line screen", n)
	}
}

// A session whose only call failed: the row says why, the detail line says with what, and a line over the table
// says what the session is, since one red bar alone tells nothing.
func TestWaterfallView_AFailedCallSaysWhy(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 11, 53, 24, 0, time.Local)
	act := controller.Waterfall{
		Session: controller.TimelineSession{ID: "ec124601-8ba6", Harness: "claude-code", Place: "host"},
		Agents:  []controller.WaterfallAgent{{ID: "root", Total: controller.ProfileSums{ModelCalls: 1}}},
		Spans: []controller.WaterfallSpan{{ID: "mc_DCXG", Kind: controller.TimelineModel, Agent: "root", Turn: "1", Start: t0,
			End: t0.Add(163 * time.Millisecond), Timed: true, Outcome: "upstream_error", UsageUnknown: true, Engine: "anthropic",
			Asked: "claude-opus-5-5", Status: 429, Limit: "short", RequestID: "req_011Chk", TTFBMs: 163,
			Reason: "429 rate limited (short-term limit)"}},
		Turns: []controller.WaterfallTurn{{Turn: "1", Start: t0, End: t0.Add(163 * time.Millisecond), Spans: 1}},
		Start: t0, End: t0.Add(163 * time.Millisecond), NotSeen: []string{}, NotReturned: []string{},
	}
	v := NewWaterfallView()
	v.SetSize(160, 30)
	v.SetWaterfall(act)
	out := v.View()
	for _, want := range []string{
		"claude-opus-5-5",                     // the row names the model asked for when none answered
		"429 rate limited (short-term limit)", // why, on the row
		"anthropic",                           // the detail line: which engine
		"req_011Chk",                          // and the engine's request id
		"1 model call, failed: 429 rate limited (short-term limit)", // what the session is
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "upstream_error") {
		t.Errorf("the raw outcome is shown where the reason should be:\n%s", out)
	}
}

// A list longer than the screen says how many rows are above and below, so a cut-off list does not look like an
// axis with nothing on its right.
func TestWaterfallView_SaysWhatIsOffTheScreen(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 17, 19, 28, 0, time.Local)
	act := controller.Waterfall{Session: controller.TimelineSession{ID: "b70a5086"},
		Agents:  []controller.WaterfallAgent{{ID: "root", Total: controller.ProfileSums{ModelCalls: 40}}},
		NotSeen: []string{}, NotReturned: []string{}}
	for i := range 40 {
		at := t0.Add(time.Duration(i) * time.Minute)
		act.Spans = append(act.Spans, controller.WaterfallSpan{ID: fmt.Sprintf("m%02d", i), Kind: controller.TimelineModel, Agent: "root",
			Name: "claude-opus-5-5", Turn: "1", Start: at, End: at.Add(30 * time.Second), Timed: true, Outcome: "ok"})
	}
	act.Turns = []controller.WaterfallTurn{{Turn: "1", Start: t0, End: t0.Add(40 * time.Minute), Spans: 40}}
	act.Start, act.End = t0, t0.Add(40*time.Minute)
	v := NewWaterfallView()
	v.SetSize(140, 24)
	v.SetWaterfall(act)
	if out := v.View(); !strings.Contains(out, "more below") || strings.Contains(out, "above") {
		t.Errorf("at the top: want a count below and none above:\n%s", out)
	}
	v.Move(39)
	if out := v.View(); !strings.Contains(out, "above") || strings.Contains(out, "more below") {
		t.Errorf("at the bottom: want a count above and none below:\n%s", out)
	}
	if lines := strings.Split(strings.TrimRight(v.View(), "\n"), "\n"); len(lines) > 24 {
		t.Errorf("%d lines on a 24-line screen", len(lines))
	}
}

// A session with three model calls or more needs no line saying what it is.
func TestWaterfallView_NoFewCallsLineForALongerSession(t *testing.T) {
	v := NewWaterfallView()
	v.SetSize(140, 40)
	v.SetWaterfall(testWaterfall()) // three model calls
	if out := v.View(); strings.Contains(out, "model call,") || strings.Contains(out, "model calls;") {
		t.Errorf("a three-call session got the few-calls line:\n%s", out)
	}
}

func TestSpanDetailLine(t *testing.T) {
	failed := controller.WaterfallSpan{ID: "mc_DCXG", Kind: controller.TimelineModel, Engine: "anthropic", Asked: "claude-opus-5-5",
		Reason: "429 rate limited (short-term limit)", TTFBMs: 163, RequestID: "req_011Chk", UsageUnknown: true, Learned: "seen"}
	if got, want := spanDetailLine(failed), "mc_DCXG · 429 rate limited (short-term limit) · anthropic · first byte 163ms · req_011Chk · seen"; got != want {
		t.Errorf("failed call:\n got %q\nwant %q", got, want) // no model answered: no "asked for", no tokens
	}
	answered := controller.WaterfallSpan{ID: "m1", Kind: controller.TimelineModel, Name: "codex:gpt-6.2-sol", Asked: "claude-sonnet-5-5",
		InputTokens: 1000, CachedTokens: 2000, OutputTokens: 30}
	if got, want := spanDetailLine(answered), "m1 · asked for claude-sonnet-5-5 · 1.0K in, 2.0K cached, 30 out"; got != want {
		t.Errorf("answered call:\n got %q\nwant %q", got, want)
	}
	// A slow upload sits beside the first byte, so the two can be told apart.
	heavy := controller.WaterfallSpan{ID: "m2", Kind: controller.TimelineModel, Engine: "anthropic", TTFBMs: 31_000,
		Request: "request 50.1 MB, 178 images, uploaded in 27.4s", UsageUnknown: true}
	if got, want := spanDetailLine(heavy), "m2 · anthropic · first byte 31.0s · request 50.1 MB, 178 images, uploaded in 27.4s"; got != want {
		t.Errorf("heavy call:\n got %q\nwant %q", got, want)
	}
	tool := controller.WaterfallSpan{ID: "t1", Kind: controller.TimelineTool, AskedBy: "m1", Reason: "ShellError"}
	if got, want := spanDetailLine(tool), "t1 · ShellError · asked by m1"; got != want {
		t.Errorf("tool call:\n got %q\nwant %q", got, want)
	}
}

// A screen with room for one row shows that row, not a line about the others in its place.
func TestWaterfallView_OneRowScreenKeepsTheRow(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 17, 0, 0, 0, time.Local)
	act := controller.Waterfall{Session: controller.TimelineSession{ID: "b70a5086"}, NotSeen: []string{}, NotReturned: []string{},
		Agents: []controller.WaterfallAgent{{ID: "root", Total: controller.ProfileSums{ModelCalls: 9}}}}
	for i := range 9 {
		at := t0.Add(time.Duration(i) * time.Minute)
		act.Spans = append(act.Spans, controller.WaterfallSpan{ID: fmt.Sprintf("m%d", i), Kind: controller.TimelineModel, Agent: "root",
			Name: "claude-opus-5-5", Turn: "1", Start: at, End: at.Add(time.Second), Timed: true, Outcome: "ok"})
	}
	act.Turns = []controller.WaterfallTurn{{Turn: "1", Start: t0, End: t0.Add(9 * time.Minute), Spans: 9}}
	act.Start, act.End = t0, t0.Add(9*time.Minute)
	v := NewWaterfallView()
	v.SetSize(140, 5)
	v.SetWaterfall(act)
	if out := v.View(); !strings.Contains(out, "claude-opus-5-5") {
		t.Errorf("no call row on a five-line screen:\n%s", out)
	}
}

func TestFewCallsLine(t *testing.T) {
	ok := controller.WaterfallSpan{Kind: controller.TimelineModel, Outcome: "ok"}
	bad := controller.WaterfallSpan{Kind: controller.TimelineModel, Outcome: "upstream_error", Reason: "529 overloaded"}
	tool := controller.WaterfallSpan{Kind: controller.TimelineTool, Outcome: "ok"}
	cases := []struct {
		spans []controller.WaterfallSpan
		want  string
	}{
		{[]controller.WaterfallSpan{ok}, "1 model call, answered"},
		{[]controller.WaterfallSpan{ok, tool, bad}, "2 model calls; the last, failed: 529 overloaded"},
		{[]controller.WaterfallSpan{ok, ok, ok}, ""},
		{[]controller.WaterfallSpan{tool}, ""},
	}
	for _, c := range cases {
		if got := fewCallsLine(c.spans); got != c.want {
			t.Errorf("fewCallsLine = %q; want %q", got, c.want)
		}
	}
}

// A list that fits exactly needs no line about what is off the screen.
func TestWaterfallView_AListThatFitsHasNoMoreLine(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 17, 0, 0, 0, time.Local)
	build := func(n int) controller.Waterfall {
		act := controller.Waterfall{Session: controller.TimelineSession{ID: "b70a5086"}, NotSeen: []string{}, NotReturned: []string{},
			Agents: []controller.WaterfallAgent{{ID: "root", Total: controller.ProfileSums{ModelCalls: n}}}}
		for i := range n {
			at := t0.Add(time.Duration(i) * time.Minute)
			act.Spans = append(act.Spans, controller.WaterfallSpan{ID: fmt.Sprintf("m%d", i), Kind: controller.TimelineModel, Agent: "root",
				Name: "claude-opus-5-5", Turn: "1", Start: at, End: at.Add(time.Second), Timed: true, Outcome: "ok"})
		}
		act.Turns = []controller.WaterfallTurn{{Turn: "1", Start: t0, End: t0.Add(time.Duration(n) * time.Minute), Spans: n}}
		act.Start, act.End = t0, t0.Add(time.Duration(n)*time.Minute)
		return act
	}
	v := NewWaterfallView()
	v.SetSize(140, 30)
	// Find the most rows that fit without a cut, then check that many shows no line and one more shows one.
	fits := 0
	for n := 3; n < 30; n++ {
		v.SetWaterfall(build(n))
		if strings.Contains(v.View(), "more below") {
			break
		}
		fits = n
	}
	v.SetWaterfall(build(fits))
	if out := v.View(); strings.Contains(out, "more below") || strings.Count(out, "claude-opus-5-5") != fits {
		t.Errorf("%d rows that fit: want them all and no line:\n%s", fits, out)
	}
	// The line takes a row's place, so it never hides just one row: when it first appears, two are below.
	v.SetWaterfall(build(fits + 1))
	if out := v.View(); !strings.Contains(out, "↓ 2 more below") {
		t.Errorf("%d rows: want the line to hide two rows:\n%s", fits+1, out)
	}
}
