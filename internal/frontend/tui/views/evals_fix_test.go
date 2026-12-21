package views

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

func fixPage(open *evals.Fix) controller.FixPage {
	return controller.FixPage{Type: "verify_before_concluding", Label: "verify_before_concluding", Kept: 4, Unreviewed: 39, Projects: 13, Now: evalsNow,
		Past: []controller.PastFix{
			{At: evalsNow.Add(-14 * 24 * time.Hour), TargetType: "skill", Path: "/m/writing-foundations/SKILL.md", Since: 30},
			{At: evalsNow.Add(-20 * 24 * time.Hour), TargetType: "skill", Path: "/m/humanizer/SKILL.md", Since: 41},
			{At: evalsNow.Add(-30 * 24 * time.Hour), TargetType: "skill", Path: "/m/voice/SKILL.md", Since: 50}},
		Notes:     []evals.Note{{NoteID: "n1", Text: "a hook, not a skill", At: evalsNow}, {NoteID: "n2", Text: "every project", At: evalsNow}},
		Uncarried: []evals.Note{{NoteID: "n2", Text: "every project", At: evalsNow}}, Open: open}
}

func openProposal(status string) *evals.Fix {
	return &evals.Fix{FixID: "f-1", Status: status, At: evalsNow.Add(-time.Hour), Target: evals.Target{Type: "hook", Path: "/h/.claude/hooks/claims.py"},
		Text: "check each claim for a source", Why: "it spans 13 projects; skill fixes did not hold",
		Hook:    &evals.Hook{Trigger: "Stop", Condition: "a claim with no source", FalsePositives: "quotes"},
		Changes: []evals.Change{{Target: evals.Target{Type: "rule", Path: "/h/.claude/settings.json"}, Text: "register the hook"}}}
}

func fixView(t *testing.T, page controller.FixPage) *EvalsView {
	t.Helper()
	v := newEvalsTestView(110, 40)
	typ, ok := v.OpenFixPage()
	if !ok || typ != "verify_before_concluding" || v.Level() != EvalsFix {
		t.Fatalf("OpenFixPage: %q %v, level %q", typ, ok, v.Level())
	}
	v.SetFixPage(page)
	return v
}

// The fix page: the counts, past fixes (the newest, then how many more), the notes with those no draft carried
// marked new, and the proposal with everything approving covers.
func TestEvalsView_FixPage(t *testing.T) {
	v := fixView(t, fixPage(openProposal(evals.StatusProposed)))
	out := strings.Join(strings.Fields(v.View()), " ")
	for _, want := range []string{"FIX · verify_before_concluding · 4 kept · 39 not reviewed · 13 projects",
		"PAST FIXES", "skill writing-foundations 30 since", "and 2 more", "NOTES", "a hook, not a skill",
		"PROPOSAL", "proposed · f-1", "hook · /h/.claude/hooks/claims.py", "check each claim for a source", "trigger: Stop",
		"checks: a claim with no source", "false positives: quotes", "also: rule · /h/.claude/settings.json", "register the hook",
		"why: it spans 13 projects"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, v.View())
		}
	}
	for _, l := range strings.Split(v.View(), "\n") {
		switch {
		case strings.Contains(l, "every project") && !strings.Contains(l, "(new)"):
			t.Errorf("the note no draft carried is not marked new: %q", l)
		case strings.Contains(l, "a hook, not a skill") && strings.Contains(l, "(new)"):
			t.Errorf("a carried note is marked new: %q", l)
		}
	}
	empty := fixView(t, fixPage(nil))
	if !strings.Contains(empty.View(), "No open proposal. p drafts one") {
		t.Errorf("no proposal:\n%s", empty.View())
	}
}

// Opening the fix page needs a failure type: not preferences, not the untyped row.
func TestEvalsView_FixPageNeedsAType(t *testing.T) {
	v := newEvalsTestView(110, 40)
	v.Bottom() // the untyped row
	if _, ok := v.OpenFixPage(); ok || v.Level() != EvalsPatterns {
		t.Errorf("opened a fix page for the untyped row")
	}
}

