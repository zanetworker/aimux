package views

import (
	"fmt"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

var evalsNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func evalsReport() controller.PatternReport {
	var weeks [controller.PatternWeeks]int
	weeks[12], weeks[11], weeks[0] = 5, 2, 1
	return controller.PatternReport{Total: 9, New: 4, Patterns: []controller.Pattern{
		{ID: "verify_before_concluding", Label: "verify_before_concluding", All: 6, New: 3, Weeks: weeks, Newest: evalsNow.Add(-2 * time.Hour),
			Fixes: []controller.PatternFix{{At: evalsNow.Add(-72 * time.Hour), Where: "hooks/verify.sh", Since: 1}}},
		{ID: "scope_to_what_was_given", Label: "scope_to_what_was_given", All: 2, New: 1, Newest: evalsNow.Add(-26 * time.Hour)},
		{ID: controller.PatternUntyped, Label: "(no type yet)", All: 1, Newest: evalsNow.Add(-50 * time.Hour)},
	}}
}

func evalsCorrection(i int, said string) evals.Correction {
	turn := "2"
	ft := "verify_before_concluding"
	return evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(fmt.Sprintf("s%d", i), turn, 0), SessionID: fmt.Sprintf("s%d", i),
		TurnID: &turn, Project: "aimux", CapturedAt: evalsNow.Add(-time.Duration(i) * time.Hour), Kind: evals.KindError, FailureType: &ft,
		Request: "run the suite and tell me if the branch is ready", WrongResponse: evals.Excerpt{Excerpt: "All tests pass, the branch is ready."},
		Said: evals.Said{Text: said}}
}

func newEvalsTestView(w, h int) *EvalsView {
	v := NewEvalsView()
	v.SetSize(w, h)
	v.SetNow(func() time.Time { return evalsNow })
	v.SetPatterns(evalsReport())
	return v
}

// The front page: totals and window, one row per pattern with its counts, week strip, age and fix line.
func TestEvalsView_Patterns(t *testing.T) {
	out := newEvalsTestView(120, 30).View()
	// Plain words: the window as a reader says it, corrections and how many wait for review, a REVIEWED progress
	// column, and a sentence under the table about the selected row.
	for _, want := range []string{"EVALS", "last 30 days (w)", "9 corrections", "4 not reviewed", "PATTERN", "CORRECTIONS", "REVIEWED",
		"3/6", "13 WEEKS", "FIX", "❯ verify_before_concluding", "applied · 1 since", "2h ago", "scope_to_what_was_given", "none",
		"(no type yet)", "6 corrections in the last 30 days, 3 reviewed", "has had 1 correction since: the mistake keeps coming back after it"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) { // the sentence may wrap
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	empty := NewEvalsView()
	empty.SetSize(120, 30)
	empty.SetPatterns(controller.PatternReport{})
	if out := empty.View(); !strings.Contains(out, "aimux evals detect") {
		t.Errorf("no corrections, no hint:\n%s", out)
	}
	if out := NewEvalsView().View(); !strings.Contains(out, "Reading") {
		t.Errorf("before the first reading:\n%s", out)
	}
}

// Enter opens the selected pattern: its corrections on top, the selected one whole below; marks with space;
// Targets is the marked rows, else the selected one; Back returns to the patterns, then leaves the view.
func TestEvalsView_OpenAndMark(t *testing.T) {
	v := newEvalsTestView(120, 30)
	v.Move(1)
	id, ok := v.OpenSelected()
	if !ok || id != "scope_to_what_was_given" || v.Level() != EvalsPattern {
		t.Fatalf("opened %q %v, level %q", id, ok, v.Level())
	}
	a, b := evalsCorrection(1, "you said it passed, but you never ran the e2e tests"), evalsCorrection(2, "check the doc first")
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{a, b}}, map[string]evals.Review{
		b.CaseKey: {Verdict: evals.VerdictKeep}})
	out := v.View()
	for _, want := range []string{"scope_to_what_was_given", "2 corrections", "❯", "new", "kept", "YOU ASKED", "AGENT SAID", "YOU SAID",
		"you said it passed, but you never ran the e2e tests", "All tests pass"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if got := v.Targets(); len(got) != 1 || got[0] != a.CaseKey {
		t.Errorf("targets without marks %v", got)
	}
	v.ToggleMark()
	v.Move(1)
	v.ToggleMark()
	if got := v.Targets(); len(got) != 2 {
		t.Errorf("two marked: %v", got)
	}
	if !strings.Contains(v.View(), "2 marked") {
		t.Errorf("marks not shown:\n%s", v.View())
	}
	v.ClearMarks()
	if got := v.Targets(); len(got) != 1 || got[0] != b.CaseKey {
		t.Errorf("after clearing, the selected one: %v", got)
	}
	if !v.Back() || v.Level() != EvalsPatterns {
		t.Error("Back from a pattern")
	}
	if v.Back() {
		t.Error("Back on the patterns should leave the view")
	}
}

