package store

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
)

func TestClaim_StartsAnAttemptAndMarksTheTaskClaimed(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	a, err := s.Claim(ctx, tk.ID, StepFix, "session-1")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if a.ID == "" || a.TaskID != tk.ID || a.Step != StepFix || a.Session != "session-1" || a.Generation != 1 {
		t.Fatalf("attempt = %+v; want generation 1, fix, session-1", a)
	}
	got, _ := s.List(ctx, Filter{Status: task.StatusClaimed})
	if len(got) != 1 || got[0].ID != tk.ID {
		t.Fatalf("claimed tasks = %+v; want the claimed one", got)
	}
	ev, _ := s.Events(ctx, tk.ID)
	if len(ev) != 2 || ev[1].Kind != EventAttemptStarted {
		t.Fatalf("events = %+v; want added then %q", ev, EventAttemptStarted)
	}
}

func TestClaim_RefusesASecondActiveAttempt(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	if _, err := s.Claim(ctx, tk.ID, StepFix, "session-1"); err != nil {
		t.Fatalf("first Claim: %v", err)
	}
	for _, step := range []Step{StepFix, StepReview} {
		if _, err := s.Claim(ctx, tk.ID, step, "session-2"); !errors.Is(err, ErrClaimed) {
			t.Fatalf("second Claim (%s) err = %v, want ErrClaimed", step, err)
		}
	}
}

func TestClaim_TwoProcessesRacingOneWins(t *testing.T) {
	s1, dir := openTemp(t)
	ctx := context.Background()
	tk, _ := s1.Add(ctx, bug(347))
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("second handle: %v", err)
	}
	defer func() { _ = s2.Close() }()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*Store{s1, s2} {
		wg.Add(1)
		go func(i int, s *Store) {
			defer wg.Done()
			_, errs[i] = s.Claim(ctx, tk.ID, StepFix, "session")
		}(i, s)
	}
	wg.Wait()
	won, lost := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ErrClaimed):
			lost++
		default:
			t.Fatalf("unexpected err: %v", err)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("won %d, lost %d; want exactly one winner", won, lost)
	}
}

func TestClaim_UnknownOrFinishedTaskIsRefused(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	if _, err := s.Claim(ctx, "t-nope", StepFix, "s"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown task err = %v, want ErrNotFound", err)
	}
	if _, err := s.Claim(ctx, "t-nope", "deploy", "s"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown step err = %v, want ErrInvalid", err)
	}
}

func TestEndAttempt_MovesTheTaskOnAndTheNextGenerationFollows(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	a, _ := s.Claim(ctx, tk.ID, StepFix, "session-1")
	if err := s.EndAttempt(ctx, a.ID, a.Generation, EndBranchReady); err != nil {
		t.Fatalf("EndAttempt: %v", err)
	}
	// A ready branch moves the task on to its next step rather than back to the fix queue.
	moved, _ := s.List(ctx, Filter{Status: task.StatusInProgress})
	if len(moved) != 1 {
		t.Fatalf("in progress after a ready branch = %+v; want the task", moved)
	}
	b, err := s.Claim(ctx, tk.ID, StepReview, "session-2")
	if err != nil || b.Generation != 2 {
		t.Fatalf("next Claim = %+v, %v; want generation 2", b, err)
	}
	ev, _ := s.Events(ctx, tk.ID)
	kinds := []string{}
	for _, e := range ev {
		kinds = append(kinds, e.Kind)
	}
	want := []string{EventAdded, EventAttemptStarted, EventAttemptEnded, EventAttemptStarted}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events = %v, want %v", kinds, want)
		}
	}
	if ev[2].Data != string(EndBranchReady) {
		t.Fatalf("ended event data = %q, want %q", ev[2].Data, EndBranchReady)
	}
}

func TestEndAttempt_StaleRunnerIsRefused(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	a, _ := s.Claim(ctx, tk.ID, StepFix, "session-1")
	if err := s.EndAttempt(ctx, a.ID, a.Generation+1, EndBranchReady); !errors.Is(err, ErrStale) {
		t.Fatalf("wrong generation err = %v, want ErrStale", err)
	}
	if err := s.EndAttempt(ctx, a.ID, a.Generation, EndCrashed); err != nil {
		t.Fatalf("EndAttempt: %v", err)
	}
	if err := s.EndAttempt(ctx, a.ID, a.Generation, EndBranchReady); !errors.Is(err, ErrStale) {
		t.Fatalf("ending twice err = %v, want ErrStale", err)
	}
	if err := s.EndAttempt(ctx, a.ID, a.Generation, "exploded"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown reason err = %v, want ErrInvalid", err)
	}
}

func TestClaimAndEnd_StoreErrorsAreReturnedNotHidden(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	a, _ := s.Claim(ctx, tk.ID, StepFix, "session-1")
	if _, err := s.db.Exec(`ALTER TABLE attempt RENAME TO attempt_gone`); err != nil {
		t.Fatal(err)
	}
	if err := s.EndAttempt(ctx, a.ID, a.Generation, EndBranchReady); err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrStale) {
		t.Fatalf("EndAttempt on a broken store: err = %v, want the store's own error", err)
	}
	if _, err := s.db.Exec(`ALTER TABLE task RENAME TO task_gone`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, tk.ID, StepFix, "session-2"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Claim on a broken store: err = %v, want the store's own error", err)
	}
}