// Revising an approved fix asks first: the first p says what it costs, the second goes ahead; a proposed one goes
// ahead at once. While a draft is being made, p does nothing.
func TestEvalsView_ConfirmRevise(t *testing.T) {
	v := fixView(t, fixPage(openProposal(evals.StatusApproved)))
	if _, _, ok := v.ConfirmPropose(); ok {
		t.Error("an approved fix was revised without asking")
	}
	if !strings.Contains(v.View(), "Revising withdraws the approval") {
		t.Errorf("no warning:\n%s", v.View())
	}
	if _, _, ok := v.ConfirmPropose(); !ok {
		t.Error("the second p did not go ahead")
	}
	v.SetFixPage(fixPage(openProposal(evals.StatusProposed)))
	if _, _, ok := v.ConfirmPropose(); !ok {
		t.Error("a proposed fix needed confirming")
	}
	v.SetFixBusy(true)
	if _, _, ok := v.ConfirmPropose(); ok || !strings.Contains(v.View(), "Drafting a proposal") {
		t.Error("p went ahead while a draft was being made")
	}
}

// n and A open a one-line input; Enter gives its text, Esc cancels it, and an empty line is not given.
func TestEvalsView_FixInput(t *testing.T) {
	v := fixView(t, fixPage(openProposal(evals.StatusApproved)))
	v.StartInput(InputNote)
	if !v.Typing() || !strings.Contains(v.View(), "NOTE") {
		t.Fatalf("note input not open:\n%s", v.View())
	}
	for _, r := range "use a hook" {
		v.InputKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	kind, text, done := v.InputKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !done || kind != InputNote || text != "use a hook" || v.Typing() {
		t.Errorf("enter: %q %q %v, typing %v", kind, text, done, v.Typing())
	}
	v.StartInput(InputApplied)
	if !strings.Contains(v.View(), "WHAT CHANGED") {
		t.Errorf("applied input:\n%s", v.View())
	}
	if _, _, done := v.InputKey(tea.KeyMsg{Type: tea.KeyEnter}); done || !v.Typing() {
		t.Error("an empty line was given")
	}
	if !v.Back() || v.Typing() || v.Level() != EvalsFix {
		t.Error("Esc did not cancel the input, staying on the page")
	}
	if !v.Back() || v.Level() != EvalsPatterns {
		t.Error("Esc did not return to the patterns")
	}
}

// p waits for the page; the confirmation belongs to the approved fix it was given for, and asks again for another.
func TestEvalsView_ConfirmBoundToFix(t *testing.T) {
	v := newEvalsTestView(110, 40)
	v.OpenFixPage()
	if _, _, ok := v.ConfirmPropose(); ok {
		t.Error("p went ahead before the page was read")
	}
	v.SetFixPage(fixPage(openProposal(evals.StatusApproved)))
	if _, _, ok := v.ConfirmPropose(); ok {
		t.Fatal("no warning first")
	}
	other := openProposal(evals.StatusApproved)
	other.FixID = "f-2"
	v.SetFixPage(fixPage(other))
	if _, _, ok := v.ConfirmPropose(); ok {
		t.Error("a confirmation given for f-1 was taken for f-2")
	}
	expect, withdraw, ok := v.ConfirmPropose()
	if !ok || expect != "f-2" || !withdraw {
		t.Errorf("second p on f-2: %q %v %v", expect, withdraw, ok)
	}
	v.SetFixPage(fixPage(nil))
	if expect, withdraw, ok := v.ConfirmPropose(); !ok || expect != "" || withdraw {
		t.Errorf("no open fix: %q %v %v", expect, withdraw, ok)
	}
}

// On a short screen the page scrolls with J and K, the header and an open input stay in view, and long paths and
// text are wrapped, never cut.
func TestEvalsView_FixPageScrollAndExact(t *testing.T) {
	f := openProposal(evals.StatusProposed)
	f.Target.Path = "/h/.claude/hooks/" + strings.Repeat("deep/", 30) + "claims.py"
	f.Text = "line one\n    indented code line\nline three " + strings.Repeat("word ", 40) + "END"
	v := newEvalsTestView(60, 14)
	v.OpenFixPage()
	v.SetFixPage(fixPage(f))
	var all []string
	seen := map[string]bool{}
	for range 40 {
		for _, l := range strings.Split(v.View(), "\n") {
			if lipgloss.Width(l) > 60 {
				t.Fatalf("a line wider than the screen: %q", l)
			}
			if !seen[l] {
				seen[l], all = true, append(all, l)
			}
		}
		v.ScrollDetail(3)
	}
	flat := strings.Join(all, "")
	for _, want := range []string{"claims.py", "    indented code line", "END", "why:", "false positives: quotes", "register the hook"} {
		if !strings.Contains(flat, want) {
			t.Errorf("never shown while scrolling: %q", want)
		}
	}
	if !strings.Contains(strings.ReplaceAll(flat, " ", ""), strings.Repeat("deep/", 30)) {
		t.Error("the long path was cut")
	}
	if !strings.HasPrefix(v.View(), "FIX ·") {
		t.Error("the header scrolled away")
	}
	v.StartInput(InputNote)
	if !strings.Contains(v.View(), "NOTE") {
		t.Errorf("the open input is off the screen:\n%s", v.View())
	}
}

// A first read that fails shows why, not "Reading".
func TestEvalsView_FixPageReadError(t *testing.T) {
	v := newEvalsTestView(110, 40)
	v.OpenFixPage()
	v.SetFixMessage("Could not read the fixes: disk went away")
	if out := v.View(); strings.Contains(out, "Reading") || !strings.Contains(out, "disk went away") {
		t.Errorf("read error:\n%s", out)
	}
}

// Wide characters are wrapped by the columns they take: no line passes the screen, and nothing after them is lost.
func TestEvalsView_FixPageWideCharacters(t *testing.T) {
	f := openProposal(evals.StatusProposed)
	f.Target.Path = "/h/" + strings.Repeat("中", 28) + "/END-OF-PATH.md"
	f.Text = strings.Repeat("文", 28) + "END-OF-TEXT"
	v := newEvalsTestView(60, 80)
	v.OpenFixPage()
	v.SetFixPage(fixPage(f))
	out := v.View()
	for _, l := range strings.Split(out, "\n") {
		if w := lipgloss.Width(l); w > 60 {
			t.Errorf("a line %d columns wide on a 60-column screen: %q", w, l)
		}
	}
	for _, want := range []string{"END-OF-PATH.md", "END-OF-TEXT"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q was lost:\n%s", want, out)
		}
	}
}