// Forty corrections on a short screen: the selection stays visible as it moves to the bottom; the detail pane
// scrolls on its own and goes back to the top when the selection moves.
func TestEvalsView_Scroll(t *testing.T) {
	v := newEvalsTestView(120, 24)
	v.OpenSelected()
	var items []evals.Correction
	for i := range 40 {
		items = append(items, evalsCorrection(i+1, fmt.Sprintf("correction number %02d %s", i+1, strings.Repeat("long words ", 200))))
	}
	v.SetCorrections(controller.CorrectionList{Items: items}, nil)
	v.Bottom()
	out := v.View()
	if !strings.Contains(out, "correction number 40") || strings.Count(out, "\n") > 24 {
		t.Errorf("bottom not visible or screen too tall (%d lines):\n%s", strings.Count(out, "\n"), out)
	}
	before := v.View()
	v.ScrollDetail(3)
	if v.View() == before {
		t.Error("J did not scroll the detail")
	}
	v.Move(-1)
	v.ScrollDetail(0)
	if v.DetailOffset() != 0 {
		t.Errorf("detail offset %d after moving; want 0", v.DetailOffset())
	}
	v.Top()
	if !strings.Contains(v.View(), "correction number 01") {
		t.Error("top not visible")
	}
}

// w cycles 7d, 30d, 90d, all, and the header says which.
func TestEvalsView_Window(t *testing.T) {
	v := newEvalsTestView(120, 30)
	want := []struct {
		label  string
		window time.Duration
	}{{"last 90 days", 90 * 24 * time.Hour}, {"all time", 0}, {"last 7 days", 7 * 24 * time.Hour}, {"last 30 days", 30 * 24 * time.Hour}}
	for _, w := range want {
		v.CycleWindow()
		if v.Window() != w.window || !strings.Contains(v.View(), w.label+" (w)") {
			t.Errorf("after w: %v, header %q", v.Window(), strings.SplitN(v.View(), "\n", 2)[0])
		}
	}
}

// The review queue counts down, and a type pick lists the types and returns the chosen one.
func TestEvalsView_QueueAndTypePick(t *testing.T) {
	v := newEvalsTestView(120, 30)
	v.OpenQueue()
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{evalsCorrection(1, "a"), evalsCorrection(2, "b")}}, nil)
	if v.Level() != EvalsQueue || !strings.Contains(v.View(), "1 of 2") {
		t.Errorf("queue:\n%s", v.View())
	}
	v.StartTypePick([]string{"a_type", "b_type"})
	if !v.Picking() || !strings.Contains(v.View(), "b_type") {
		t.Fatalf("pick:\n%s", v.View())
	}
	v.Move(1)
	if got, ok := v.Picked(); !ok || got != "b_type" || v.Picking() {
		t.Errorf("picked %q %v", got, ok)
	}
}

// Escape sequences in recorded text never reach the screen; no line is wider than the screen; at 70 columns the
// words of the correction still show.
func TestEvalsView_PlainAndNarrow(t *testing.T) {
	for _, w := range []int{120, 90, 70} {
		v := newEvalsTestView(w, 30)
		v.OpenSelected()
		c := evalsCorrection(1, "said \x1b[31mthis\x07 and more words after it")
		c.Project = "pro\x1b]0;x\aject"
		v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{c}}, nil)
		out := v.View()
		if strings.ContainsAny(out, "\x1b\a") {
			t.Errorf("%d columns: control characters reached the screen", w)
		}
		if !strings.Contains(out, "this and more words") {
			t.Errorf("%d columns: the correction's words are gone:\n%s", w, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if n := utf8.RuneCountInString(line); n > w {
				t.Errorf("%d columns: a line of %d: %q", w, n, line)
			}
		}
	}
}

