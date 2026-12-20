package views

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"testing"
)

// A prose line longer than the width wraps into lines that hold each word once: wrapping pads lines with trailing
// spaces, and the renderer must not take that padding for an indent.
func TestMarkdownWrapped_NoRepeats(t *testing.T) {
	text := "Yes. aimux's rule is that everything visible is reachable from all three: TUI, dashboard and CLI, each a thin layer over one shared controller function. Evals would be the same:"
	got := markdownWrapped(text, 100)
	joined := strings.Join(strings.Fields(strings.Join(got, " ")), " ")
	if joined != text {
		t.Errorf("wrapped text differs:\n got %q\nwant %q", joined, text)
	}
	for _, l := range got {
		if !strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "   ") {
			t.Errorf("line not indented by exactly two: %q", l)
		}
	}
}

// A table whose cells hold inline code or bold lines up: every row is as wide as the borders, since cells are
// measured as they are drawn (the markers removed), not as they are written.
func TestRenderTable_InlineMarkupAligns(t *testing.T) {
	rows := renderTable([]string{
		"| Where | What you'd use |",
		"|---|---|",
		"| **CLI** | `aimux evals corrections`, `aimux evals review` |",
		"| TUI | an Evals view |",
	}, 100)
	want := lipgloss.Width(rows[0])
	for _, r := range rows {
		if w := lipgloss.Width(r); w != want {
			t.Errorf("row %d wide, the border %d: %q", w, want, r)
		}
	}
}
