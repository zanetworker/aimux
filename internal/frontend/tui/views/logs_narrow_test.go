package views

import (
	"fmt"
	"strings"
	"testing"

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
