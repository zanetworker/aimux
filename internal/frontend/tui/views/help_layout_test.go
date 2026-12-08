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

// TestHelpView_ScrollClampsAtTheExactEnds: scrolled past the end the last
// line is the last binding and the view is exactly its height; with no
// height set the help is drawn whole.
func TestHelpView_ScrollClampsAtTheExactEnds(t *testing.T) {
	whole := NewHelpView()
	whole.SetSize(120, 0)
	all := strings.Split(ansi.Strip(whole.View()), "\n")
	if len(all) < 40 || !strings.Contains(all[len(all)-1], "Discovery via Redis") {
		t.Fatalf("no height set: %d lines ending %q, want the whole help", len(all), all[len(all)-1])
	}
	v := NewHelpView()
	v.SetSize(120, 10)
	v.Scroll(1000)
	got := strings.Split(ansi.Strip(v.View()), "\n")
	if len(got) != 10 || got[9] != all[len(all)-1] || got[0] != all[len(all)-10] {
		t.Errorf("scrolled to the end: %d lines, first %q last %q; want the last 10 lines of the help", len(got), got[0], got[len(got)-1])
	}
	v.Scroll(-1)
	if got := strings.Split(ansi.Strip(v.View()), "\n"); got[9] != all[len(all)-2] {
		t.Errorf("one line up from the end: last line %q, want %q", got[9], all[len(all)-2])
	}
	v.Scroll(-1000)
	if got := strings.Split(ansi.Strip(v.View()), "\n"); got[0] != all[0] {
		t.Errorf("scrolled to the top: first line %q, want %q", got[0], all[0])
	}
}