func TestEndAttempt_TheReasonDecidesWhereTheTaskGoes(t *testing.T) {
	for reason, want := range map[EndReason]task.Status{
		EndBranchReady:  task.StatusInProgress, // on to review; no runner takes it as a fix again
		EndReviewed:     task.StatusInProgress,
		EndChecked:      task.StatusInProgress,
		EndBlocked:      task.StatusBlocked, // waits for the owner
		EndReleased:     task.StatusBlocked,
		EndCrashed:      task.StatusPending, // tried again
		EndLoginExpired: task.StatusBlocked, // waits for the owner to sign in again
		EndDeadline:     task.StatusPending,
		EndBudget:       task.StatusPending,
	} {
		s, _ := openTemp(t)
		ctx := context.Background()
		tk, _ := s.Add(ctx, bug(347))
		a, err := s.Claim(ctx, tk.ID, StepFix, "session-1")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.EndAttempt(ctx, a.ID, a.Generation, reason); err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		got, _ := s.List(ctx, Filter{})
		if got[0].Status != want {
			t.Errorf("after %s the task is %s, want %s", reason, got[0].Status, want)
		}
	}
}

func TestStatusBlocked_IsNeitherActiveNorFinished(t *testing.T) {
	tk := task.Task{Status: task.StatusBlocked}
	if tk.IsActive() || tk.IsTerminal() {
		t.Fatalf("blocked: active %v, terminal %v; want neither", tk.IsActive(), tk.IsTerminal())
	}
}

func TestEndAttempt_ACrashedReviewWaitsForAReviewNotAFix(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	fix, _ := s.Claim(ctx, tk.ID, StepFix, "s1")
	_ = s.EndAttempt(ctx, fix.ID, fix.Generation, EndBranchReady)
	review, err := s.Claim(ctx, tk.ID, StepReview, "s2")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndAttempt(ctx, review.ID, review.Generation, EndCrashed); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusPending}); len(got) != 0 {
		t.Fatalf("a crashed review put the task in the fix queue: %+v", got)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusInProgress}); len(got) != 1 {
		t.Fatalf("in progress = %+v; want the task, waiting for its review again", got)
	}
}

func TestClaimNext_TakesTheMostUrgentFixOfOneRepoAndKind(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	other := bug(1)
	other.Repo, other.Priority = "someone/else", task.P0
	if _, err := s.Add(ctx, other); err != nil {
		t.Fatal(err)
	}
	spike := bug(2)
	spike.Kind, spike.Priority = task.KindSpike, task.P0
	if _, err := s.Add(ctx, spike); err != nil {
		t.Fatal(err)
	}
	low, _ := s.Add(ctx, bug(3))
	urgent := bug(4)
	urgent.Priority = task.P1
	want, _ := s.Add(ctx, urgent)

	next := Next{Repo: "ZaNetworker/AIMUX", Kinds: []task.Kind{task.KindBug, task.KindChore}, Session: "s1"}
	got, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if got.ID != want.ID || a.TaskID != want.ID || a.Step != StepFix || a.Session != "s1" || a.Generation != 1 {
		t.Fatalf("claimed %s (%+v); want %s, a fix", got.ID, a, want.ID)
	}
	if got.Prompt != want.Prompt || got.Issue != 4 || got.Priority != task.P1 || got.Status != task.StatusClaimed || got.Repo != "zanetworker/aimux" {
		t.Fatalf("claimed task = %+v; want the whole task, now claimed", got)
	}
	if got, _, _ := s.ClaimNext(ctx, next); got.ID != low.ID {
		t.Fatalf("second ClaimNext = %s, want %s", got.ID, low.ID)
	}
	if _, _, err := s.ClaimNext(ctx, next); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nothing left: err = %v, want ErrNotFound", err)
	}
}

func TestClaimNext_TwoRunnersNeverTakeTheSameTask(t *testing.T) {
	s, dir := openTemp(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, bug(347)); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	next := Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}}
	results := make(chan error, 2)
	for _, st := range []*Store{s, s2} {
		go func() {
			_, _, err := st.ClaimNext(ctx, next)
			results <- err
		}()
	}
	won := 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrClaimed):
			t.Fatalf("loser err = %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d runners took the task, want 1", won)
	}
}

func TestClaimNext_RefusesAnEmptyListOfKinds(t *testing.T) {
	s, _ := openTemp(t)
	if _, _, err := s.ClaimNext(context.Background(), Next{Repo: "zanetworker/aimux"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
}

func TestClaimNext_AStoreErrorIsReturnedNotTakenForNoTask(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.db.Exec(`ALTER TABLE task RENAME TO task_gone`); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.ClaimNext(context.Background(), Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}})
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v; want the store's own error", err)
	}
}
