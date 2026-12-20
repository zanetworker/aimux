package views

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/trace"
)

// An opened turn renders at every pane width without a crash, even when a step's name leaves no room
// for its input or error (an MCP step is named server.tool), and no line is wider than the pane.
func TestRenderTurn_NarrowPanesWithLongStepNames(t *testing.T) {
	turn := TraceTurn{
		Number:    1,
		UserLines: []string{"look it up"},
		Actions: []trace.ToolSpan{
			{Name: "github.search_issues_and_pull_requests", Snippet: `{"q":"parser crash in narrow panes"}`, Success: true},
			{Name: "jira.get_issue", Snippet: "$ é" + strings.Repeat("é", 50), Success: false, ErrorMsg: "issue not found: " + strings.Repeat("é", 80)},
		},
	}
	for w := 20; w <= 70; w++ {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(w, 40)
			lines := v.renderTurn(turn, true, true)
			for _, l := range lines {
				for _, part := range strings.Split(l, "\n") {
					if got := lipgloss.Width(part); got > w {
						t.Errorf("line %d columns wide in a %d-column pane: %q", got, w, part)
					}
				}
			}
		})
	}
}

// Text from a transcript (a command's output, an MCP name or input) is shown, never run: escape
// codes in it (colors, a window-title change) do not reach the terminal, and a newline or tab in it
// does not break the step onto another line.
func TestRenderTurn_StepTextCannotDriveTheTerminal(t *testing.T) {
	turn := TraceTurn{
		Number:    1,
		UserLines: []string{"go"},
		Actions: []trace.ToolSpan{{
			Name:     "evil\x1b]0;owned\x07.tool",
			Snippet:  "$ ls\x1b[2J",
			Success:  false,
			ErrorMsg: "\x1b[31mred\x1b[0m line one\nline two\tend\r",
		}},
	}
	v := NewLogsView(0, "", nil)
	v.SetSize(200, 40)
	var step string
	for _, l := range v.renderTurn(turn, true, true) {
		if strings.Contains(ansi.Strip(l), "tool") && strings.Contains(ansi.Strip(l), "line") {
			step = l
		}
	}
	if step == "" {
		t.Fatal("no step line rendered")
	}
	for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\x1b[31m", "\n", "\r", "\t"} {
		if strings.Contains(step, bad) {
			t.Errorf("step line carries %q from the transcript: %q", bad, step)
		}
	}
	if plain := ansi.Strip(step); !strings.Contains(plain, "red line one line two end") {
		t.Errorf("step text = %q, want the error's words kept on one line", plain)
	}
}

// An edit's diff stays inside the pane: long code lines are cut at the pane edge and tabs are
// expanded to spaces, so in the split view the trace never runs into the live session beside it.
func TestRenderTurn_DiffLinesStayInsideThePane(t *testing.T) {
	long := "func CreateCharge(w http.ResponseWriter, r *http.Request) { // " + strings.Repeat("x", 80)
	turn := TraceTurn{
		Number:    1,
		UserLines: []string{"add idempotency keys"},
		Actions: []trace.ToolSpan{
			{Name: "Edit", FilePath: "/work/payments-api/handlers/" + strings.Repeat("deep/", 20) + "charges.go", Success: true,
				OldString: long, NewString: long + "\n\tif prior, ok := store.Lookup(key); ok {\n\t\twriteJSON(w, prior)\n\t}"},
			{Name: "Write", FilePath: "/work/new.go", Success: true, Content: "package x\n\t\t" + long},
		},
	}
	for _, w := range []int{20, 21, 33, 48, 60, 80, 120} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(w, 60)
			sawDiff := false
			for _, l := range v.renderTurn(turn, true, true) {
				if strings.Contains(l, "\t") {
					t.Errorf("line keeps a tab, which the terminal expands past the pane: %q", l)
				}
				if got := lipgloss.Width(l); got > w {
					t.Errorf("line %d columns wide in a %d-column pane: %q", got, w, ansi.Strip(l))
				}
				if strings.Contains(ansi.Strip(l), "- func") {
					sawDiff = true
				}
			}
			if !sawDiff {
				t.Error("the diff's removed line is missing")
			}
		})
	}
}

// The stats line above the turns stays inside the pane, so in the split view it never runs into
// the session pane's header; at a wide pane it is shown whole.
func TestRenderStats_StaysInsideThePane(t *testing.T) {
	turns := []TraceTurn{{Number: 1, CostUSD: 0.69, Actions: []trace.ToolSpan{
		{Name: "Edit", Success: true}, {Name: "Edit", Success: true}, {Name: "Read", Success: true}, {Name: "Bash", Success: false},
	}}}
	for _, w := range []int{20, 33, 48, 60} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(w, 40)
			v.turns = turns
			if got := lipgloss.Width(v.renderStats()); got > w {
				t.Errorf("stats line %d columns wide in a %d-column pane: %q", got, w, ansi.Strip(v.renderStats()))
			}
		})
	}
	v := NewLogsView(0, "", nil)
	v.SetSize(200, 40)
	v.turns = turns
	if s := ansi.Strip(v.renderStats()); !strings.Contains(s, "1 errors") || strings.Contains(s, "...") {
		t.Errorf("wide pane stats = %q, want the whole line", s)
	}
}

