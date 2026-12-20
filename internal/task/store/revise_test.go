package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
)

// Revise sends an approved task back for a fix with the owner's words; the words stay the owner's (not a review
// round) and are what the next fix must answer, until a fix has answered them.
func TestRevise(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, r, err := s.ClaimNext(ctx, reviewNext())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndReview(ctx, r.ID, r.Generation, "head-1", nil); err != nil { // approved
		t.Fatal(err)
	}
	if err := s.Revise(ctx, tk.ID, "  "); err == nil {
		t.Error("an empty instruction was taken")
	}
	if err := s.Revise(ctx, tk.ID, "keep the old flag name"); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, s, tk.ID); got != task.StatusPending {
		t.Errorf("after revise the task is %s, want waiting for a fix", got)
	}
	reviews, _ := s.Reviews(ctx, tk.ID)
	if len(reviews) != 1 {
		t.Errorf("revise added a review round: %d reviews", len(reviews))
	}
	if notes, err := s.OwnerNotes(ctx, tk.ID); err != nil || !slices.Equal(notes, []string{"keep the old flag name"}) {
		t.Errorf("notes = %v, %v", notes, err)
	}
	// A second word before the fix runs is kept with the first.
	if err := s.Revise(ctx, tk.ID, "and update the docs"); err != nil {
		t.Fatal(err)
	}
	if notes, _ := s.OwnerNotes(ctx, tk.ID); len(notes) != 2 {
		t.Errorf("two instructions: %v", notes)
	}
	// The fix that answers them ends: they are answered.
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndFix(ctx, a.ID, a.Generation, "head-2"); err != nil {
		t.Fatal(err)
	}
	if notes, _ := s.OwnerNotes(ctx, tk.ID); len(notes) != 0 {
		t.Errorf("notes after the fix that answered them: %v", notes)
	}
	// A task a session is running, or an unknown one, is not revised.
	if err := s.Revise(ctx, "t-nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: %v", err)
	}
	if _, _, err := s.ClaimNext(ctx, reviewNext()); err != nil {
		t.Fatal(err)
	}
	if err := s.Revise(ctx, tk.ID, "x"); !errors.Is(err, ErrStale) {
		t.Errorf("a running task: %v, want ErrStale", err)
	}
}

func statusOf(t *testing.T, s *Store, id string) task.Status {
	t.Helper()
	all, err := s.List(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range all {
		if x.ID == id {
			return x.Status
		}
	}
	t.Fatalf("no task %s", id)
	return ""
}

// A task whose review was itself blocked (its branch lost the fix it should read, say) is not revised: a fix sent
// back would work without that fix. The branch is put right first.
func TestRevise_ABlockedReviewIsNotRevised(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, r, err := s.ClaimNext(ctx, reviewNext())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndAttemptWith(ctx, r.ID, r.Generation, EndBlocked, "the branch no longer holds the ready fix"); err != nil {
		t.Fatal(err)
	}
	if err := s.Revise(ctx, tk.ID, "x"); !errors.Is(err, ErrStale) {
		t.Errorf("revise of a blocked review: %v, want ErrStale", err)
	}
	if got := statusOf(t, s, tk.ID); got != task.StatusBlocked {
		t.Errorf("the task is %s, want still blocked", got)
	}
}

// A store that cannot be read is an error, not "no such task".
func TestRevise_AStoreErrorIsAnError(t *testing.T) {
	s, _ := openTemp(t)
	tk := readyBranch(t, s)
	_ = s.Close()
	if err := s.Revise(context.Background(), tk.ID, "x"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("revise on a closed store: %v", err)
	}
}

// The review after a fix reads the owner's words that fix answered: those written between the fix before it and
// it, none before the first revise, and none again once a later fix is reviewed.
func TestAnsweredNotes(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	if notes, err := s.AnsweredNotes(ctx, tk.ID); err != nil || len(notes) != 0 {
		t.Errorf("before any revise: %v, %v", notes, err)
	}
	_, r, err := s.ClaimNext(ctx, reviewNext())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndReview(ctx, r.ID, r.Generation, "head-1", nil); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"keep the old flag name", "and update the docs"} {
		if err := s.Revise(ctx, tk.ID, n); err != nil {
			t.Fatal(err)
		}
	}
	if notes, _ := s.AnsweredNotes(ctx, tk.ID); len(notes) != 0 {
		t.Errorf("words no fix answered yet: %v", notes)
	}
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndFix(ctx, a.ID, a.Generation, "head-2"); err != nil {
		t.Fatal(err)
	}
	if notes, err := s.AnsweredNotes(ctx, tk.ID); err != nil || !slices.Equal(notes, []string{"keep the old flag name", "and update the docs"}) {
		t.Errorf("after the fix that answered them: %v, %v", notes, err)
	}
	// Its review asks for changes; the next fix answers the review, not the words again.
	_, r, err = s.ClaimNext(ctx, reviewNext())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndReview(ctx, r.ID, r.Generation, "head-2", []Finding{{Severity: "P1", File: "a.go", Line: 1, Summary: "x"}}); err != nil {
		t.Fatal(err)
	}
	_, a, err = s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndFix(ctx, a.ID, a.Generation, "head-3"); err != nil {
		t.Fatal(err)
	}
	if notes, _ := s.AnsweredNotes(ctx, tk.ID); len(notes) != 0 {
		t.Errorf("a later fix that answered no words: %v", notes)
	}
}
