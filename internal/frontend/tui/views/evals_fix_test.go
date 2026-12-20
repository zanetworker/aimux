package views

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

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
		"PAST FIXES", "skill writing-foundations 30 since", "and 2 more", "NOTES", "every project (new)", "a hook, not a skill",
		"PROPOSAL", "proposed · hook · /h/.claude/hooks/claims.py", "check each claim for a source", "trigger: Stop",
		"checks: a claim with no source", "false positives: quotes", "also: rule · /h/.claude/settings.json", "register the hook",
		"why: it spans 13 projects"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, v.View())
		}
	}
	if strings.Contains(out, "a hook, not a skill (new)") {
		t.Error("a carried note is marked new")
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
	if v.ConfirmPropose() {
		t.Error("an approved fix was revised without asking")
	}
	if !strings.Contains(v.View(), "Revising withdraws the approval") {
		t.Errorf("no warning:\n%s", v.View())
	}
	if !v.ConfirmPropose() {
		t.Error("the second p did not go ahead")
	}
	v.SetFixPage(fixPage(openProposal(evals.StatusProposed)))
	if !v.ConfirmPropose() {
		t.Error("a proposed fix needed confirming")
	}
	v.SetFixBusy(true)
	if v.ConfirmPropose() || !strings.Contains(v.View(), "Drafting a proposal") {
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
