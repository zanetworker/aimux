package tui

import (
	"fmt"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// evalsFixture is a temp store with corrections of two types and an untyped one, and a reader over it: what
// cmd/aimux/main.go wires over the owner's store, here over the test's.
func evalsFixture(t *testing.T) (EvalsReader, evals.Store) {
	t.Helper()
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	now := evalsClock()
	mk := func(session, ft, said string, ago time.Duration) evals.Correction {
		turn := "2"
		c := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
			Harness: "claude-code", Project: "aimux", CapturedAt: now.Add(-ago), Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
			Request: "run the suite and tell me if the branch is ready", WrongResponse: evals.Excerpt{Excerpt: "All tests pass, the branch is ready."},
			Said: evals.Said{Form: evals.FormWritten, Text: said}, Kind: evals.KindError}
		if ft != "" {
			c.FailureType = &ft
		}
		return c
	}
	if _, err := store.AppendCorrections([]evals.Correction{
		mk("s1", "verify_before_concluding", "you said it passed, but you never ran the e2e tests", time.Hour),
		mk("s2", "verify_before_concluding", "check the doc before claiming it says that", 26*time.Hour),
		mk("s3", "scope_to_what_was_given", "I only asked for the README", 50*time.Hour),
		mk("s4", "", "that is not what I meant", 3*time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"verify_before_concluding", "scope_to_what_was_given"} {
		if err := store.AddFailureType(evals.FailureType{ID: id, Description: "d"}); err != nil {
			t.Fatal(err)
		}
	}
	return EvalsReaderOver(store, evalsClock), store
}

// E opens the patterns; Enter a pattern; y keeps the selected correction through the reader; Esc goes back, then
// out of the view.
func TestScreen_Evals(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, store := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	if s := h.screen(); !strings.Contains(s, "EVALS") || !strings.Contains(s, "verify_before_concluding") {
		t.Fatalf("patterns:\n%s", s)
	}
	h.golden("evals-patterns-120x30")
	h.settle(h.press("enter"))
	if s := h.screen(); !strings.Contains(s, "you said it passed") || !strings.Contains(s, "YOU SAID") {
		t.Fatalf("pattern:\n%s", s)
	}
	h.settle(h.press("y"))
	reviews, _, _ := store.Reviews()
	if l := evals.LatestReviews(reviews); len(l) != 1 || l[evals.CaseKey("s1", "2", 0)].Verdict != evals.VerdictKeep {
		t.Errorf("reviews after y: %+v", l)
	}
	if !strings.Contains(h.screen(), "kept") {
		t.Errorf("the row does not say kept:\n%s", h.screen())
	}
	h.settle(h.press("esc"))
	if !strings.Contains(h.screen(), "PATTERN") {
		t.Errorf("esc did not go back to the patterns:\n%s", h.screen())
	}
	h.settle(h.press("esc"))
	if strings.Contains(h.screen(), "EVALS") {
		t.Errorf("esc on the patterns did not leave the view:\n%s", h.screen())
	}
}

// The pattern level at three widths, and the review queue: golden screens.
func TestScreen_EvalsPatternAndQueue(t *testing.T) {
	for _, size := range []struct {
		w    int
		name string
	}{{120, "evals-pattern-120x30"}, {90, "evals-pattern-90x30"}, {70, "evals-pattern-70x30"}} {
		h := newHarness(t, size.w, 30)
		reader, _ := evalsFixture(t)
		h.app.SetEvalsReader(reader)
		h.refresh(fixtureSessions(time.Now())...)
		h.settle(h.press("E"))
		h.settle(h.press("enter"))
		if !strings.Contains(h.screen(), "this ran the e2e") && !strings.Contains(h.screen(), "e2e") {
			t.Errorf("%d columns: the correction's words are gone:\n%s", size.w, h.screen())
		}
		h.golden(size.name)
	}
	h := newHarness(t, 120, 30)
	reader, store := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("r"))
	if !strings.Contains(h.screen(), "1 of 4") {
		t.Fatalf("queue:\n%s", h.screen())
	}
	h.golden("evals-queue-120x30")
	// x drops the first; the next takes its place and the count goes down.
	h.settle(h.press("x"))
	if !strings.Contains(h.screen(), "1 of 3") {
		t.Errorf("after x:\n%s", h.screen())
	}
	// t, then two lines down past the kind choices, then Enter retypes to the first listed type.
	h.settle(h.press("t"))
	if !strings.Contains(h.screen(), "CHOOSE A TYPE") {
		t.Fatalf("type pick:\n%s", h.screen())
	}
	h.settle(h.press("j", "j", "enter"))
	reviews, _, _ := store.Reviews()
	if len(reviews) != 2 || reviews[1].Verdict != evals.VerdictRetype || reviews[1].FailureType == nil {
		t.Errorf("reviews %+v", reviews)
	}
	_ = controller.PatternWeeks
}

// :evals opens the view too; without a reader it says what to use instead.
func TestEvals_CommandAndNoReader(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	if strings.Contains(h.screen(), "EVALS") || !strings.Contains(h.screen(), "aimux evals patterns") {
		t.Errorf("no reader:\n%s", h.screen())
	}
	reader, _ := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.settle(h.command("evals"))
	if !strings.Contains(h.screen(), "EVALS") {
		t.Errorf(":evals:\n%s", h.screen())
	}
}

// evalsClock is the fixed moment the Evals screens are drawn at, so the golden screens never change with the day.
func evalsClock() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) }

