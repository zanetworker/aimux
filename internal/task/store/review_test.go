package store

import (
	"context"
	"errors"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
)

var next = Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "s", Model: "vertex:claude-opus-5-5", Vendor: "anthropic"}

// readyBranch adds a task and runs its fix to a ready branch, as a runner would.
func readyBranch(t *testing.T, s *Store) task.Task {
	t.Helper()
	ctx := context.Background()
	tk, err := s.Add(ctx, bug(347))
	if err != nil {
		t.Fatal(err)
	}
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndFix(ctx, a.ID, a.Generation, "head-1"); err != nil {
		t.Fatal(err)
	}
	return tk
}

func reviewNext() Next {
	n := next
	n.Step, n.Model = StepReview, "codex:gpt-6.3-astra"
	return n
}

func TestClaimNext_AReviewTakesATaskWhoseFixLeftAReadyBranch(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	if _, _, err := s.ClaimNext(ctx, reviewNext()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nothing ready: err = %v, want ErrNotFound", err)
	}
	tk := readyBranch(t, s)
	got, a, err := s.ClaimNext(ctx, reviewNext())
	if err != nil || got.ID != tk.ID || a.Step != StepReview || a.Model != "codex:gpt-6.3-astra" {
		t.Fatalf("ClaimNext(review) = %s, %+v, %v", got.ID, a, err)
	}
	if fixer, _ := s.LastReadyFix(ctx, tk.ID); fixer.Model != "vertex:claude-opus-5-5" || fixer.Vendor != "anthropic" || fixer.Head != "head-1" {
		t.Fatalf("the fix = %+v", fixer)
	}
}

func TestEndReview_NoBlockingFindingIsApproved(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, a, _ := s.ClaimNext(ctx, reviewNext())
	r, err := s.EndReview(ctx, a.ID, a.Generation, "head-1", []Finding{{Severity: "P2", File: "a.go", Line: 3, Summary: "a nit"}})
	if err != nil || r.Round != 1 || r.Verdict != VerdictApprove || r.Model != "codex:gpt-6.3-astra" {
		t.Fatalf("EndReview = %+v, %v", r, err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusApproved}); len(got) != 1 || got[0].ID != tk.ID {
		t.Fatalf("approved = %+v", got)
	}
	reviews, _ := s.Reviews(ctx, tk.ID)
	if len(reviews) != 1 || len(reviews[0].Findings) != 1 || reviews[0].Findings[0].File != "a.go" {
		t.Fatalf("reviews = %+v", reviews)
	}
}

func TestEndReview_P0OrP1SendsTheTaskBackToAFix(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, a, _ := s.ClaimNext(ctx, reviewNext())
	r, err := s.EndReview(ctx, a.ID, a.Generation, "head-1", []Finding{{Severity: "P1", File: "a.go", Line: 9, Summary: "wrong key"}})
	if err != nil || r.Verdict != VerdictChanges {
		t.Fatalf("EndReview = %+v, %v", r, err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusPending}); len(got) != 1 || got[0].ID != tk.ID {
		t.Fatalf("a P1 did not send the task back to the fix queue: %+v", got)
	}
}

// round runs one fix and one review with blocking findings.
func round(t *testing.T, s *Store, blocking int) Review {
	t.Helper()
	ctx := context.Background()
	if _, a, err := s.ClaimNext(ctx, next); err == nil {
		_ = s.EndFix(ctx, a.ID, a.Generation, "head-n")
	}
	_, a, err := s.ClaimNext(ctx, reviewNext())
	if err != nil {
		t.Fatalf("review claim: %v", err)
	}
	var f []Finding
	for range blocking {
		f = append(f, Finding{Severity: "P1", File: "a.go", Line: 1, Summary: "x"})
	}
	r, err := s.EndReview(ctx, a.ID, a.Generation, "head-1", f)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEndReview_ThreeRoundsThenTheOwner(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	// The same number of blocking findings each round: no progress, so three rounds.
	for i := range 3 {
		r := round(t, s, 2)
		if r.Round != i+1 {
			t.Fatalf("round = %d, want %d", r.Round, i+1)
		}
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusBlocked}); len(got) != 1 || got[0].ID != tk.ID {
		t.Fatalf("after three rounds without progress the task should wait for the owner: %+v", got)
	}
}

func TestEndReview_UpToFiveRoundsWhileFindingsFall(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	readyBranch(t, s)
	for _, blocking := range []int{5, 4, 3, 2} { // falling: rounds 4 and 5 are allowed
		round(t, s, blocking)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusPending}); len(got) != 1 {
		t.Fatalf("after four falling rounds the task should go back for a fix: %+v", got)
	}
	round(t, s, 1) // round 5, still blocking: the last
	if got, _ := s.List(ctx, Filter{Status: task.StatusBlocked}); len(got) != 1 {
		t.Fatalf("five rounds is the most: %+v", got)
	}
}

