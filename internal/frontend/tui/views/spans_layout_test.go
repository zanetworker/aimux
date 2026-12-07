package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// TestWaterfallView_MessageWrapsToItsWidth: a long message (why there is no
// timeline) wraps within the width, every word kept.
func TestWaterfallView_MessageWrapsToItsWidth(t *testing.T) {
	msg := "The ledger has no record of this session: its calls did not go through the model proxy."
	v := NewWaterfallView()
	v.SetSize(50, 20)
	v.SetError(msg)
	out := v.View()
	for i, line := range strings.Split(out, "\n") {
		if got := lipgloss.Width(line); got > 50 {
			t.Errorf("line %d is %d wide: %q", i, got, line)
		}
	}
	if got := strings.Join(strings.Fields(ansi.Strip(out)), " "); got != msg {
		t.Errorf("message after wrapping = %q, want %q", got, msg)
	}
}
