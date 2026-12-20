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