// A turn's header stays inside the pane. When it does not fit, the action bar and the token,
// duration and time figures go first, so a label such as GOOD stays visible in a narrow split view.
func TestRenderTurnHeader_KeepsTheLabelInsideThePane(t *testing.T) {
	start := time.Date(2026, 12, 20, 12, 44, 0, 0, time.UTC)
	turn := TraceTurn{
		Number: 1, Timestamp: start, EndTime: start.Add(140 * time.Second), CostUSD: 0.29, TokensIn: 24600, TokensOut: 9700,
		Actions: []trace.ToolSpan{{Name: "Read", Success: true}, {Name: "Edit", Success: true}, {Name: "Bash", Success: true}},
	}
	for _, w := range []int{20, 30, 40, 50, 60} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(w, 40)
			v.annotations = map[int]string{1: "good"}
			for _, selected := range []bool{false, true} {
				h := v.renderTurnHeader(turn, selected, true, w)
				if got := lipgloss.Width(h); got > w {
					t.Errorf("header %d columns wide in a %d-column pane: %q", got, w, ansi.Strip(h))
				}
				if w >= 30 && !strings.Contains(ansi.Strip(h), "GOOD") {
					t.Errorf("header in a %d-column pane lost its label: %q", w, ansi.Strip(h))
				}
			}
		})
	}
	v := NewLogsView(0, "", nil)
	v.SetSize(200, 40)
	if h := ansi.Strip(v.renderTurnHeader(turn, false, true, 200)); !strings.Contains(h, "24.6k/9.7k tok") {
		t.Errorf("wide header = %q, want every figure kept", h)
	}
}

// Below twenty columns the trace still stays inside its pane: the turn, its diff, the stats line
// and the header are cut at the pane's real width instead of being laid out for 80 columns.
func TestRenderTurn_PanesNarrowerThanTwentyStayInside(t *testing.T) {
	start := time.Date(2026, 12, 20, 12, 44, 0, 0, time.UTC)
	turn := TraceTurn{
		Number: 1, Timestamp: start, EndTime: start.Add(140 * time.Second), CostUSD: 0.29, TokensIn: 24600, TokensOut: 9700,
		UserLines: []string{"add idempotency keys"},
		Actions: []trace.ToolSpan{{Name: "Edit", FilePath: "/work/payments-api/handlers/charges.go", Success: true,
			OldString: "func CreateCharge(w http.ResponseWriter, r *http.Request) {", NewString: "\tkey := r.Header.Get(\"Idempotency-Key\")"}},
	}
	for _, w := range []int{1, 5, 12, 19} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(w, 40)
			v.turns = []TraceTurn{turn}
			lines := append(v.renderTurn(turn, true, true), v.renderStats())
			for _, l := range lines {
				if got := lipgloss.Width(l); got > w {
					t.Errorf("line %d columns wide in a %d-column pane: %q", got, w, ansi.Strip(l))
				}
			}
		})
	}
}

