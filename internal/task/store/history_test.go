package store

import (
	"context"
	"errors"
	"strings"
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

// A claim names the runner that holds it; one whose runner is gone (killed, the machine restarted) is released by
// ReleaseAbandoned: its attempt ends crashed, saying why, and the task goes back to its queue. A runner still
// there keeps its claim, and a task no runner holds is not released.
func TestReleaseAbandoned(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	n := next
	n.RunnerPID = 4242
	if _, _, err := s.ClaimNext(ctx, n); err != nil {
		t.Fatal(err)
	}
	var asked int
	alive := func(c Claim) bool { asked = c.PID; return true } // the attempt still runs
	if released, err := s.ReleaseAbandoned(ctx, tk.ID, alive); err != nil || released || asked != 4242 {
		t.Fatalf("a live runner: released %v, %v, asked about %d", released, err, asked)
	}
	dead := func(Claim) bool { return false } // nothing of the attempt runs
	if released, err := s.ReleaseAbandoned(ctx, tk.ID, dead); err != nil || !released {
		t.Fatalf("a gone runner: released %v, %v", released, err)
	}
	if got, _ := s.List(ctx, Filter{Status: task.StatusPending}); len(got) != 1 {
		t.Errorf("after the release: %+v, want the task waiting again", got)
	}
	h, _ := s.History(ctx, tk.ID)
	if len(h) != 1 || h[0].EndReason != EndCrashed || !strings.Contains(h[0].Detail, "runner") {
		t.Errorf("the attempt = %+v, want it ended crashed, saying its runner went away", h)
	}
	if released, err := s.ReleaseAbandoned(ctx, tk.ID, dead); !errors.Is(err, ErrStale) || released {
		t.Errorf("a task no runner holds: %v, %v; want ErrStale", released, err)
	}
	if _, err := s.ReleaseAbandoned(ctx, "t-none", dead); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown task: %v, want ErrNotFound", err)
	}
	// A claim from a build that recorded no runner is weighed by its session alone: what alive is asked.
	if err := s.Drop(ctx, tk.ID); err != nil { // so the next claim takes the new task
		t.Fatal(err)
	}
	old, _ := s.Add(ctx, bug(2))
	if _, _, err := s.ClaimNext(ctx, next); err != nil { // RunnerPID 0
		t.Fatal(err)
	}
	var gotPID int
	var gotSession string
	if released, _ := s.ReleaseAbandoned(ctx, old.ID, func(c Claim) bool { gotPID, gotSession = c.PID, c.Session; return true }); released ||
		gotPID != 0 || gotSession != next.Session {
		t.Errorf("a claim with no runner recorded: released %v, asked about pid %d session %q", released, gotPID, gotSession)
	}
	if released, err := s.ReleaseAbandoned(ctx, old.ID, dead); err != nil || !released {
		t.Errorf("a claim with no runner recorded, nothing running: %v, %v; want released", released, err)
	}
}

// SetGroup records the process group of an attempt's running session, which ReleaseAbandoned hands to alive; an
// attempt that has ended takes none.
func TestSetGroup(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroup(ctx, a.ID, 5151); err != nil {
		t.Fatal(err)
	}
	var got Claim
	if _, err := s.ReleaseAbandoned(ctx, tk.ID, func(c Claim) bool { got = c; return true }); err != nil || got.Group != 5151 || got.Session != next.Session {
		t.Errorf("the claim alive was asked about = %+v, %v; want group 5151", got, err)
	}
	if err := s.EndAttempt(ctx, a.ID, a.Generation, EndCrashed); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroup(ctx, a.ID, 6161); !errors.Is(err, ErrStale) {
		t.Errorf("SetGroup on an ended attempt = %v, want ErrStale", err)
	}
}

// A session that registers its group while a release is deciding is not released on the claim read before it.
func TestReleaseAbandoned_AGroupRecordedMeanwhileKeepsTheClaim(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	tk, _ := s.Add(ctx, bug(1))
	_, a, err := s.ClaimNext(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	released, err := s.ReleaseAbandoned(ctx, tk.ID, func(Claim) bool {
		_ = s.SetGroup(ctx, a.ID, 4343) // the session starts and records its group
		return false                    // on what was read before, nothing runs
	})
	if released {
		t.Errorf("released on a claim that changed meanwhile (%v)", err)
	}
	if got := s.mustStatus(t, tk.ID); got != task.StatusClaimed {
		t.Errorf("the task is %s, want still running", got)
	}
}

func (s *Store) mustStatus(t *testing.T, id string) task.Status {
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
