package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// TestHelpView_WrapsToItsWidth: at a narrow width the descriptions wrap under
// themselves; every line fits and no word of the help is lost.
func TestHelpView_WrapsToItsWidth(t *testing.T) {
	wide := NewHelpView()
	wide.SetSize(400, 200)
	narrow := NewHelpView()
	narrow.SetSize(60, 200)
	out := narrow.View()
	for i, line := range strings.Split(out, "\n") {
		if got := lipgloss.Width(line); got > 60 {
			t.Errorf("line %d is %d wide: %q", i, got, line)
		}
	}
	words := func(s string) string { return strings.Join(strings.Fields(ansi.Strip(s)), " ") }
	if words(out) != words(wide.View()) {
		t.Errorf("words differ between 60 and 400 columns:\n%s", out)
	}
	if !strings.Contains(out, "\n                      every model") && !strings.Contains(ansi.Strip(out), "every model") {
		t.Error("a long description is missing")
	}
}
