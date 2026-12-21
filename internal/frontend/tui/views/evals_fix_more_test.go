package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// Every field approving covers wraps within the screen, its end never lost: the hook's three fields, every further
// change's path and text, the reason, and a note.
func TestEvalsView_FixPageEveryFieldWraps(t *testing.T) {
	long := func(tag string) string { return strings.Repeat(tag+" ", 25) + "END-" + tag }
	f := openProposal(evals.StatusProposed)
	f.Hook = &evals.Hook{Trigger: long("trig"), Condition: long("cond"), FalsePositives: long("fps")}
	f.Changes = []evals.Change{{Target: evals.Target{Type: "rule", Path: "/h/" + strings.Repeat("p/", 40) + "END-path"}, Text: long("chg")}}
	f.Why = long("why")
	page := fixPage(f)
	page.Notes = []evals.Note{{NoteID: "n9", Text: long("note"), At: evalsNow}}
	for _, width := range []int{50, 70} {
		v := newEvalsTestView(width, 0) // no height: the whole page
		v.OpenFixPage()
		v.SetFixPage(page)
		out := v.View()
		for _, l := range strings.Split(out, "\n") {
			if w := lipgloss.Width(l); w > width {
				t.Errorf("%d columns: a line %d wide: %q", width, w, l)
			}
		}
		// A long word wraps at the edge onto the next line; joined back, every end is there.
		var joined strings.Builder
		for _, l := range strings.Split(out, "\n") {
			joined.WriteString(strings.TrimSpace(l))
		}
		// Every character of every field is there, in order (spaces aside: wrapping may fall on one).
		flat := strings.ReplaceAll(joined.String(), " ", "")
		for _, field := range []string{f.Hook.Trigger, f.Hook.Condition, f.Hook.FalsePositives, f.Changes[0].Target.Path, f.Changes[0].Text, f.Why, page.Notes[0].Text} {
			if !strings.Contains(flat, strings.ReplaceAll(field, " ", "")) {
				t.Errorf("%d columns: part of %q was lost", width, field[len(field)-8:])
			}
		}
	}
}

// Control characters are dropped, tabs become spaces, accented and wide letters stay.
func TestExactLines_Characters(t *testing.T) {
	got := strings.Join(exactLines("a\x1b[31mb\tc\u0085d é 中\u007f", 100, ""), "|")
	if got != "a[31mb    cd é 中" {
		t.Errorf("got %q", got)
	}
}

// The header gives way to an open input only when the screen has no room for both, and keeps its title.
func TestEvalsView_FixPageHeaderGivesWay(t *testing.T) {
	page := fixPage(openProposal(evals.StatusProposed))
	page.Unreadable = 2
	v := newEvalsTestView(80, 6) // title, unreadable, message = 3; input = 2; one body row left
	v.OpenFixPage()
	v.SetFixPage(page)
	v.SetFixMessage("A MESSAGE")
	v.StartInput(InputNote)
	out := v.View()
	if !strings.Contains(out, "A MESSAGE") || !strings.Contains(out, "lines could not be read") || !strings.HasPrefix(out, "FIX ·") || !strings.Contains(out, "›") {
		t.Errorf("with one body row to spare, the header gave way:\n%s", out)
	}
	for _, h := range []int{4, 3} {
		v.SetSize(80, h)
		out = v.View()
		if !strings.HasPrefix(out, "FIX ·") || !strings.Contains(out, "›") {
			t.Errorf("a %d-row screen lost the title or the input:\n%s", h, out)
		}
	}
}

// The lines that depend on the page: unreadable lines only when some, "none applied" and "none yet" only when
// empty; the open fix's id only once a page with one is read.
func TestEvalsView_FixPageConditionalLines(t *testing.T) {
	v := newEvalsTestView(100, 0)
	v.OpenFixPage()
	if v.OpenFixID() != "" {
		t.Error("an open fix id before the page is read")
	}
	v.SetFixPage(fixPage(nil))
	if v.OpenFixID() != "" {
		t.Error("an open fix id on a page with none")
	}
	out := v.View()
	if strings.Contains(out, "could not be read") || strings.Contains(out, "none applied") || strings.Contains(out, "none yet") {
		t.Errorf("a full page shows an empty-state line:\n%s", out)
	}
	empty := controller.FixPage{Type: "verify_before_concluding", Label: "verify_before_concluding", Unreadable: 1, Now: evalsNow}
	v.SetFixPage(empty)
	out = v.View()
	for _, want := range []string{"1 lines could not be read", "none applied", "none yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("an empty page lacks %q", want)
		}
	}
}

// Colour carries state: corrections since a past fix red, none since green; an approved fix green, a proposed one
// amber.
func TestEvalsView_FixPageColours(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(prev)
	page := fixPage(openProposal(evals.StatusProposed))
	page.Past = []controller.PastFix{{At: evalsNow, TargetType: "skill", Path: "/s/SKILL.md", Since: 3}}
	v := newEvalsTestView(100, 0)
	v.OpenFixPage()
	v.SetFixPage(page)
	out := v.View()
	if !strings.Contains(out, healthFailStyle.Render("3 since")) || !strings.Contains(out, systemWarnStyle.Render(evals.StatusProposed)) {
		t.Errorf("red since or amber proposed missing:\n%q", out)
	}
	page.Past[0].Since, page.Past[0].Settled = 0, true // a week or more old
	page.Open = openProposal(evals.StatusApproved)
	v.SetFixPage(page)
	out = v.View()
	if !strings.Contains(out, healthOKStyle.Render("0 since")) || !strings.Contains(out, healthOKStyle.Render(evals.StatusApproved)) {
		t.Errorf("green since or green approved missing:\n%q", out)
	}
}

// A past fix younger than a week with nothing since is neither green nor red on the fix page.
func TestEvalsView_FixPageUnsettledNeutral(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(prev)
	page := fixPage(nil)
	page.Past = []controller.PastFix{{At: evalsNow, TargetType: "skill", Path: "/s/SKILL.md", Since: 0, Settled: false}}
	v := newEvalsTestView(100, 0)
	v.OpenFixPage()
	v.SetFixPage(page)
	out := v.View()
	if strings.Contains(out, healthOKStyle.Render("0 since")) || strings.Contains(out, healthFailStyle.Render("0 since")) || !strings.Contains(out, "0 since") {
		t.Errorf("an unsettled fix is coloured or missing:\n%q", out)
	}
}