// A paste wrapper in what you said shows as [pasted], in the list and in the detail.
func TestEvalsView_Pasted(t *testing.T) {
	v := newEvalsTestView(120, 30)
	v.OpenSelected()
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{evalsCorrection(1, `<pasted_content id="1">error: schema 6</pasted_content id="1">`)}}, nil)
	if out := v.View(); strings.Contains(out, "pasted_content") || strings.Count(out, "[pasted] error: schema 6") != 2 {
		t.Errorf("paste wrapper:\n%s", out)
	}
}

// Inside a pattern or the queue, unreadable lines are said, so a torn line never hides a correction silently.
func TestEvalsView_UnreadableInsideAPattern(t *testing.T) {
	v := newEvalsTestView(120, 30)
	v.OpenSelected()
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{evalsCorrection(1, "a")}, Unreadable: 2}, nil)
	if !strings.Contains(v.View(), "2 lines could not be read") {
		t.Errorf("no unreadable note:\n%s", v.View())
	}
}

// Under 100 columns the patterns page drops the week strip so pattern names keep their room: at 70 a 24-character
// name is whole.
func TestEvalsView_NarrowPatterns(t *testing.T) {
	out := newEvalsTestView(70, 30).View()
	if !strings.Contains(out, "verify_before_concluding") || strings.Contains(out, "13 WEEKS") {
		t.Errorf("70 columns:\n%s", out)
	}
	if out := newEvalsTestView(120, 30).View(); !strings.Contains(out, "13 WEEKS") {
		t.Errorf("120 columns lost the strip:\n%s", out)
	}
}

// A type sort proposed and the owner has not confirmed says so in the detail.
func TestEvalsView_ProposedType(t *testing.T) {
	v := newEvalsTestView(120, 30)
	v.OpenSelected()
	c := evalsCorrection(1, "a")
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{c}}, map[string]evals.Review{c.CaseKey: {By: "sort"}})
	if !strings.Contains(v.View(), "verify_before_concluding (proposed)") {
		t.Errorf("no proposed mark:\n%s", v.View())
	}
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{c}}, map[string]evals.Review{c.CaseKey: {By: "owner", Verdict: evals.VerdictKeep}})
	if strings.Contains(v.View(), "(proposed)") {
		t.Errorf("a confirmed type still marked proposed:\n%s", v.View())
	}
}

// On a short screen the selected pattern stays visible above the sentence.
func TestEvalsView_SelectedVisibleOnShortScreen(t *testing.T) {
	v := newEvalsTestView(120, 9)
	r := evalsReport()
	for i := range 12 {
		r.Patterns = append(r.Patterns, controller.Pattern{ID: fmt.Sprintf("type_%02d", i), Label: fmt.Sprintf("type_%02d", i), All: 1, New: 1})
	}
	v.SetPatterns(r)
	v.Bottom()
	if out := v.View(); !strings.Contains(out, "❯ type_11") {
		t.Errorf("the selected last pattern is off a 9-line screen:\n%s", out)
	}
}

