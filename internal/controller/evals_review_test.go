package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

func reviewFixture(t *testing.T, now time.Time) (evals.Store, []evals.Correction) {
	t.Helper()
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	mk := func(session, ft string, kind string, ago time.Duration) evals.Correction {
		turn := "2"
		c := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
			Harness: "claude-code", Project: "aimux", CapturedAt: now.Add(-ago), Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
			Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "no"}, Kind: kind}
		if ft != "" {
			c.FailureType = &ft
		}
		return c
	}
	cs := []evals.Correction{
		mk("s1", "verify_before_concluding", evals.KindError, 3*time.Hour),
		mk("s2", "verify_before_concluding", evals.KindError, time.Hour),
		mk("s3", "", evals.KindError, 2*time.Hour),
		mk("s4", "scope_to_what_was_given", evals.KindError, 4*time.Hour),
	}
	if _, err := store.AppendCorrections(cs); err != nil {
		t.Fatal(err)
	}
	return store, cs
}

// A drop then a keep leaves the case kept: it leaves the queue and its state says keep.
func TestControllerReview_DropThenKeep(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	key := cs[0].CaseKey
	if err := Review(store, key, evals.VerdictDrop, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := Review(store, key, evals.VerdictKeep, nil, nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	reviews, _, _ := store.Reviews()
	verdict, _, _ := ReviewState(cs[0], evals.LatestReviews(reviews))
	if verdict != evals.VerdictKeep {
		t.Errorf("verdict %q; want keep", verdict)
	}
	q, err := ReviewQueue(store, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range q.Items {
		if c.CaseKey == key {
			t.Errorf("a reviewed case is still in the queue")
		}
	}
}

// A retype changes the type and the kind the frontends see; the verdict is left as it was.
func TestReviewState_Retype(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	ft, pref := "match_audience_and_depth", evals.KindPreference
	if err := Review(store, cs[2].CaseKey, evals.VerdictRetype, &ft, &pref, now); err != nil {
		t.Fatal(err)
	}
	reviews, _, _ := store.Reviews()
	verdict, gotType, kind := ReviewState(cs[2], evals.LatestReviews(reviews))
	if verdict != "" || gotType == nil || *gotType != ft || kind != evals.KindPreference {
		t.Errorf("state %q %v %q; want still new, retyped, preference", verdict, gotType, kind)
	}
	// Unreviewed: the correction's own type and kind.
	if v, ty, k := ReviewState(cs[0], nil); v != "" || *ty != "verify_before_concluding" || k != evals.KindError {
		t.Errorf("unreviewed: %q %v %q", v, ty, k)
	}
	if err := Review(store, cs[1].CaseKey, "maybe", nil, nil, now); err == nil {
		t.Error("an unknown verdict was recorded")
	}
}

// The queue is every correction with no verdict yet in the window, grouped by type (untyped last), oldest first in
// each, so reviewing walks one pattern at a time.
func TestReviewQueue_Order(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	q, err := ReviewQueue(store, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range q.Items {
		got = append(got, c.SessionID)
	}
	want := []string{"s4", "s1", "s2", "s3"} // scope… < verify… alphabetically; oldest first within; untyped last
	if len(got) != len(want) {
		t.Fatalf("queue %v; want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("queue %v; want %v", got, want)
		}
	}
	if q, _ := ReviewQueue(store, 150*time.Minute, now); len(q.Items) != 2 {
		t.Errorf("window: %d; want the two within 150 minutes", len(q.Items))
	}
	_ = cs
}

// Keeping a correction whose type the detector proposed (new:<name>) adds that type to aimux's list; keeping one
// with a known type adds nothing.
func TestReview_KeepAddsProposedType(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	proposed := cs[3]
	ft := "new:claims_unseen_output"
	proposed.FailureType = &ft
	proposed.CaseKey = evals.CaseKey("s5", "2", 0)
	proposed.SessionID = "s5"
	if _, err := store.AppendCorrections([]evals.Correction{proposed}); err != nil {
		t.Fatal(err)
	}
	if err := Review(store, proposed.CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := Review(store, cs[0].CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	types, err := store.FailureTypes()
	if err != nil || len(types.Types) != 1 || !types.Has("claims_unseen_output") {
		t.Errorf("types %+v, %v; want only the proposed one added", types, err)
	}
}

// The queue shows each correction as the owner's reviews leave it: a retype of a still-new correction moves it to
// its new type, and preferences are grouped together (after the typed ones, before the untyped).
func TestReviewQueue_ShowsReviewedTypeAndGroupsPreferences(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	ft, pref := "a_first_type", evals.KindPreference
	if err := Review(store, cs[2].CaseKey, evals.VerdictRetype, &ft, nil, now); err != nil { // s3, untyped → a_first_type
		t.Fatal(err)
	}
	if err := Review(store, cs[1].CaseKey, evals.VerdictRetype, nil, &pref, now); err != nil { // s2 becomes a preference
		t.Fatal(err)
	}
	q, err := ReviewQueue(store, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range q.Items {
		label := "-"
		if c.FailureType != nil {
			label = *c.FailureType
		}
		got = append(got, c.SessionID+":"+label+":"+c.Kind)
	}
	want := []string{"s3:a_first_type:error", "s4:scope_to_what_was_given:error", "s1:verify_before_concluding:error",
		"s2:verify_before_concluding:preference"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("queue\n got %v\nwant %v", got, want)
	}
}

// Promotion happens before the decision is recorded, so a failed promotion records nothing and can be retried;
// retyping a kept correction to new:<name> promotes it; a preference's proposed type is not promoted.
func TestReview_PromotionEdges(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	// A type file that cannot be written: promotion fails, and no review is recorded.
	proposed := cs[3]
	ft := "new:claims_unseen_output"
	proposed.FailureType, proposed.CaseKey, proposed.SessionID = &ft, evals.CaseKey("s5", "2", 0), "s5"
	if _, err := store.AppendCorrections([]evals.Correction{proposed}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(store.Dir, "failure-types.json"), 0o700); err != nil { // a folder where the file goes
		t.Fatal(err)
	}
	if err := Review(store, proposed.CaseKey, evals.VerdictKeep, nil, nil, now); err == nil {
		t.Fatal("a failed promotion was not reported")
	}
	if r, _, _ := store.Reviews(); len(r) != 0 {
		t.Fatalf("a keep was recorded though its type was not added: %+v", r)
	}
	_ = os.Remove(filepath.Join(store.Dir, "failure-types.json"))
	if err := Review(store, proposed.CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatalf("retry: %v", err)
	}
	// Retyping a kept correction to a proposed type promotes it.
	if err := Review(store, cs[0].CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	other := "new:skips_the_tests"
	if err := Review(store, cs[0].CaseKey, evals.VerdictRetype, &other, nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A preference with a proposed type is kept without promoting the type.
	pref, prefType := cs[1], "new:likes_tables"
	pref.FailureType, pref.Kind, pref.CaseKey, pref.SessionID = &prefType, evals.KindPreference, evals.CaseKey("s6", "2", 0), "s6"
	if _, err := store.AppendCorrections([]evals.Correction{pref}); err != nil {
		t.Fatal(err)
	}
	if err := Review(store, pref.CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	types, _ := store.FailureTypes()
	if !types.Has("claims_unseen_output") || !types.Has("skips_the_tests") || types.Has("likes_tables") {
		t.Errorf("types %+v", types.Types)
	}
}

// A type the owner names in review joins the list and the correction moves to it; a name that is not an id is
// refused and nothing is recorded.
func TestReviewNewType(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store, cs := reviewFixture(t, now)
	if err := ReviewNewType(store, cs[2].CaseKey, "skips_the_tests", now); err != nil {
		t.Fatal(err)
	}
	types, _ := store.FailureTypes()
	reviews, _, _ := store.Reviews()
	_, ft, _ := ReviewState(cs[2], evals.LatestReviews(reviews))
	if !types.Has("skips_the_tests") || ft == nil || *ft != "skips_the_tests" {
		t.Errorf("types %+v, type %v", types.Types, ft)
	}
	if err := ReviewNewType(store, cs[1].CaseKey, "Not An Id", now); err == nil {
		t.Error("a bad name accepted")
	}
	if r, _, _ := store.Reviews(); len(r) != 1 {
		t.Errorf("a refused name recorded something: %+v", r)
	}
}
