package controller

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// withStore runs f on the task store under home.
func withStore(t *testing.T, home string, f func(*store.Store)) {
	t.Helper()
	dir, _ := TaskPaths(home, "")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	f(st)
}

func statusIn(t *testing.T, home, id string) task.Status {
	t.Helper()
	b, err := ReadTaskBoard(context.Background(), home, TaskPlace{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range b.Tasks {
		if tk.ID == id {
			return tk.Status
		}
	}
	t.Fatalf("no task %s", id)
	return ""
}

func TestRetryTask(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	place := TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}

	// Waiting for a fix already: nothing to retry, and it says what to run.
	if _, err := RetryTask(ctx, g.home, place, g.waiting.ID, false); err == nil || !strings.Contains(err.Error(), "already waiting for a fix") {
		t.Errorf("a waiting task: %v", err)
	}
	// Approved at the commit its branch is at: nothing to retry.
	if _, err := RetryTask(ctx, g.home, place, g.approved.ID, false); err == nil || !strings.Contains(err.Error(), "nothing to retry") {
		t.Errorf("a current approval: %v", err)
	}
	// The branch moves: the approval no longer covers it, and retry asks for a review of it as it is now.
	g.git("commit", "-q", "--allow-empty", "-m", "more")
	g.git("branch", "-f", "task/"+g.approved.ID, "HEAD")
	r, err := RetryTask(ctx, g.home, place, g.approved.ID, false)
	if err != nil || r.Status != "ready for review" || statusIn(t, g.home, g.approved.ID) != task.StatusInProgress {
		t.Errorf("a moved approval: %+v, %v", r, err)
	}

	// A task that needs the owner goes back in its queue.
	var blocked task.Task
	withStore(t, g.home, func(st *store.Store) {
		_, a, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "0f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.EndAttemptWith(ctx, a.ID, a.Generation, store.EndBlocked, "changes of yours"); err != nil {
			t.Fatal(err)
		}
		blocked = g.waiting
	})
	if r, err := RetryTask(ctx, g.home, place, blocked.ID, false); err != nil || r.Status != "waiting" {
		t.Errorf("a blocked task: %+v, %v", r, err)
	}
	if _, err := RetryTask(ctx, g.home, place, blocked.ID, true); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("--abandoned on a task that is not running: %v", err)
	}
	if _, err := RetryTask(ctx, g.home, place, "t-nope", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown task: %v", err)
	}
}

// A running task is the owner's to release: without abandoned it says how; with it, a task whose runner and
// session are gone goes back to its queue.
func TestRetryTask_ARunningTask(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	withStore(t, g.home, func(st *store.Store) {
		if _, _, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "1f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m", RunnerPID: gone.Process.Pid}); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := RetryTask(ctx, g.home, TaskPlace{}, g.waiting.ID, false); err == nil || !strings.Contains(err.Error(), "--abandoned") {
		t.Errorf("a plain retry of a running task: %v", err)
	}
	r, err := RetryTask(ctx, g.home, TaskPlace{}, g.waiting.ID, true)
	if err != nil || !r.Released || r.Status != "waiting" {
		t.Errorf("releasing a task whose runner is gone: %+v, %v", r, err)
	}
}

func TestDropTask(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	place := TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}
	_, root := TaskPaths(g.home, g.clone)
	r, err := DropTask(ctx, g.home, place, g.waiting.ID)
	if err != nil || r.Status != "dropped" || !strings.Contains(r.Note, "branch task/"+g.waiting.ID+" is kept") {
		t.Errorf("drop: %+v, %v", r, err)
	}
	if statusIn(t, g.home, g.waiting.ID) != task.StatusDead {
		t.Error("the dropped task is not dead")
	}
	if _, err := DropTask(ctx, g.home, place, "t-nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown task: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, g.waiting.ID)); !os.IsNotExist(err) {
		t.Errorf("a worktree appeared for the dropped task: %v", err)
	}
}