// Colour and weight carry state: the selected pattern is bold, REVIEWED is amber while corrections wait, and a fix
// with corrections since is red. Checked with a colour profile forced, since a test has no terminal.
func TestEvalsView_Colours(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(prev)
	out := newEvalsTestView(120, 30).View()
	var selected, other string
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, "verify_before_concluding") && strings.Contains(l, "❯"):
			selected = l
		case strings.Contains(l, "scope_to_what_was_given"):
			other = l
		}
	}
	if !strings.Contains(selected, "\x1b[1m") || strings.Contains(other, "\x1b[1mscope") {
		t.Errorf("bold: selected %q, other %q", selected, other)
	}
	if !strings.Contains(selected, systemWarnStyle.Render("      3/6")) {
		t.Errorf("REVIEWED not amber while corrections wait: %q", selected)
	}
	if !strings.Contains(selected, healthFailStyle.Render("applied · 1 since")) {
		t.Errorf("a fix with corrections since is not red: %q", selected)
	}
	// A pattern with every correction reviewed shows REVIEWED green, not amber.
	done := NewEvalsView()
	done.SetSize(120, 30)
	done.SetPatterns(controller.PatternReport{Total: 2, Patterns: []controller.Pattern{{ID: "settled", Label: "settled", All: 2, New: 0}}})
	if out := done.View(); !strings.Contains(out, healthOKStyle.Render("      2/2")) {
		t.Errorf("a fully reviewed pattern is not green:\n%q", out)
	}
	// A fix with nothing since is green, no fix is dim, and a row with nothing in the window is dim throughout.
	mixed := NewEvalsView()
	mixed.SetSize(120, 30)
	mixed.SetPatterns(controller.PatternReport{Total: 2, Patterns: []controller.Pattern{
		{ID: "holding", Label: "holding", All: 1, Fixes: []controller.PatternFix{{Since: 0, Settled: true}}},
		{ID: "unfixed", Label: "unfixed", All: 1},
		{ID: "quiet", Label: "quiet", All: 0}}})
	out = mixed.View()
	if !strings.Contains(out, healthOKStyle.Render("applied · 0 since")) || !strings.Contains(out, healthDimStyle.Render("none")) {
		t.Errorf("fix colours:\n%q", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "quiet") && !strings.HasPrefix(l, healthDimStyle.Render("")[:4]) {
			t.Errorf("a row with nothing in the window is not dim: %q", l)
		}
	}
}

// At exactly 80 columns LAST is still shown; under it, it goes.
func TestEvalsView_LastColumnAt80(t *testing.T) {
	if out := newEvalsTestView(80, 30).View(); !strings.Contains(out, "LAST") {
		t.Errorf("80 columns lost LAST:\n%s", out)
	}
	if out := newEvalsTestView(79, 30).View(); strings.Contains(out, "LAST") {
		t.Errorf("79 columns kept LAST:\n%s", out)
	}
}

// A pattern with nothing in the window is not shown as reviewed, and the rule and the sentence under the table
// fit the screen: the rule is the width less two, and no sentence line passes the width.
func TestEvalsView_EmptyPatternAndSentenceWidth(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(prev)
	v := NewEvalsView()
	v.SetSize(100, 30)
	v.SetPatterns(controller.PatternReport{Patterns: []controller.Pattern{{ID: "quiet", Label: "quiet", All: 0}}})
	out := v.View()
	if strings.Contains(out, healthOKStyle.Render("      0/0")) {
		t.Errorf("an empty pattern shows REVIEWED green:\n%q", out)
	}
	lipgloss.SetColorProfile(termenv.Ascii)
	long := newEvalsTestView(60, 30)
	// The view clips each line to the width, so a sentence wrapped too wide loses words: all of it must show.
	if flat := strings.Join(strings.Fields(long.View()), " "); !strings.Contains(flat, "the mistake keeps coming back after it.") {
		t.Errorf("the sentence lost words at 60 columns:\n%s", long.View())
	}
	afterRule := false
	for _, l := range strings.Split(long.View(), "\n") {
		if strings.Contains(l, "──") {
			afterRule = true
			if n := len([]rune(strings.TrimSpace(l))); n != 58 {
				t.Errorf("rule is %d wide at 60 columns, want 58", n)
			}
			continue
		}
		if w := len([]rune(l)); afterRule && w > 59 { // the sentence: one space of margin, text wrapped at width less two
			t.Errorf("line %d wide at 60 columns: %q", w, l)
		}
	}
}

func readingView(t *testing.T) (*EvalsView, []evals.Correction) {
	t.Helper()
	v := newEvalsTestView(100, 40)
	if _, ok := v.OpenSelected(); !ok {
		t.Fatal("no pattern opened")
	}
	items := []evals.Correction{evalsCorrection(1, "but did you run it?"), evalsCorrection(2, "second"), evalsCorrection(3, "third")}
	v.SetCorrections(controller.CorrectionList{Items: items}, nil)
	return v, items
}