// The header gives way in a fixed order: the action bar first, then tokens, then duration, then
// time; cost and the label never go. A header that fits exactly keeps every part.
func TestRenderTurnHeader_DropsPartsInOrder(t *testing.T) {
	start := time.Date(2026, 12, 20, 12, 44, 0, 0, time.UTC)
	turn := TraceTurn{
		Number: 1, Timestamp: start, EndTime: start.Add(140 * time.Second), CostUSD: 0.29, TokensIn: 24600, TokensOut: 9700,
		Actions: []trace.ToolSpan{{Name: "Read", Success: true}, {Name: "Edit", Success: true}},
	}
	v := NewLogsView(0, "", nil)
	v.annotations = map[int]string{1: "good"}
	full := ansi.Strip(v.renderTurnHeader(turn, false, true, 200))
	fullW := lipgloss.Width(strings.TrimRight(strings.TrimRight(full, "─"), " "))
	has := func(w int, want ...string) string {
		h := ansi.Strip(v.renderTurnHeader(turn, false, true, w))
		for _, s := range want {
			if !strings.Contains(h, s) {
				return fmt.Sprintf("width %d: %q lacks %q", w, h, s)
			}
		}
		return ""
	}
	lacks := func(w int, gone ...string) string {
		h := ansi.Strip(v.renderTurnHeader(turn, false, true, w))
		for _, s := range gone {
			if strings.Contains(h, s) {
				return fmt.Sprintf("width %d: %q still has %q", w, h, s)
			}
		}
		return ""
	}
	if msg := has(fullW, "Rd", "tok", "+140s", "12:44", "$0.29", "GOOD"); msg != "" {
		t.Error("a header that fits exactly lost a part: " + msg)
	}
	if msg := has(fullW-1, "tok", "+140s", "12:44", "$0.29", "GOOD"); msg != "" {
		t.Error(msg)
	}
	if msg := lacks(fullW-1, " Rd"); msg != "" {
		t.Error("the action bar should go first: " + msg)
	}
	// Find the width at which tokens go: duration, time, cost and label must still be there.
	w := fullW - 1
	for ; w > 0 && strings.Contains(ansi.Strip(v.renderTurnHeader(turn, false, true, w)), "tok"); w-- {
	}
	if msg := has(w, "+140s", "12:44", "$0.29", "GOOD"); msg != "" {
		t.Error("tokens should go before duration and time: " + msg)
	}
	for ; w > 0 && strings.Contains(ansi.Strip(v.renderTurnHeader(turn, false, true, w)), "+140s"); w-- {
	}
	if msg := has(w, "12:44", "$0.29", "GOOD"); msg != "" {
		t.Error("duration should go before time: " + msg)
	}
	for ; w > 0 && strings.Contains(ansi.Strip(v.renderTurnHeader(turn, false, true, w)), "12:44"); w-- {
	}
	if msg := has(w, "$0.29", "GOOD"); msg != "" {
		t.Error("cost and label must stay once time has gone: " + msg)
	}
}

// A view with no size yet lays out for 80 columns rather than cutting everything to nothing.
func TestRenderTurn_UnsizedViewShowsEverything(t *testing.T) {
	start := time.Date(2026, 12, 20, 12, 44, 0, 0, time.UTC)
	turn := TraceTurn{Number: 1, Timestamp: start, CostUSD: 0.29, TokensIn: 24600, TokensOut: 9700,
		Actions: []trace.ToolSpan{{Name: "Bash", Success: false}}}
	v := NewLogsView(0, "", nil)
	v.turns = []TraceTurn{turn}
	if s := ansi.Strip(v.renderStats()); !strings.Contains(s, "1 errors") || !strings.Contains(s, "$0.29") {
		t.Errorf("unsized stats = %q, want the whole line", s)
	}
	lines := v.renderTurn(turn, true, true)
	if h := ansi.Strip(lines[0]); !strings.Contains(h, "24.6k/9.7k tok") {
		t.Errorf("unsized header = %q, want every figure", h)
	}
}

// When even cost and label do not fit, the header keeps both and is cut at the pane's edge; it
// never drops the cost or the label to make room.
func TestRenderTurnHeader_NeverDropsCostOrLabel(t *testing.T) {
	turn := TraceTurn{Number: 1, CostUSD: 0.29, TokensIn: 24600, TokensOut: 9700,
		Actions: []trace.ToolSpan{{Name: "Read", Success: true}}}
	v := NewLogsView(0, "", nil)
	v.annotations = map[int]string{1: "good"}
	bare := lipgloss.Width(ansi.Strip(turnHeaderStyle.Render(" ▾ Turn 1")) + " $0.29 [GOOD]")
	h := ansi.Strip(v.renderTurnHeader(turn, false, true, bare-1))
	if !strings.Contains(h, "$0.29") || !strings.Contains(h, "[GOOD") {
		t.Errorf("header one column short of cost and label = %q, want both kept and the end cut", h)
	}
}

// Every line of an opened turn stays inside the pane at ordinary widths too, including the
// cost-per-turn line `$` turns on, which carries the model and token figures.
func TestRenderTurn_CostLineStaysInsideThePane(t *testing.T) {
	turn := TraceTurn{Number: 1, Model: "claude-opus-5-5-20261201", CostUSD: 0.29, TokensIn: 2460000, TokensOut: 970000,
		UserLines: []string{"go"}}
	for _, w := range []int{20, 32, 48} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			v := NewLogsView(0, "", nil)
			v.SetSize(w, 40)
			v.showCostPerTurn = true
			sawCost := false
			for _, l := range v.renderTurn(turn, true, true) {
				if got := lipgloss.Width(l); got > w {
					t.Errorf("line %d columns wide in a %d-column pane: %q", got, w, ansi.Strip(l))
				}
				if strings.Contains(ansi.Strip(l), "[cl") {
					sawCost = true
				}
			}
			if !sawCost {
				t.Error("the cost-per-turn line is missing")
			}
		})
	}
}