// The review queue holds every undecided correction whatever its age (the reminder counts those), not only the
// window's.
func TestEvals_QueueIgnoresWindow(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, store := evalsFixture(t)
	turn := "2"
	old := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey("s9", turn, 0), SessionID: "s9", TurnID: &turn,
		Harness: "claude-code", Project: "aimux", CapturedAt: evalsClock().AddDate(0, 0, -60), Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
		Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "an old one"}, Kind: evals.KindError}
	if _, err := store.AppendCorrections([]evals.Correction{old}); err != nil {
		t.Fatal(err)
	}
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("r"))
	if !strings.Contains(h.screen(), "1 of 5") {
		t.Errorf("queue with a 60-day-old correction:\n%s", h.screen())
	}
}

// In the TUI, t offers to make a correction a preference (or an error) above the types; picking it records the kind.
func TestEvals_TypePickChangesKind(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, store := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("enter"))
	h.settle(h.press("t"))
	if !strings.Contains(h.screen(), "make it a preference") {
		t.Fatalf("no kind choice:\n%s", h.screen())
	}
	h.settle(h.press("enter"))
	reviews, _, _ := store.Reviews()
	if len(reviews) != 1 || reviews[0].Kind == nil || *reviews[0].Kind != evals.KindPreference {
		t.Errorf("reviews %+v", reviews)
	}
}

// The patterns page at 70 columns: whole names, no week strip.
func TestScreen_EvalsPatternsNarrow(t *testing.T) {
	h := newHarness(t, 70, 30)
	reader, _ := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	if !strings.Contains(h.screen(), "verify_before_concluding") {
		t.Errorf("a name was cut:\n%s", h.screen())
	}
	h.golden("evals-patterns-70x30")
}

// A reading that arrives after the owner has moved to another pattern (or window) is not shown under it.
func TestEvals_StaleReadingIgnored(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, _ := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("enter")) // the first pattern, verify_before_concluding
	before := h.screen()
	turn := "2"
	stray := evals.Correction{SessionID: "zz", TurnID: &turn, CaseKey: evals.CaseKey("zz", turn, 0), Said: evals.Said{Text: "from another pattern"}, Kind: evals.KindError}
	h.settle(h.send(evalsCorrectionsMsg{level: "pattern", id: "scope_to_what_was_given", window: 30 * 24 * time.Hour,
		list: controller.CorrectionList{Items: []evals.Correction{stray}}}))
	if strings.Contains(h.screen(), "from another pattern") || h.screen() != before {
		t.Errorf("a reading for another pattern was shown:\n%s", h.screen())
	}
}

// In the review queue too, a type sort proposed is marked as a proposal.
func TestEvals_QueueMarksProposals(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, store := evalsFixture(t)
	ft := "verify_before_concluding"
	if err := store.AppendReview(evals.Review{Schema: evals.ReviewSchema, CaseKey: evals.CaseKey("s4", "2", 0), Verdict: evals.VerdictRetype,
		FailureType: &ft, At: evalsClock(), By: "sort"}); err != nil {
		t.Fatal(err)
	}
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("r"))
	for range 4 {
		if strings.Contains(h.screen(), "(proposed)") {
			return
		}
		h.settle(h.press("j"))
	}
	t.Errorf("no proposal marked in the queue:\n%s", h.screen())
}

