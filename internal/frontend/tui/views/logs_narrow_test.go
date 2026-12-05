package views

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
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
