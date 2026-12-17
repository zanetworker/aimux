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

func TestEndAttempt_FreesTheTaskAndTheNextGenerationFollows(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(347))
	a, _ := s.Claim(ctx, tk.ID, StepFix, "session-1")
	if err := s.EndAttempt(ctx, a.ID, a.Generation, EndBranchReady); err != nil {
		t.Fatalf("EndAttempt: %v", err)
	}
	pending, _ := s.List(ctx, Filter{Status: task.StatusPending})
	if len(pending) != 1 {
		t.Fatalf("pending after end = %+v; want the task back", pending)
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