func TestEndReview_Refusals(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	readyBranch(t, s)
	_, a, _ := s.ClaimNext(ctx, reviewNext())
	if _, err := s.EndReview(ctx, a.ID, a.Generation, "head-1", []Finding{{Severity: "P9", Summary: "x"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a severity outside P0 to P3: err = %v", err)
	}
	if _, err := s.EndReview(ctx, a.ID, a.Generation, "head-1", []Finding{{Severity: "P1"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a finding with no summary: err = %v", err)
	}
	if _, err := s.EndReview(ctx, a.ID, a.Generation+1, "head-1", nil); !errors.Is(err, ErrStale) {
		t.Errorf("another generation: err = %v", err)
	}
	fix, _ := s.Add(ctx, bug(9))
	b, _ := s.Claim(ctx, fix.ID, StepFix, "s")
	if _, err := s.EndReview(ctx, b.ID, b.Generation, "head-1", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("a fix attempt ended as a review: err = %v", err)
	}
}

func TestEndReview_AnUnknownAttemptAndABrokenStore(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	if _, err := s.EndReview(ctx, "a-nope", 1, "head-1", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown attempt: err = %v, want ErrNotFound", err)
	}
	if _, err := s.db.Exec(`ALTER TABLE attempt RENAME TO attempt_gone`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndReview(ctx, "a-nope", 1, "head-1", nil); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("broken store: err = %v; want the store's own error", err)
	}
}

func TestEndFix_RecordsTheCommitAReviewMustSee(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	_, a, _ := s.ClaimNext(ctx, next)
	if err := s.EndFix(ctx, a.ID, a.Generation, "abc123"); err != nil {
		t.Fatal(err)
	}
	last, err := s.LastReadyFix(ctx, tk.ID)
	if err != nil || last.Head != "abc123" || last.Model != next.Model {
		t.Fatalf("LastReadyFix = %+v, %v", last, err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusInProgress}); len(got) != 1 {
		t.Fatalf("a ready fix should wait for review: %+v", got)
	}
	// A later fix that ended without a ready branch does not hide the ready one.
	b, _ := s.Claim(ctx, tk.ID, StepFix, "s2")
	_ = s.EndAttempt(ctx, b.ID, b.Generation, EndCrashed)
	if still, _ := s.LastReadyFix(ctx, tk.ID); still.Head != "abc123" {
		t.Fatalf("after a crashed fix, the last ready fix = %+v", still)
	}
	other, _ := s.Add(ctx, bug(9))
	if none, err := s.LastReadyFix(ctx, other.ID); err != nil || none.ID != "" {
		t.Fatalf("no ready fix: %+v, %v", none, err)
	}
}

func TestClaimNext_RefusesAStepItCannotTake(t *testing.T) {
	s, _ := openTemp(t)
	for _, step := range []Step{StepCheck, StepArbitrate, "nonsense"} {
		n := next
		n.Step = step
		if _, _, err := s.ClaimNext(context.Background(), n); !errors.Is(err, ErrInvalid) {
			t.Errorf("step %q: err = %v, want ErrInvalid", step, err)
		}
	}
}

func TestEndReview_RecordsTheAttemptsEndToo(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, a, _ := s.ClaimNext(ctx, reviewNext())
	if _, err := s.EndReview(ctx, a.ID, a.Generation, "head-1", []Finding{}); err != nil {
		t.Fatal(err)
	}
	ev, _ := s.Events(ctx, tk.ID)
	kinds := map[string]int{}
	for _, e := range ev {
		kinds[e.Kind]++
	}
	if kinds[EventAttemptStarted] != kinds[EventAttemptEnded] || kinds[EventReviewed] != 1 {
		t.Fatalf("events = %v; every started attempt needs its end", kinds)
	}
}

func TestRetry_PutsABlockedTaskBackInTheQueueItLeft(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	_, a, _ := s.ClaimNext(ctx, next)
	_ = s.EndAttempt(ctx, a.ID, a.Generation, EndBlocked)
	if err := s.Retry(ctx, tk.ID); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusPending}); len(got) != 1 {
		t.Fatalf("a blocked fix should wait for a fix again: %+v", got)
	}
	// A blocked review goes back for a review (a store of its own: task 1 waits for a fix again).
	s, _ = openTemp(t)
	tk2 := readyBranch(t, s)
	_, r, _ := s.ClaimNext(ctx, reviewNext())
	_ = s.EndAttempt(ctx, r.ID, r.Generation, EndBlocked)
	if err := s.Retry(ctx, tk2.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusInProgress}); len(got) != 1 || got[0].ID != tk2.ID {
		t.Fatalf("a blocked review should wait for a review again: %+v", got)
	}
	if err := s.Retry(ctx, tk2.ID); !errors.Is(err, ErrStale) {
		t.Fatalf("a task that is not blocked: err = %v, want ErrStale", err)
	}
	if err := s.Retry(ctx, "t-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: err = %v", err)
	}
}

func TestReviews_KeepTheReviewedCommit(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk := readyBranch(t, s)
	_, a, _ := s.ClaimNext(ctx, reviewNext())
	if _, err := s.EndReview(ctx, a.ID, a.Generation, "reviewed-commit", []Finding{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Reviews(ctx, tk.ID); len(got) != 1 || got[0].Head != "reviewed-commit" {
		t.Fatalf("reviews = %+v", got)
	}
}

func TestRetry_AReviewBlockedOnAnUnknownFixerGoesBackForANewFix(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	unknown := next
	unknown.Vendor = "" // a fix from before vendors were recorded
	tk, _ := s.Add(ctx, bug(1))
	_, a, _ := s.ClaimNext(ctx, unknown)
	_ = s.EndFix(ctx, a.ID, a.Generation, "head-1")
	_, r, _ := s.ClaimNext(ctx, reviewNext())
	_ = s.EndAttempt(ctx, r.ID, r.Generation, EndBlocked)
	if err := s.Retry(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusPending}); len(got) != 1 {
		t.Fatalf("a fix of unknown provenance should be made again: %+v", got)
	}
}