// A page down moves by the rows shown less one, so consecutive screens overlap and no row is skipped; an open input
// always fits, even on a tiny screen; another fix page starts at the top.
func TestEvalsView_FixPagePaging(t *testing.T) {
	f := openProposal(evals.StatusProposed)
	var text []string
	for i := range 60 {
		text = append(text, fmt.Sprintf("proposal line %02d", i))
	}
	f.Text = strings.Join(text, "\n")
	v := newEvalsTestView(80, 9)
	v.OpenFixPage()
	v.SetFixPage(fixPage(f))
	seen := map[string]bool{}
	for range 40 {
		for _, l := range strings.Split(v.View(), "\n") {
			seen[strings.TrimSpace(l)] = true
		}
		v.PageFix(1)
	}
	for i := range 60 {
		if l := fmt.Sprintf("proposal line %02d", i); !seen[l] {
			t.Errorf("paging skipped %q", l)
		}
	}
	tiny := newEvalsTestView(80, 4)
	tiny.OpenFixPage()
	tiny.SetFixPage(fixPage(f))
	tiny.StartInput(InputNote)
	if out := tiny.View(); !strings.Contains(out, "›") {
		t.Errorf("the input does not fit a 4-row screen:\n%s", out)
	}
	v.Back()
	v.OpenFixPage()
	if v.DetailOffset() != 0 {
		t.Errorf("another fix page opened at offset %d", v.DetailOffset())
	}
}
