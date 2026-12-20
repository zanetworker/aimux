package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
)

// approvedTask is a task whose fix is approved at head-1.
func approvedTask(t *testing.T, s *Store) task.Task {
	t.Helper()
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, r, err := s.ClaimNext(ctx, reviewNext())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndReview(ctx, r.ID, r.Generation, "head-1", nil); err != nil {
		t.Fatal(err)
	}
	return tk
}

// An acceptance is begun once per reviewed commit (a second begin resumes it), records its pull request, and ends
// with the merge commit, which completes the task.
func TestAcceptance(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := approvedTask(t, s)
	if _, ok, err := s.Acceptance(ctx, tk.ID); err != nil || ok {
		t.Fatalf("before any accept: %v, %v", ok, err)
	}
	a, err := s.BeginAccept(ctx, tk.ID, "head-1")
	if err != nil || a.Head != "head-1" || a.PR != 0 {
		t.Fatalf("begin: %+v, %v", a, err)
	}
	if err := s.SetAcceptPR(ctx, tk.ID, "head-1", 451); err != nil {
		t.Fatal(err)
	}
	// Run again (Ctrl+C, a crash): the same acceptance, its pull request kept.
	if a, err := s.BeginAccept(ctx, tk.ID, "head-1"); err != nil || a.PR != 451 {
		t.Errorf("resume: %+v, %v", a, err)
	}
	if got := statusOf(t, s, tk.ID); got != task.StatusApproved {
		t.Errorf("while merging the task is %s, want still approved", got)
	}
	if err := s.FinishAccept(ctx, tk.ID, "head-1", "merge-1"); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, s, tk.ID); got != task.StatusCompleted {
		t.Errorf("after the merge the task is %s, want completed", got)
	}
	if a, ok, _ := s.Acceptance(ctx, tk.ID); !ok || a.Merge != "merge-1" || a.PR != 451 {
		t.Errorf("the acceptance after the merge: %+v", a)
	}
	// Finishing again (a rerun after the merge was recorded) changes nothing and is no error.
	if err := s.FinishAccept(ctx, tk.ID, "head-1", "merge-1"); err != nil {
		t.Errorf("finishing twice: %v", err)
	}
}

// Only an approved task is accepted; a new approval of another commit starts a new acceptance in place of an
// unfinished one.
func TestBeginAccept_Refusals(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := approvedTask(t, s) // first: it claims the next waiting task
	waiting, _ := s.Add(ctx, bug(1))
	if _, err := s.BeginAccept(ctx, waiting.ID, "x"); !errors.Is(err, ErrStale) {
		t.Errorf("a task not approved: %v, want ErrStale", err)
	}
	if _, err := s.BeginAccept(ctx, "t-nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	if _, err := s.BeginAccept(ctx, tk.ID, "head-1"); err != nil {
		t.Fatal(err)
	}
	_ = s.SetAcceptPR(ctx, tk.ID, "head-1", 9)
	// A commit no review approved is never accepted: the store checks the latest review itself, not the caller.
	if _, err := s.BeginAccept(ctx, tk.ID, "head-2"); !errors.Is(err, ErrStale) {
		t.Errorf("an acceptance of a commit no review approved: %v, want ErrStale", err)
	}
	if err := s.FinishAccept(ctx, tk.ID, "head-1", ""); err == nil {
		t.Error("finished with no merge commit")
	}
}

// Every acceptance write names the reviewed commit it is for, and is refused once the task has moved on (revised,
// retried, dropped) or another commit is being accepted: a late write never completes a task that changed meanwhile.
func TestAcceptance_WritesAreBoundToTheApprovedCommit(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := approvedTask(t, s)
	if _, err := s.BeginAccept(ctx, tk.ID, "head-1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAcceptPR(ctx, tk.ID, "head-other", 7); !errors.Is(err, ErrStale) {
		t.Errorf("a pull request recorded for another commit: %v, want ErrStale", err)
	}
	if err := s.Revise(ctx, tk.ID, "change something"); err != nil { // the owner sends it back meanwhile
		t.Fatal(err)
	}
	if err := s.SetAcceptPR(ctx, tk.ID, "head-1", 7); !errors.Is(err, ErrStale) {
		t.Errorf("a pull request recorded on a task no longer approved: %v, want ErrStale", err)
	}
	if err := s.FinishAccept(ctx, tk.ID, "head-1", "merge-1"); !errors.Is(err, ErrStale) {
		t.Errorf("a merge recorded on a task no longer approved: %v, want ErrStale", err)
	}
	if got := statusOf(t, s, tk.ID); got != task.StatusPending {
		t.Errorf("the revised task is %s, want still waiting for its fix", got)
	}
}

// An approval from a review recorded before reviews ignored git replace refs is not accepted: that review may have
// read other objects than its commit id names. Reviews ending now say they ignored them.
func TestAcceptance_NeedsAReviewThatIgnoredReplaceRefs(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := approvedTask(t, s)
	rs, err := s.Reviews(ctx, tk.ID)
	if err != nil || len(rs) != 1 || !rs[0].ReplaceFree {
		t.Fatalf("a review ending now: %+v, %v; want ReplaceFree", rs, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE review SET replace_free = 0 WHERE task = ?`, tk.ID); err != nil { // as migration 11 leaves older rows
		t.Fatal(err)
	}
	if _, err := s.BeginAccept(ctx, tk.ID, "head-1"); !errors.Is(err, ErrStale) || !strings.Contains(err.Error(), "review") {
		t.Errorf("an approval from an older review: %v, want ErrStale", err)
	}
}
