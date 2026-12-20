package evals

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func review(key, verdict string, at time.Time) Review {
	return Review{Schema: ReviewSchema, CaseKey: key, Verdict: verdict, At: at, By: "owner"}
}

// A keep needs no type; an unknown verdict, a key that is not one, and a retype that changes nothing are refused.
func TestReview_Validate(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	key := CaseKey("s1", "1", 0) // a real key, built here so no literal looks like a secret
	if err := review(key, VerdictKeep, at).Validate(); err != nil {
		t.Errorf("a keep: %v", err)
	}
	retype := review(key, VerdictRetype, at)
	retype.FailureType = ptr("verify_before_concluding")
	if err := retype.Validate(); err != nil {
		t.Errorf("a retype with a type: %v", err)
	}
	for name, r := range map[string]Review{
		"unknown verdict":   review(key, "maybe", at),
		"bad key":           review("not-a-key", VerdictKeep, at),
		"retype of nothing": review(key, VerdictRetype, at),
		"no time":           review(key, VerdictKeep, time.Time{}),
		"bad kind":          {Schema: ReviewSchema, CaseKey: key, Verdict: VerdictKeep, Kind: ptr("opinion"), At: at},
		"other schema":      {Schema: "review/v9", CaseKey: key, Verdict: VerdictKeep, At: at},
		"bad type":          {Schema: ReviewSchema, CaseKey: key, Verdict: VerdictRetype, FailureType: ptr("Not A Type"), At: at},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The latest decision on a case wins; verdict and type are independent, so a retype after a keep stays kept with
// the new type, and a keep after a retype keeps the type.
func TestLatestReviews(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	retype := review("aaaaaaaaaaaa", VerdictRetype, t0.Add(3*time.Minute))
	retype.FailureType = ptr("scope_to_what_was_given")
	got := LatestReviews([]Review{
		review("aaaaaaaaaaaa", VerdictKeep, t0),
		review("aaaaaaaaaaaa", VerdictDrop, t0.Add(time.Minute)),
		review("aaaaaaaaaaaa", VerdictKeep, t0.Add(2*time.Minute)),
		retype,
		review("aaaaaaaaaaaa", VerdictKeep, t0.Add(4*time.Minute)),
		review("bbbbbbbbbbbb", VerdictDrop, t0),
	})
	a := got["aaaaaaaaaaaa"]
	if a.Verdict != VerdictKeep || a.FailureType == nil || *a.FailureType != "scope_to_what_was_given" {
		t.Errorf("a: %+v; want keep, type kept from the retype", a)
	}
	// A kind set by an earlier retype survives a later keep.
	pref := review("dddddddddddd", VerdictRetype, t0)
	pref.Kind = ptr(KindPreference)
	if k := LatestReviews([]Review{pref, review("dddddddddddd", VerdictKeep, t0.Add(time.Minute))})["dddddddddddd"]; k.Kind == nil || *k.Kind != KindPreference || k.Verdict != VerdictKeep {
		t.Errorf("kind after a keep: %+v", k)
	}
	if got["bbbbbbbbbbbb"].Verdict != VerdictDrop || len(got) != 2 {
		t.Errorf("b: %+v, %d cases", got["bbbbbbbbbbbb"], len(got))
	}
	// Two decisions at the same moment: the later line wins.
	same := LatestReviews([]Review{review("cccccccccccc", VerdictKeep, t0), review("cccccccccccc", VerdictDrop, t0)})
	if same["cccccccccccc"].Verdict != VerdictDrop {
		t.Errorf("a tie: %+v; want the later line", same["cccccccccccc"])
	}
}

// Reviews append to reviews.jsonl (0600) and read back in order; a torn line is a problem, not an error.
func TestStore_AppendReview(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if err := s.AppendReview(review("aaaaaaaaaaaa", VerdictKeep, at)); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendReview(review("bbbbbbbbbbbb", VerdictDrop, at)); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendReview(review("bad", VerdictKeep, at)); err == nil {
		t.Error("an invalid review was written")
	}
	st, err := os.Stat(filepath.Join(s.Dir, "reviews.jsonl"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v, %v", st, err)
	}
	f, _ := os.OpenFile(filepath.Join(s.Dir, "reviews.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the test's own file
	_, _ = f.WriteString(`{"schema":"review/v1","torn`)
	_ = f.Close()
	if err := s.AppendReview(review("cccccccccccc", VerdictKeep, at)); err != nil {
		t.Fatal(err)
	}
	got, problems, err := s.Reviews()
	if err != nil || len(got) != 3 || got[0].CaseKey != "aaaaaaaaaaaa" || got[2].CaseKey != "cccccccccccc" || len(problems) != 1 {
		t.Fatalf("got %+v, problems %q, err %v", got, problems, err)
	}
	if !strings.Contains(problems[0], "line 3") {
		t.Errorf("problem %q; want it on line 3", problems[0])
	}
	if got, _, err := (Store{Dir: t.TempDir()}).Reviews(); err != nil || len(got) != 0 {
		t.Errorf("no file: %v, %v", got, err)
	}
}

// AppendReviewIf checks and appends under the reviews file's lock: a false check writes nothing.
func TestStore_AppendReviewIf(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	key := CaseKey("s1", "1", 0)
	if err := s.AppendReview(review(key, VerdictKeep, at)); err != nil {
		t.Fatal(err)
	}
	wrote, err := s.AppendReviewIf(review(key, VerdictDrop, at.Add(time.Minute)), func(latest map[string]Review) bool {
		return latest[key].Verdict == "" // not the case: it is kept
	})
	if err != nil || wrote {
		t.Fatalf("a false check wrote: %v %v", wrote, err)
	}
	wrote, err = s.AppendReviewIf(review(key, VerdictDrop, at.Add(time.Minute)), func(latest map[string]Review) bool { return latest[key].Verdict == VerdictKeep })
	if got, _, _ := s.Reviews(); err != nil || !wrote || len(got) != 2 {
		t.Errorf("a true check: %v %v, %d lines", wrote, err, len(got))
	}
}

// A skip file holding null, or not JSON, never crashes a run: null is none, a broken one is an error.
func TestStore_SortSkippedBadFile(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(s.Dir, "sort-skipped.json"), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SortSkipped(); err != nil || len(got) != 0 {
		t.Errorf("null: %v %v", got, err)
	}
	if err := s.MarkSortSkipped([]string{"k"}, "sort/1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "sort-skipped.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SortSkipped(); err == nil {
		t.Error("a broken skip file read as none")
	}
	if err := s.MarkSortSkipped([]string{"k2"}, "sort/1"); err == nil {
		t.Error("a broken skip file was overwritten")
	}
}

// A torn last line (a crash mid-write) gets its line break before AppendReviewIf writes, so both lines read back.
func TestStore_AppendReviewIfAfterATornLine(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	key := CaseKey("s1", "1", 0)
	if err := s.AppendReview(review(key, VerdictKeep, at)); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(filepath.Join(s.Dir, "reviews.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the test's own file
	_, _ = f.WriteString(`{"schema":"review/v1","torn`)
	_ = f.Close()
	if wrote, err := s.AppendReviewIf(review(key, VerdictDrop, at.Add(time.Minute)), func(map[string]Review) bool { return true }); err != nil || !wrote {
		t.Fatal(wrote, err)
	}
	got, problems, _ := s.Reviews()
	if len(got) != 2 || len(problems) != 1 || got[1].Verdict != VerdictDrop {
		t.Errorf("got %+v, problems %q; want the new line whole after the torn one", got, problems)
	}
}
