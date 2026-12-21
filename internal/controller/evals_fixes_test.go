package controller

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

const fixType = "scope_to_what_was_given"

func proposal(id string, at time.Time) evals.Fix {
	return evals.Fix{Schema: evals.FixSchema, FixID: id, Kind: evals.KindPattern, FailureType: fixType,
		Target: evals.Target{Type: "rule", Path: "/h/.claude/rules/scope.md"}, Text: "say what was given",
		Status: evals.StatusProposed, At: at, By: evals.ByPropose, Why: "spans projects", Cases: []string{"aaaaaaaaaaaa"}}
}

// A proposed or approved fix is open; a later fix naming it in supersedes closes it; applied and dropped fixes are
// not open; another type's fix is not this type's.
func TestOpenFix(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	p1 := proposal("p1", at)
	if got, ok := OpenFix([]evals.Fix{p1}, fixType); !ok || got.FixID != "p1" {
		t.Fatalf("a proposed fix is not open: %v %v", got.FixID, ok)
	}
	p2 := proposal("p2", at.Add(time.Hour))
	p2.Supersedes = "p1"
	if got, ok := OpenFix([]evals.Fix{p1, p2}, fixType); !ok || got.FixID != "p2" {
		t.Errorf("after a revision: open %q, want p2", got.FixID)
	}
	approved := p2
	approved.Status, approved.At = evals.StatusApproved, at.Add(2*time.Hour)
	if got, ok := OpenFix([]evals.Fix{p1, p2, approved}, fixType); !ok || got.Status != evals.StatusApproved {
		t.Errorf("an approved fix is not open: %+v", got)
	}
	dropped := p2
	dropped.Status = evals.StatusDropped
	if _, ok := OpenFix([]evals.Fix{p1, p2, dropped}, fixType); ok {
		t.Error("a dropped fix is open")
	}
	if _, ok := OpenFix([]evals.Fix{p1}, "another_type"); ok {
		t.Error("another type's fix is open for this type")
	}
}

