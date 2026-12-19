package store

import (
	"context"
	"errors"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
)

// History is every attempt of a task in the order they ran, each with its step, model, session, the commit a fix
// left and how it ended: what the task screen's rounds are built from.
func TestHistory(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	rn := reviewNext()
	rn.Session = "review-session"
	_, r, _ := s.ClaimNext(ctx, rn)
	if _, err := s.EndReview(ctx, r.ID, r.Generation, "head-1", []Finding{{Severity: "P1", File: "a.go", Line: 1, Summary: "x"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.History(ctx, tk.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("History = %+v, %v", got, err)
	}
	fix, review := got[0], got[1]
	if fix.Step != StepFix || fix.Head != "head-1" || fix.Model != "vertex:claude-opus-5-5" || fix.Session != "s" ||
		fix.EndReason != EndBranchReady || fix.Generation != 1 {
		t.Errorf("fix = %+v", fix)
	}
	if review.Step != StepReview || review.Model != "codex:gpt-6.3-astra" || review.Session != "review-session" ||
		review.EndReason != EndReviewed || review.Generation != 2 || review.Started.IsZero() {
		t.Errorf("review = %+v", review)
	}
	if none, err := s.History(ctx, "t-none"); err != nil || len(none) != 0 {
		t.Errorf("unknown task: %+v, %v", none, err)
	}
}

// An approved task whose branch changed since its review goes back for another review; nothing else does.
func TestReviewAgain(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	if err := s.ReviewAgain(ctx, tk.ID); !errors.Is(err, ErrStale) {
		t.Errorf("a task waiting for review: %v, want ErrStale", err)
	}
	_, r, _ := s.ClaimNext(ctx, reviewNext())
	if _, err := s.EndReview(ctx, r.ID, r.Generation, "head-1", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ReviewAgain(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusInProgress}); len(got) != 1 {
		t.Errorf("after ReviewAgain: %+v, want it waiting for a review", got)
	}
	if err := s.ReviewAgain(ctx, "t-none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: %v", err)
	}
}

// Drop ends a task the owner gives up on: dropped, never claimed again. A task a session is working on is refused,
// and so is one already finished.
func TestDrop(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	if err := s.Drop(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusDead}); len(got) != 1 {
		t.Errorf("dropped = %+v", got)
	}
	if _, _, err := s.ClaimNext(ctx, next); !errors.Is(err, ErrNotFound) {
		t.Errorf("a dropped task was claimed: %v", err)
	}
	if err := s.Drop(ctx, tk.ID); !errors.Is(err, ErrStale) {
		t.Errorf("dropped twice: %v, want ErrStale", err)
	}
	running, _ := s.Add(ctx, bug(2))
	if _, _, err := s.ClaimNext(ctx, next); err != nil {
		t.Fatal(err)
	}
	if err := s.Drop(ctx, running.ID); !errors.Is(err, ErrStale) {
		t.Errorf("a running task: %v, want ErrStale", err)
	}
	if err := s.Drop(ctx, "t-none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: %v", err)
	}
}