// Enter opens the selected correction to read: its stored excerpts at once, while the transcript is read, then the
// context in sections (what was asked, the agent's whole answer as Markdown with the tools the turn used, what the
// owner said, how the agent answered), ending in the question the owner decides.
func TestEvalsView_Reading(t *testing.T) {
	v, items := readingView(t)
	key, ok := v.StartReading()
	if !ok || key != items[0].CaseKey || !v.Reading() {
		t.Fatalf("StartReading: %q %v", key, ok)
	}
	out := v.View()
	for _, want := range []string{"1 of 3", "Reading the transcript", "All tests pass, the branch is ready."} {
		if !strings.Contains(out, want) {
			t.Errorf("before the context, missing %q:\n%s", want, out)
		}
	}
	v.SetContext("another-key", controller.CorrectionContext{Found: true, Asked: "WRONG"})
	if strings.Contains(v.View(), "WRONG") {
		t.Error("a context read for another correction was shown")
	}
	v.SetContext(key, controller.CorrectionContext{Found: true, Turn: 2, Asked: "run the suite", Tools: []string{"Bash ×2", "Read"},
		Answer: "## Result\nAll tests pass, the branch is ready.\n\n- go test ./...", YouSaid: "but did you run it?", Then: "You are right, I did not."})
	out = v.View()
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"YOU ASKED", "run the suite", "THE AGENT ANSWERED · turn 2 · Bash ×2, Read", "Result", "go test ./...",
		"YOU SAID", "but did you run it?", "THEN THE AGENT", "You are right, I did not.", "IS THIS A verify_before_concluding MISTAKE?",
		"y keep", "x drop"} {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "## Result") {
		t.Errorf("the answer's Markdown was not rendered:\n%s", out)
	}
	// Moving reads the next one: the context is cleared until its own arrives.
	v.Move(1)
	if v.ReadingKey() != items[1].CaseKey || strings.Contains(v.View(), "You are right, I did not.") {
		t.Errorf("after j: key %q, old context still shown", v.ReadingKey())
	}
	if !v.Back() || v.Reading() || v.Level() != EvalsPattern {
		t.Errorf("Esc did not return to the list: reading %v, level %q", v.Reading(), v.Level())
	}
}

// Without the transcript the stored excerpts stay, with why; a long answer scrolls with J and K; no line is wider
// than the screen.
func TestEvalsView_ReadingMissingAndScroll(t *testing.T) {
	v, items := readingView(t)
	key, _ := v.StartReading()
	v.SetContext(key, controller.CorrectionContext{Missing: "the session's transcript is gone: the stored excerpts only",
		Asked: items[0].Request, Answer: items[0].WrongResponse.Excerpt, YouSaid: items[0].Said.Text})
	if out := v.View(); !strings.Contains(out, "transcript is gone") || !strings.Contains(out, "All tests pass") {
		t.Errorf("missing context:\n%s", out)
	}
	long := strings.Repeat("a long line of the answer that wraps over the width of the screen ", 120)
	v.SetContext(key, controller.CorrectionContext{Found: true, Turn: 2, Asked: "q", Answer: long, YouSaid: "s"})
	top := v.View()
	v.ScrollDetail(3)
	if v.View() == top {
		t.Error("J did not scroll the reading page")
	}
	for _, l := range strings.Split(top, "\n") {
		if lipgloss.Width(l) > 100 {
			t.Errorf("a line %d wide on a 100-column screen", lipgloss.Width(l))
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(top), " "), "a long line of the answer that wraps over the width") {
		t.Error("the answer was cut instead of wrapped")
	}
}

// Reading is only for a list of corrections: on the patterns there is nothing to read.
func TestEvalsView_ReadingNeedsACorrection(t *testing.T) {
	v := newEvalsTestView(100, 40)
	if _, ok := v.StartReading(); ok || v.Reading() {
		t.Error("reading started on the patterns")
	}
}

// A heading and the line under it stay two lines.
func TestEvalsView_ReadingKeepsLines(t *testing.T) {
	v, _ := readingView(t)
	key, _ := v.StartReading()
	v.SetContext(key, controller.CorrectionContext{Found: true, Asked: "q", Answer: "## Result\nAll tests pass.", YouSaid: "s"})
	for _, l := range strings.Split(v.View(), "\n") {
		if strings.Contains(l, "Result") && strings.Contains(l, "All tests pass") {
			t.Errorf("heading and text on one line: %q", l)
		}
	}
}