// The fix page: kept and unreviewed corrections counted apart, dropped ones left out, projects over both; past
// applied fixes with corrections since as the FIX column counts them; notes no draft carried yet; the open fix.
func TestReadFixPage(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	var cs []evals.Correction
	for i, p := range []string{"a", "a", "b", "c", "c", "d", "e"} {
		c := corr("s"+string(rune('0'+i)), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Hour))
		c.Project = "/x/" + p
		cs = append(cs, c)
	}
	if _, err := s.AppendCorrections(cs); err != nil {
		t.Fatal(err)
	}
	for _, c := range cs[:5] {
		if err := Review(s, c.CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := Review(s, cs[5].CaseKey, evals.VerdictDrop, nil, nil, now); err != nil { // project d: dropped
		t.Fatal(err)
	}
	// cs[6] (project e) stays unreviewed.
	old := evals.Fix{Schema: evals.FixSchema, FixID: "m1", Kind: evals.KindPattern, FailureType: fixType,
		Target: evals.Target{Type: "skill", Path: "/h/s/humanizer/SKILL.md"}, Text: "x", Status: evals.StatusApplied,
		At: now.Add(-3*time.Hour - 30*time.Minute), By: "cl"}
	open := proposal("p1", now.Add(-time.Minute))
	open.Notes = []string{"n1"}
	for _, f := range []evals.Fix{old, open} {
		if err := s.AppendFix(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"n1", "n2"} {
		if err := s.AppendNote(evals.Note{Schema: evals.NoteSchema, NoteID: id, FailureType: fixType, Text: "note " + id, At: now, By: "owner"}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := ReadFixPage(s, fixType, now)
	if err != nil {
		t.Fatal(err)
	}
	if page.Kept != 5 || page.Unreviewed != 1 || page.Projects != 4 {
		t.Errorf("kept %d unreviewed %d projects %d; want 5, 1, 4 (a, b, c, e)", page.Kept, page.Unreviewed, page.Projects)
	}
	// Corrections after the migrated fix (3h30m ago): those 1h, 2h and 3h ago, not dropped.
	if len(page.Past) != 1 || page.Past[0].Since != 3 || page.Past[0].TargetType != "skill" {
		t.Errorf("past %+v; want one skill fix with 3 since", page.Past)
	}
	if len(page.Notes) != 2 || len(page.Uncarried) != 1 || page.Uncarried[0].NoteID != "n2" {
		t.Errorf("notes %d, uncarried %+v; want n2 alone uncarried", len(page.Notes), page.Uncarried)
	}
	if page.Open == nil || page.Open.FixID != "p1" {
		t.Errorf("open %+v, want p1", page.Open)
	}
	if _, err := ReadFixPage(s, "not_a_type_here", now); err == nil {
		t.Error("an unknown type read as a page")
	}
}

// A note is trimmed; an empty one or one for an unknown type is refused.
func TestAddNote(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{corr("s1", fixType, evals.KindError, now)}); err != nil {
		t.Fatal(err)
	}
	n, err := AddNote(s, fixType, "  a hook, not a skill  ", now)
	if err != nil || n.Text != "a hook, not a skill" || n.NoteID == "" || n.By != "owner" {
		t.Fatalf("note %+v, err %v", n, err)
	}
	if _, err := AddNote(s, fixType, "   ", now); err == nil {
		t.Error("an empty note was kept")
	}
	if _, err := AddNote(s, "not_a_type_here", "x", now); err == nil {
		t.Error("a note for an unknown type was kept")
	}
	notes, _, _ := s.Notes()
	if len(notes) != 1 {
		t.Errorf("%d notes on file, want 1", len(notes))
	}
}

// Status changes follow proposed → approved → applied (or dropped from either), repeat the whole proposal, and
// refuse anything else: a skipped step, a closed fix, an unknown id, applied without evidence, or applied at a
// time in the future or before the approval.
func TestSetFixStatus(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	commit := "abc1234"
	setup := func(t *testing.T) evals.Store {
		s := patternStore(t)
		if err := s.AppendFix(proposal("p1", now.Add(-2*time.Hour))); err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Run("the path through", func(t *testing.T) {
		s := setup(t)
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now.Add(-30 * time.Minute), What: "added the rule"}, nil, now); err != nil {
			t.Fatal(err)
		}
		all, _, _ := s.Fixes()
		last := evals.LatestFixes(all)["p1"]
		if last.Status != evals.StatusApplied || last.Text != "say what was given" || last.Why != "spans projects" || len(last.Cases) != 1 || last.By != "owner" {
			t.Errorf("applied line lost the proposal: %+v", last)
		}
	})
	t.Run("a commit as evidence", func(t *testing.T) {
		s := setup(t)
		_ = SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now.Add(-time.Hour))
		if err := SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now}, &commit, now); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("refused", func(t *testing.T) {
		s := setup(t)
		for name, err := range map[string]error{
			"proposed to applied": SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now, What: "x"}, nil, now),
			"unknown id":          SetFixStatus(s, "nope", evals.StatusApproved, nil, nil, now),
			"verified":            SetFixStatus(s, "p1", evals.StatusVerified, nil, nil, now),
		} {
			if err == nil {
				t.Errorf("%s was accepted", name)
			}
		}
		_ = SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now.Add(-time.Hour))
		for name, err := range map[string]error{
			"applied without evidence": SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now}, nil, now),
			"applied with no time":     SetFixStatus(s, "p1", evals.StatusApplied, nil, nil, now),
			"applied in the future":    SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now.Add(time.Minute), What: "x"}, nil, now),
			"applied before approval":  SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now.Add(-90 * time.Minute), What: "x"}, nil, now),
		} {
			if err == nil {
				t.Errorf("%s was accepted", name)
			}
		}
		if err := SetFixStatus(s, "p1", evals.StatusDropped, nil, nil, now); err != nil {
			t.Fatalf("dropping an approved fix: %v", err)
		}
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err == nil || !strings.Contains(err.Error(), "not open") {
			t.Errorf("a dropped fix was approved: %v", err)
		}
	})
	t.Run("a superseded fix is closed", func(t *testing.T) {
		s := setup(t)
		p2 := proposal("p2", now.Add(-time.Hour))
		p2.Supersedes = "p1"
		if err := s.AppendFix(p2); err != nil {
			t.Fatal(err)
		}
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err == nil {
			t.Error("a superseded draft was approved")
		}
	})
}