// E is discoverable: the agent list's hint and the help overlay both name it.
func TestEvals_KeyIsDiscoverable(t *testing.T) {
	h := newHarness(t, 240, 40)
	h.refresh(fixtureSessions(time.Now())...)
	if !strings.Contains(h.screen(), "E evals") {
		t.Errorf("the agent list's hint does not name E:\n%s", h.screen())
	}
	h.settle(h.press("?"))
	if !strings.Contains(h.screen(), "Evals:") {
		t.Errorf("the help overlay does not name E:\n%s", h.screen())
	}
}

// Enter on a correction opens it to read, with the context the reader gives for it; y keeps it and moves to the
// next correction of the pattern, whose own context is read; Esc returns to the list.
func TestScreen_EvalsReading(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, store := evalsFixture(t)
	reader.Context = func(c evals.Correction) controller.CorrectionContext {
		return controller.CorrectionContext{Found: true, Turn: 2, Asked: "run the suite (" + c.SessionID + ")", Tools: []string{"Bash ×2"},
			Answer: "## Result\nAll tests pass.", YouSaid: c.Said.Text, Then: "You are right."}
	}
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("enter"))
	h.settle(h.press("enter"))
	screen := h.screen()
	for _, want := range []string{"1 of 2", "run the suite (s1)", "THE AGENT ANSWERED · turn 2 · Bash ×2", "You are right.", "IS THIS A verify_before_concluding MISTAKE?"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("missing %q:\n%s", want, screen)
		}
	}
	h.golden("evals-read-120x30")
	h.settle(h.press("y"))
	reviews, _, _ := store.Reviews()
	if len(reviews) != 1 || reviews[0].Verdict != evals.VerdictKeep {
		t.Fatalf("reviews %+v", reviews)
	}
	if screen := h.screen(); !strings.Contains(screen, "2 of 2") || !strings.Contains(screen, "run the suite (s2)") {
		t.Errorf("after y, not on the next correction with its context:\n%s", screen)
	}
	h.settle(h.press("esc"))
	if screen := h.screen(); strings.Contains(screen, "THE AGENT ANSWERED") || !strings.Contains(screen, "verify_before_concluding") {
		t.Errorf("Esc did not return to the list:\n%s", screen)
	}
}

// A reader with no transcript access still opens a correction, on its stored excerpts, and says so.
func TestEvals_ReadingWithoutTranscripts(t *testing.T) {
	h := newHarness(t, 120, 30)
	reader, _ := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("enter"))
	h.settle(h.press("enter"))
	if screen := h.screen(); !strings.Contains(screen, "All tests pass, the branch is ready.") || !strings.Contains(screen, "transcripts are not read") {
		t.Errorf("without transcripts:\n%s", screen)
	}
}

// f opens a failure type's fix page; y approves the open proposal, n keeps a note, A marks the fix applied with what
// changed, and p drafts a new proposal through the reader, all recorded in the store.
func TestScreen_EvalsFixPage(t *testing.T) {
	h := newHarness(t, 120, 40)
	reader, store := evalsFixture(t)
	draft := evals.Fix{Schema: evals.FixSchema, FixID: "f-1", Kind: evals.KindPattern, FailureType: "verify_before_concluding",
		Target: evals.Target{Type: "rule", Path: "/h/.claude/rules/verify.md"}, Text: "run the tests before saying they pass",
		Status: evals.StatusProposed, At: evalsClock().Add(-time.Hour), By: evals.ByPropose, Why: "it spans projects", Cases: []string{evals.CaseKey("s1", "2", 0)}}
	if err := store.AppendFix(draft); err != nil {
		t.Fatal(err)
	}
	proposed := 0
	reader.Propose = func(_ context.Context, typ, _ string, _ bool) (controller.ProposeResult, error) {
		proposed++
		return controller.ProposeResult{Declined: "need more kept corrections for " + typ}, nil
	}
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("f"))
	if s := h.screen(); !strings.Contains(s, "FIX · verify_before_concluding") || !strings.Contains(s, "run the tests before saying they pass") {
		t.Fatalf("fix page:\n%s", s)
	}
	h.golden("evals-fix-120x40")
	h.settle(h.press("y"))
	latest := func() evals.Fix { all, _, _ := store.Fixes(); return evals.LatestFixes(all)["f-1"] }
	if latest().Status != evals.StatusApproved {
		t.Fatalf("after y: %s", latest().Status)
	}
	h.settle(h.press("n", "u", "s", "e", " ", "a", " ", "h", "o", "o", "k", "enter"))
	if notes, _, _ := store.Notes(); len(notes) != 1 || notes[0].Text != "use a hook" {
		t.Errorf("notes %+v", notes)
	}
	h.settle(h.press("A", "d", "o", "n", "e", "enter"))
	// What was typed never reaches the debug log (the logger is not set up in tests; the routing is checked by
	// the input being taken before the zoom handling, see TestEvals_FixInputBeforeLogging).
	if f := latest(); f.Status != evals.StatusApplied || f.Applied == nil || f.Applied.What != "done" {
		t.Errorf("after A: %+v", f)
	}
	h.settle(h.press("p"))
	if s := h.screen(); proposed != 1 || !strings.Contains(s, "need more kept corrections for verify_before_concluding") {
		t.Errorf("after p (%d calls):\n%s", proposed, s)
	}
	h.settle(h.press("esc"))
	if s := h.screen(); strings.Contains(s, "FIX ·") {
		t.Errorf("Esc did not leave the fix page:\n%s", s)
	}
}

