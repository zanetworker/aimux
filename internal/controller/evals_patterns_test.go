package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

func patternStore(t *testing.T) evals.Store {
	t.Helper()
	return evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
}

func corr(session, ft, kind string, at time.Time) evals.Correction {
	turn := "2"
	c := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
		Harness: "claude-code", Project: "aimux", CapturedAt: at, Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
		Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "no"}, Kind: kind}
	if ft != "" {
		c.FailureType = &ft
	}
	return c
}

func patternByID(r PatternReport, id string) (Pattern, bool) {
	for _, p := range r.Patterns {
		if p.ID == id {
			return p, true
		}
	}
	return Pattern{}, false
}

// Counts per pattern: a preference with a type counts only under preferences; an untyped error under untyped;
// the week strip puts a correction exactly 13 weeks old in the oldest bucket and one older outside it; New counts
// corrections with no verdict.
func TestPatterns_Counts(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	week := 7 * 24 * time.Hour
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("a1", "verify_before_concluding", evals.KindError, now.Add(-time.Hour)),
		corr("a2", "verify_before_concluding", evals.KindError, now.Add(-13*week+time.Minute)),
		corr("a3", "verify_before_concluding", evals.KindError, now.Add(-13*week-time.Minute)),
		corr("p1", "verify_before_concluding", evals.KindPreference, now.Add(-2*time.Hour)),
		corr("u1", "", evals.KindError, now.Add(-3*time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := Review(s, evals.CaseKey("a1", "2", 0), evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	r, err := Patterns(s, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	v, ok := patternByID(r, "verify_before_concluding")
	if !ok || v.All != 3 || v.New != 2 || v.Weeks[12] != 1 || v.Weeks[0] != 1 || !v.Newest.Equal(now.Add(-time.Hour)) {
		t.Errorf("verify: %+v", v)
	}
	if p, ok := patternByID(r, "preferences"); !ok || p.All != 1 || p.Label != "(preferences)" {
		t.Errorf("preferences: %+v", p)
	}
	if u, ok := patternByID(r, "untyped"); !ok || u.All != 1 || u.Label != "(no type yet)" {
		t.Errorf("untyped: %+v", u)
	}
	if r.Total != 5 || r.New != 4 {
		t.Errorf("totals %d, %d", r.Total, r.New)
	}
	// A window counts only inside it; the week strip does not change.
	w, _ := Patterns(s, 2*time.Hour, now)
	if v, _ := patternByID(w, "verify_before_concluding"); v.All != 1 || v.Weeks[0] != 1 {
		t.Errorf("windowed: %+v", v)
	}
}

// A dropped correction leaves every count; a retyped one moves to its new type.
func TestPatterns_ReviewsApply(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("a1", "verify_before_concluding", evals.KindError, now.Add(-time.Hour)),
		corr("a2", "verify_before_concluding", evals.KindError, now.Add(-time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	ft := "scope_to_what_was_given"
	_ = Review(s, evals.CaseKey("a1", "2", 0), evals.VerdictDrop, nil, nil, now)
	_ = Review(s, evals.CaseKey("a2", "2", 0), evals.VerdictRetype, &ft, nil, now)
	r, _ := Patterns(s, 0, now)
	if _, ok := patternByID(r, "verify_before_concluding"); ok {
		t.Errorf("a pattern of only a dropped and a moved correction is still listed: %+v", r.Patterns)
	}
	if p, ok := patternByID(r, ft); !ok || p.All != 1 {
		t.Errorf("retyped: %+v", p)
	}
	if r.Total != 1 {
		t.Errorf("total %d; the dropped one left out", r.Total)
	}
}

// Each applied pattern fix of a type says how many corrections of that type came after it.
func TestPatterns_FixSince(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	fixAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("a1", "verify_before_concluding", evals.KindError, fixAt.Add(-time.Hour)),
		corr("a2", "verify_before_concluding", evals.KindError, fixAt.Add(time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendFix(evals.Fix{Schema: evals.FixSchema, FixID: "f1", Kind: evals.KindPattern, FailureType: "verify_before_concluding",
		Target: evals.Target{Type: "hook", Path: "~/.claude/hooks/verify.sh"}, Text: "t", Status: evals.StatusApplied, At: fixAt, By: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendFix(evals.Fix{Schema: evals.FixSchema, FixID: "f2", Kind: evals.KindPattern, FailureType: "verify_before_concluding",
		Target: evals.Target{Type: "rule", Path: "r.md"}, Text: "t", Status: evals.StatusProposed, At: fixAt, By: "owner"}); err != nil {
		t.Fatal(err)
	}
	r, _ := Patterns(s, 0, now)
	v, _ := patternByID(r, "verify_before_concluding")
	if len(v.Fixes) != 1 || v.Fixes[0].Since != 1 || v.Fixes[0].Where != "~/.claude/hooks/verify.sh" {
		t.Errorf("fixes %+v; want the applied one, one correction since", v.Fixes)
	}
}

// Torn lines in corrections and in reviews are counted; the readable patterns are still listed.
func TestPatterns_Unreadable(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{corr("a1", "verify_before_concluding", evals.KindError, now)}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, filepath.Join(s.Dir, "corrections.jsonl"), `{"schema":"correction/v1","torn`)
	appendRaw(t, filepath.Join(s.Dir, "reviews.jsonl"), `{"schema":"review/v1","torn`)
	r, err := Patterns(s, 0, now)
	if err != nil || r.Unreadable != 2 || len(r.Patterns) != 1 {
		t.Errorf("report %+v, %v", r, err)
	}
}

// A pattern's corrections, newest first, as reviewed (dropped ones included, so a drop can be undone), with the
// standing reviews.
func TestPatternCorrections(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("a1", "verify_before_concluding", evals.KindError, now.Add(-2*time.Hour)),
		corr("a2", "verify_before_concluding", evals.KindError, now.Add(-time.Hour)),
		corr("b1", "scope_to_what_was_given", evals.KindError, now),
	}); err != nil {
		t.Fatal(err)
	}
	_ = Review(s, evals.CaseKey("a1", "2", 0), evals.VerdictDrop, nil, nil, now)
	list, reviews, err := PatternCorrections(s, "verify_before_concluding", 0, now)
	if err != nil || len(list.Items) != 2 || list.Items[0].SessionID != "a2" || reviews[evals.CaseKey("a1", "2", 0)].Verdict != evals.VerdictDrop {
		t.Errorf("list %+v, reviews %+v, %v", list.Items, reviews, err)
	}
}

func appendRaw(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

// The shared wording: the week strip scales to the busiest week (an empty week is a space); the fix line says
// "none", or the latest applied fix and what came since; ages read as people say them.
func TestPatternWording(t *testing.T) {
	if got := WeekStrip([]int{0, 1, 8}); got != " ▁█" {
		t.Errorf("strip = %q", got)
	}
	if got := WeekStrip([]int{0, 0}); got != "  " {
		t.Errorf("empty strip = %q", got)
	}
	if got := FixLine(Pattern{ID: "x"}); got != "none" {
		t.Errorf("no fix = %q", got)
	}
	if got := FixLine(Pattern{ID: PatternPreferences}); got != "-" {
		t.Errorf("preferences = %q", got)
	}
	p := Pattern{ID: "x", Fixes: []PatternFix{{Since: 0, Settled: true}, {Since: 5, Settled: true}}} // settled: a week or more old
	if got := FixLine(p); got != "applied · 0 since" {
		t.Errorf("latest fix = %q", got)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		at   time.Time
		want string
	}{{now.Add(-30 * time.Second), "now"}, {now.Add(-5 * time.Minute), "5m ago"}, {now.Add(-2 * time.Hour), "2h ago"},
		{now.Add(-3 * 24 * time.Hour), "3d ago"}, {now.Add(-9 * 24 * time.Hour), now.Add(-9 * 24 * time.Hour).Local().Format("Jan 02")}, {time.Time{}, "-"}} { // a date is the local day
		if got := Ago(c.at, now); got != c.want {
			t.Errorf("Ago(%v) = %q, want %q", now.Sub(c.at), got, c.want)
		}
	}
}

// Patterns with nothing in the window (kept for their week strip) come after preferences and untyped, so the rows
// with corrections to look at come first.
func TestPatterns_EmptyInWindowLast(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("a1", "old_type", evals.KindError, now.Add(-40*24*time.Hour)),
		corr("u1", "", evals.KindError, now.Add(-time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	r, _ := Patterns(s, 30*24*time.Hour, now)
	if len(r.Patterns) != 2 || r.Patterns[0].ID != PatternUntyped || r.Patterns[1].ID != "old_type" {
		t.Errorf("order %+v", r.Patterns)
	}
}

// SaidText shows Claude Code's paste wrapper as "[pasted]" and keeps the words.
func TestSaidText(t *testing.T) {
	in := `look: <pasted_content id="8955">error: schema 6</pasted_content id="8955"> fix it`
	if got := SaidText(in); got != "look: [pasted] error: schema 6 fix it" {
		t.Errorf("SaidText = %q", got)
	}
	// Cut off before its closing tag (an excerpt was clipped): the opening tag still becomes [pasted].
	if got := SaidText(`what about here: <pasted_content id="0ee2"> Meeting Title: Sync`); got != "what about here: [pasted] Meeting Title: Sync" {
		t.Errorf("unclosed = %q", got)
	}
	if got := SaidText("plain words"); got != "plain words" {
		t.Errorf("plain = %q", got)
	}
}

// Keeping a correction of a proposed type (new:foo) promotes it to foo, and the correction counts under foo: one
// row, not a new:foo row beside a foo row.
func TestPatterns_PromotedTypeIsOneRow(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("a1", "new:claims_unseen", evals.KindError, now.Add(-time.Hour)),
		corr("a2", "claims_unseen", evals.KindError, now.Add(-2*time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	if err := Review(s, evals.CaseKey("a1", "2", 0), evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	r, _ := Patterns(s, 0, now)
	if len(r.Patterns) != 1 || r.Patterns[0].ID != "claims_unseen" || r.Patterns[0].All != 2 {
		t.Errorf("patterns %+v; want one claims_unseen row of 2", r.Patterns)
	}
}

// The sentence about a pattern says, in plain words, its size, how much is reviewed, and what its last fix is
// doing: not holding when corrections came after it.
func TestPatternSentence(t *testing.T) {
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		p    Pattern
		want []string
	}{
		{Pattern{ID: "dont_overstate", All: 41, New: 31, Fixes: []PatternFix{{At: at, Where: "/x/skills/humanizer/SKILL.md", Since: 30}}},
			[]string{"41 corrections in the last 30 days", "10 reviewed", "Its last fix ("+at.Local().Format("Jan 02")+", humanizer) has had 30 corrections since: the mistake keeps coming back after it"}},
		{Pattern{ID: "verify", All: 5, New: 0, Fixes: []PatternFix{{At: at, Where: "/x/hooks/verify.py", Since: 0}}},
			[]string{"5 corrections", "all reviewed", "no corrections since"}},
		{Pattern{ID: "scope", All: 1, New: 1}, []string{"1 correction in", "none reviewed yet", "No fix recorded for it yet"}},
		{Pattern{ID: PatternUntyped, All: 9, New: 9}, []string{"no type yet", "Enter, then t", "aimux evals sort"}},
	}
	for _, c := range cases {
		got := PatternSentence(c.p, "the last 30 days")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", c.p.ID, got, w)
			}
		}
	}
}

// A skill's place is its folder, even when the path is only that folder and SKILL.md.
func TestFixPlace(t *testing.T) {
	for in, want := range map[string]string{"humanizer/SKILL.md": "humanizer", "/x/skills/poc/SKILL.md": "poc", "/x/hooks/verify.py": "verify.py", "SKILL.md": "SKILL.md"} {
		if got := FixPlace(in); got != want {
			t.Errorf("FixPlace(%q) = %q, want %q", in, got, want)
		}
	}
}

// A fix applied less than a week ago with nothing since says how long it has had: no correction in two hours is not
// yet a fix that holds. After a week it reads as before; corrections since read the same at any age.
func TestFixLine_NewFix(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{corr("s1", fixType, evals.KindError, now.Add(-30*24*time.Hour))}); err != nil {
		t.Fatal(err)
	}
	add := func(id string, at time.Time) {
		f := proposal(id, at)
		f.Status, f.Applied = evals.StatusApplied, &evals.Applied{At: at, What: "x"}
		if err := s.AppendFix(f); err != nil {
			t.Fatal(err)
		}
	}
	add("f-new", now.Add(-2*time.Hour))
	r, _ := Patterns(s, 0, now)
	p, _ := patternByID(r, fixType)
	if got := FixLine(p); got != "applied · 0 since · 2h" || p.Fixes[0].Settled {
		t.Errorf("two hours old: %q, settled %v", got, p.Fixes[0].Settled)
	}
	r, _ = Patterns(s, 0, now.Add(8*24*time.Hour))
	p, _ = patternByID(r, fixType)
	if got := FixLine(p); got != "applied · 0 since" || !p.Fixes[0].Settled {
		t.Errorf("eight days old: %q, settled %v", got, p.Fixes[0].Settled)
	}
	if _, err := s.AppendCorrections([]evals.Correction{corr("s2", fixType, evals.KindError, now.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	r, _ = Patterns(s, 0, now)
	p, _ = patternByID(r, fixType)
	if got := FixLine(p); got != "applied · 1 since" {
		t.Errorf("one since, new: %q", got)
	}
	// Exactly a week is settled.
	r, _ = Patterns(s, 0, now.Add(-2*time.Hour).Add(7*24*time.Hour))
	if p, _ = patternByID(r, fixType); !p.Fixes[0].Settled {
		t.Error("a fix applied exactly a week ago is not settled")
	}
}