// Reading, a decision is about the correction on screen only, whatever was marked in the list; when the list is
// read again and another correction takes the row, the old context and scroll go.
func TestEvalsView_ReadingTargetsAndRefresh(t *testing.T) {
	v, items := readingView(t)
	v.ToggleMark() // marks items[0]
	v.Move(1)
	key, _ := v.StartReading()
	if got := v.Targets(); len(got) != 1 || got[0] != key || key != items[1].CaseKey {
		t.Errorf("targets %v while reading %s; want that one alone", got, key)
	}
	v.SetContext(key, controller.CorrectionContext{Found: true, Asked: "q", Answer: "OLD ANSWER", YouSaid: "s"})
	v.ScrollDetail(4)
	// The queue drops the decided one: items[2] takes its row.
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{items[0], items[2]}}, nil)
	if strings.Contains(v.View(), "OLD ANSWER") || v.DetailOffset() != 0 {
		t.Errorf("the previous correction's context survived the refresh (offset %d)", v.DetailOffset())
	}
	if k, need := v.NeedsContext(); !need || k != items[2].CaseKey {
		t.Errorf("needs context for %q (%v), want %q", k, need, items[2].CaseKey)
	}
}

// After a decision while reading a pattern, the view moves past the decided correction only if it is still on the
// row once the list is read again (a retype takes it out of the pattern, and the next one is already there).
func TestEvalsView_AdvancePastDecided(t *testing.T) {
	v, items := readingView(t)
	key, _ := v.StartReading()
	v.AdvancePast(key)
	v.SetCorrections(controller.CorrectionList{Items: items}, nil) // kept: still listed
	if v.ReadingKey() != items[1].CaseKey {
		t.Errorf("after a keep: reading %q, want the next", v.ReadingKey())
	}
	v.AdvancePast(v.ReadingKey())
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{items[0], items[2]}}, nil) // retyped: gone
	if v.ReadingKey() != items[2].CaseKey {
		t.Errorf("after a retype: reading %q, want %q, not one further", v.ReadingKey(), items[2].CaseKey)
	}
}

// The reading header keeps the labels the list shows: a preference, and a type sort proposed.
func TestEvalsView_ReadingLabels(t *testing.T) {
	v, items := readingView(t)
	pref := items[0]
	pref.Kind = evals.KindPreference
	v.SetCorrections(controller.CorrectionList{Items: []evals.Correction{pref, items[1]}},
		map[string]evals.Review{items[1].CaseKey: {By: "sort"}})
	v.StartReading()
	if !strings.Contains(v.View(), "preference") {
		t.Errorf("no preference label:\n%s", v.View())
	}
	v.Move(1)
	if !strings.Contains(v.View(), "(proposed)") {
		t.Errorf("no proposed label:\n%s", v.View())
	}
}

// A Markdown hard line break (two trailing spaces) does not repeat text.
func TestMarkdownWrapped_HardBreak(t *testing.T) {
	got := strings.Join(markdownWrapped("first line  \nsecond line", 100), "\n")
	if strings.Count(got, "first") != 1 || strings.Count(got, "second") != 1 {
		t.Errorf("text repeated: %q", got)
	}
}

// While the type picker is open the row never moves under it: no advance, and if its correction leaves the row
// the picker closes, so a type is never set on another correction.
func TestEvalsView_PickerHoldsItsCorrection(t *testing.T) {
	v, items := readingView(t)
	key, _ := v.StartReading()
	v.AdvancePast(key)
	v.StartTypePick([]string{"a_type"})
	v.SetCorrections(controller.CorrectionList{Items: items}, nil)
	if !v.Picking() || v.ReadingKey() != key {
		t.Errorf("the refresh moved the row under the open picker: picking %v, row %q", v.Picking(), v.ReadingKey())
	}
	v.SetCorrections(controller.CorrectionList{Items: items[1:]}, nil) // its correction is gone
	if v.Picking() {
		t.Error("the picker stayed open on another correction")
	}
}

// A new fix with nothing since is drawn neutral, not green: it has not held long enough to say.
func TestEvalsView_NewFixNeutral(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(prev)
	v := NewEvalsView()
	v.SetSize(120, 30)
	v.SetPatterns(controller.PatternReport{Total: 1, Patterns: []controller.Pattern{{ID: "fresh", Label: "fresh", All: 1,
		Fixes: []controller.PatternFix{{Since: 0, Settled: false, Age: "2h"}}}}})
	out := v.View()
	if strings.Contains(out, healthOKStyle.Render("applied · 0 since · 2h")) || !strings.Contains(out, "applied · 0 since · 2h") {
		t.Errorf("a new fix is green or missing:\n%q", out)
	}
}