// A retry that has nothing to do, or a drop of a running task, is a TaskRefusal: the dashboard answers it 409, a
// server's own failure 500.
func TestTaskActions_RefusalsAreTyped(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	var r *TaskRefusal
	if _, err := RetryTask(ctx, g.home, TaskPlace{}, g.waiting.ID, false); !errors.As(err, &r) {
		t.Errorf("a retry with nothing to do: %T %v, want a TaskRefusal", err, err)
	}
	withStore(t, g.home, func(st *store.Store) {
		if _, _, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "2f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m"}); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := DropTask(ctx, g.home, TaskPlace{}, g.waiting.ID); !errors.As(err, &r) || !errors.Is(err, store.ErrStale) {
		t.Errorf("a drop of a running task: %T %v, want a TaskRefusal over store.ErrStale", err, err)
	}
}

// Drop removes the task's worktree only when it is on the task's branch with nothing uncommitted: a worktree
// holding changes, or switched or detached (commits there may be on no branch), is kept and the note says why.
func TestDropTask_TheWorktree(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		setup      func(t *testing.T, wt string, run func(...string))
	}{
		{"clean on its branch", "its worktree is removed", func(t *testing.T, wt string, run func(...string)) {}},
		{"holding changes", "its worktree is kept, since it holds changes", func(t *testing.T, wt string, run func(...string)) {
			if err := os.WriteFile(filepath.Join(wt, "notes.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"detached with a commit of its own", "its worktree is kept, since it is not on", func(t *testing.T, wt string, run func(...string)) {
			run("checkout", "-q", "--detach")
			run("commit", "-q", "--allow-empty", "-m", "only here")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newBoardRig(t)
			ctx := context.Background()
			place := TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}
			_, root := TaskPaths(g.home, g.clone)
			m := &worktree.Manager{Root: root, Clone: g.clone}
			wt, err := m.CreateAt(ctx, g.waiting.ID, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) {
				t.Helper()
				cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
				cmd.Dir, cmd.Env = wt.Path, worktree.CleanGitEnv(os.Environ())
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			run("checkout", "-q", "-b", "task/"+g.waiting.ID)
			tc.setup(t, wt.Path, run)
			r, err := DropTask(ctx, g.home, place, g.waiting.ID)
			if err != nil || !strings.Contains(r.Note, tc.want) {
				t.Fatalf("drop: %+v, %v; want a note with %q", r, err, tc.want)
			}
			_, statErr := os.Stat(wt.Path)
			if removed := os.IsNotExist(statErr); removed != (tc.name == "clean on its branch") {
				t.Errorf("worktree removed = %v", removed)
			}
		})
	}
}

// ReviseTask sends a task back with the owner's words: approved, stuck, or waiting already (one word more); a
// running task, or no words, is a TaskRefusal.
func TestReviseTask(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	r, err := ReviseTask(ctx, g.home, g.approved.ID, "keep the old flag name")
	if err != nil || r.Status != "waiting" {
		t.Fatalf("revise an approved task: %+v, %v", r, err)
	}
	var refusal *TaskRefusal
	if _, err := ReviseTask(ctx, g.home, g.approved.ID, " "); !errors.As(err, &refusal) {
		t.Errorf("no words: %v, want a refusal", err)
	}
	withStore(t, g.home, func(st *store.Store) {
		if _, _, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "4f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m"}); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := ReviseTask(ctx, g.home, g.approved.ID, "x"); !errors.As(err, &refusal) {
		t.Errorf("a running task: %v, want a refusal", err)
	}
	if _, err := ReviseTask(ctx, g.home, "t-nope", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

// A task whose review was itself blocked is refused, saying to deal with why and retry, not to wait.
func TestReviseTask_ABlockedReviewSaysWhatToDo(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	g.git("commit", "-q", "--allow-empty", "-m", "moved") // the approval no longer covers the branch
	g.git("branch", "-f", "task/"+g.approved.ID, "HEAD")
	if _, err := RetryTask(ctx, g.home, TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}, g.approved.ID, false); err != nil {
		t.Fatal(err) // back for a review
	}
	withStore(t, g.home, func(st *store.Store) {
		_, r, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "5f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m", Step: store.StepReview})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.EndAttemptWith(ctx, r.ID, r.Generation, store.EndBlocked, "the branch lost its fix"); err != nil {
			t.Fatal(err)
		}
	})
	var refusal *TaskRefusal
	_, err := ReviseTask(ctx, g.home, g.approved.ID, "x")
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "review was blocked") || !strings.Contains(err.Error(), "aimux tasks retry "+g.approved.ID) {
		t.Errorf("revise of a blocked review: %v", err)
	}
}