// Without a proposer in this build, p says where to propose instead.
func TestEvals_FixPageWithoutProposer(t *testing.T) {
	h := newHarness(t, 120, 40)
	reader, _ := evalsFixture(t)
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("f"))
	h.settle(h.press("p"))
	if s := h.screen(); !strings.Contains(s, "aimux evals propose") {
		t.Errorf("no proposer:\n%s", s)
	}
}

// On a short terminal, J through the app's key handler pages the fix page without skipping a row.
func TestEvals_FixPagePagesThroughKeys(t *testing.T) {
	h := newHarness(t, 100, 16)
	reader, store := evalsFixture(t)
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("proposal line %02d", i))
	}
	draft := evals.Fix{Schema: evals.FixSchema, FixID: "f-1", Kind: evals.KindPattern, FailureType: "verify_before_concluding",
		Target: evals.Target{Type: "rule", Path: "/h/.claude/rules/verify.md"}, Text: strings.Join(lines, "\n"),
		Status: evals.StatusProposed, At: evalsClock().Add(-time.Hour), By: evals.ByPropose, Why: "w", Cases: []string{evals.CaseKey("s1", "2", 0)}}
	if err := store.AppendFix(draft); err != nil {
		t.Fatal(err)
	}
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("f"))
	seen := map[string]bool{}
	for range 30 {
		for _, l := range strings.Split(h.screen(), "\n") {
			seen[strings.TrimSpace(l)] = true
		}
		h.settle(h.press("J"))
	}
	for i := range 40 {
		if l := fmt.Sprintf("proposal line %02d", i); !seen[l] {
			t.Errorf("J skipped %q", l)
		}
	}
}

// c copies the brief of an approved fix; before approval it says to approve first and copies nothing.
func TestEvals_FixPageCopiesBrief(t *testing.T) {
	h := newHarness(t, 120, 40)
	reader, store := evalsFixture(t)
	draft := evals.Fix{Schema: evals.FixSchema, FixID: "f-1", Kind: evals.KindPattern, FailureType: "verify_before_concluding",
		Target: evals.Target{Type: "rule", Path: "/h/.claude/rules/verify.md"}, Text: "run the tests before saying they pass",
		Status: evals.StatusProposed, At: evalsClock().Add(-time.Hour), By: evals.ByPropose, Why: "w", Cases: []string{evals.CaseKey("s1", "2", 0)}}
	if err := store.AppendFix(draft); err != nil {
		t.Fatal(err)
	}
	var copied []string
	reader.Copy = func(s string) error { copied = append(copied, s); return nil }
	h.app.SetEvalsReader(reader)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("E"))
	h.settle(h.press("f"))
	h.settle(h.press("c"))
	if len(copied) != 0 || !strings.Contains(h.screen(), "Approve the proposal") {
		t.Fatalf("c before approval copied %d, screen:\n%s", len(copied), h.screen())
	}
	h.settle(h.press("y"))
	h.settle(h.press("c"))
	if len(copied) != 1 || !strings.Contains(copied[0], "run the tests before saying they pass") || !strings.Contains(copied[0], "you said it passed") {
		t.Fatalf("copied %q", copied)
	}
	if !strings.Contains(h.screen(), "Brief copied") {
		t.Errorf("no confirmation:\n%s", h.screen())
	}
}