// The FIX column counts from when a fix took effect, not from when its applied line was written.
func TestPatterns_CountsFromAppliedAt(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{
		corr("s1", fixType, evals.KindError, now.Add(-5*time.Hour)),
		corr("s2", fixType, evals.KindError, now.Add(-2*time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	f := proposal("p1", now.Add(-time.Hour)) // the line is written an hour ago ...
	f.Status = evals.StatusApplied
	f.Applied = &evals.Applied{At: now.Add(-6 * time.Hour), What: "x"} // ... but the change took effect six hours ago
	if err := s.AppendFix(f); err != nil {
		t.Fatal(err)
	}
	r, err := Patterns(s, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := patternByID(r, fixType)
	if len(p.Fixes) != 1 || p.Fixes[0].Since != 2 || !p.Fixes[0].At.Equal(now.Add(-6*time.Hour)) {
		t.Errorf("fixes %+v; want one counted from six hours ago, 2 since", p.Fixes)
	}
}

// A complete line in fixes.jsonl that cannot be read and names the fix (or its type) may be a later decision on it,
// so a status change is refused; a torn line (an unfinished write, never a decision) does not block.
func TestSetFixStatus_UnreadableHistory(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	path := func(s evals.Store) string { return s.Dir + "/fixes.jsonl" }
	t.Run("a broken line naming the fix blocks", func(t *testing.T) {
		s := patternStore(t)
		if err := s.AppendFix(proposal("p1", now.Add(-time.Hour))); err != nil {
			t.Fatal(err)
		}
		appendRaw(t, path(s), `{"schema":"fix/v1","fix_id":"p1","status":"dropped"}`) // valid JSON, not a valid fix
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err == nil || !strings.Contains(err.Error(), "cannot be read") {
			t.Errorf("approved over an unreadable line about it: %v", err)
		}
	})
	t.Run("a broken line about another type does not", func(t *testing.T) {
		s := patternStore(t)
		_ = s.AppendFix(proposal("p1", now.Add(-time.Hour)))
		appendRaw(t, path(s), `{"schema":"fix/v1","fix_id":"q9","failure_type":"another_type","status":"x"}`)
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err != nil {
			t.Errorf("blocked by another type's line: %v", err)
		}
	})
	t.Run("a torn line that names the fix blocks, with its line number", func(t *testing.T) {
		s := patternStore(t)
		_ = s.AppendFix(proposal("p1", now.Add(-time.Hour)))
		appendRaw(t, path(s), `{"schema":"fix/v1","fix_id":"p1","stat`)
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err == nil || !strings.Contains(err.Error(), "line 2") {
			t.Errorf("a torn line about the fix did not block with its line: %v", err)
		}
	})
	t.Run("a torn line cut before any id does not", func(t *testing.T) {
		s := patternStore(t)
		_ = s.AppendFix(proposal("p1", now.Add(-time.Hour)))
		appendRaw(t, path(s), `{"schema":"fix/v1","fi`)
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err != nil {
			t.Errorf("blocked by a torn line that names nothing: %v", err)
		}
	})
	t.Run("an escaped id is still the fix", func(t *testing.T) {
		s := patternStore(t)
		_ = s.AppendFix(proposal("p1", now.Add(-time.Hour)))
		appendRaw(t, path(s), `{"schema":"fix/v1","fix_id":"\u0070\u0031","status":"dropped"}`)
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err == nil {
			t.Error("approved over an unreadable line naming the fix with escapes")
		}
	})
	t.Run("a line over the size limit naming the fix blocks", func(t *testing.T) {
		s := patternStore(t)
		_ = s.AppendFix(proposal("p1", now.Add(-time.Hour)))
		long := proposal("p1", now)
		long.Status, long.Text = evals.StatusDropped, strings.Repeat("x", 1<<20)
		line, _ := json.Marshal(long)
		appendRaw(t, path(s), string(line))
		if err := SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now); err == nil {
			t.Error("approved over an over-long line about the fix")
		}
	})
}

// A blank commit is no evidence; a superseding fix of another type does not close this one; the page counts
// unreadable lines and leaves corrections with no project out of the project count.
func TestFixes_ReviewRound1(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	_ = s.AppendFix(proposal("p1", now.Add(-2*time.Hour)))
	_ = SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now.Add(-time.Hour))
	blank := "   "
	if err := SetFixStatus(s, "p1", evals.StatusApplied, &evals.Applied{At: now}, &blank, now); err == nil {
		t.Error("a blank commit was accepted as evidence")
	}
	other := proposal("o1", now)
	other.FailureType, other.Supersedes = "another_type", "p1"
	if _, ok := OpenFix([]evals.Fix{proposal("p1", now), other}, fixType); !ok {
		t.Error("another type's fix closed this one")
	}
	c1 := corr("s1", fixType, evals.KindError, now.Add(-time.Hour))
	c2 := corr("s2", fixType, evals.KindError, now.Add(-time.Hour))
	c2.Project = ""
	if _, err := s.AppendCorrections([]evals.Correction{c1, c2}); err != nil {
		t.Fatal(err)
	}
	appendRaw(t, s.Dir+"/notes.jsonl", `{"schema":"note/v1","broken"}`)
	page, err := ReadFixPage(s, fixType, now)
	if err != nil {
		t.Fatal(err)
	}
	if page.Projects != 1 || page.Unreadable != 1 {
		t.Errorf("projects %d unreadable %d; want 1 and 1", page.Projects, page.Unreadable)
	}
}

// A type in aimux's list is a type even before any correction carries it; the page counts unreadable lines of
// corrections, fixes and notes together; a write that fails is reported as the failure, not as a change meanwhile.
func TestFixes_KnownTypeUnreadableAndWriteError(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if err := s.AddFailureType(evals.FailureType{ID: "listed_type", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFixPage(s, "listed_type", now); err != nil {
		t.Errorf("a listed type with no corrections: %v", err)
	}
	appendRaw(t, s.Dir+"/notes.jsonl", `{"schema":"note/v1","broken"}`)
	appendRaw(t, s.Dir+"/fixes.jsonl", `{"schema":"fix/v1","broken"}`)
	appendRaw(t, s.Dir+"/corrections.jsonl", `{"schema":"correction/v1","broken"}`)
	page, err := ReadFixPage(s, "listed_type", now)
	if err != nil || page.Unreadable != 3 {
		t.Errorf("unreadable %d, err %v; want 3", page.Unreadable, err)
	}
	w := patternStore(t)
	if err := w.AppendFix(proposal("p1", now.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(w.Dir+"/fixes.jsonl", 0o400); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(w.Dir+"/fixes.jsonl", 0o600) }()
	err = SetFixStatus(w, "p1", evals.StatusApproved, nil, nil, now)
	if err == nil || errors.Is(err, ErrFixNotOpen) {
		t.Errorf("a failed write: %v, want the write's own error", err)
	}
}

func TestProjectCount(t *testing.T) {
	for n, want := range map[int]string{0: "0 projects", 1: "1 project", 2: "2 projects"} {
		if got := ProjectCount(n); got != want {
			t.Errorf("ProjectCount(%d) = %q, want %q", n, got, want)
		}
	}
}

// The fix page's past fixes say whether each has settled, as the FIX column does.
func TestReadFixPage_Settled(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{corr("s1", fixType, evals.KindError, now.Add(-30*24*time.Hour))}); err != nil {
		t.Fatal(err)
	}
	for id, ago := range map[string]time.Duration{"new": 2 * time.Hour, "old": 7 * 24 * time.Hour} { // exactly a week: settled
		f := proposal(id, now.Add(-ago))
		f.Status, f.Applied = evals.StatusApplied, &evals.Applied{At: now.Add(-ago), What: "x"}
		if err := s.AppendFix(f); err != nil {
			t.Fatal(err)
		}
	}
	page, err := ReadFixPage(s, fixType, now)
	if err != nil || len(page.Past) != 2 || page.Past[0].Settled || !page.Past[1].Settled {
		t.Errorf("past %+v, err %v; want the newer unsettled and the older settled", page.Past, err)
	}
}
