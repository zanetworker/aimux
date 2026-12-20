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

// boardRig is a clone with an origin on GitHub, a home whose task store holds one approved task (reviewed at its
// branch's tip) and one waiting, and the place that clone is.
type boardRig struct {
	home, clone       string
	approved, waiting task.Task
	git               func(args ...string) string
}

func newBoardRig(t *testing.T) boardRig {
	t.Helper()
	ctx := context.Background()
	g := boardRig{home: t.TempDir(), clone: filepath.Join(t.TempDir(), "aimux")}
	if err := os.MkdirAll(g.clone, 0o700); err != nil {
		t.Fatal(err)
	}
	g.git = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
		cmd.Dir, cmd.Env = g.clone, worktree.CleanGitEnv(os.Environ())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	g.git("init", "-q", "-b", "main")
	g.git("config", "user.email", "t@example.com")
	g.git("config", "user.name", "t")
	g.git("remote", "add", "origin", "https://github.com/zanetworker/aimux.git")
	g.git("commit", "-q", "--allow-empty", "-m", "base")
	g.git("update-ref", "refs/remotes/origin/main", "HEAD")

	dir, _ := TaskPaths(g.home, g.clone)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	g.approved, _ = st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 1, Title: "approved one", Kind: task.KindBug, Priority: task.P1})
	g.waiting, _ = st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 2, Title: "waiting one", Kind: task.KindBug, Priority: task.P2})
	g.git("branch", "task/"+g.approved.ID)
	tip := g.git("rev-parse", "task/"+g.approved.ID)
	n := store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "s", Model: "m"}
	_, a, err := st.ClaimNext(ctx, n) // the P1 first
	if err != nil {
		t.Fatal(err)
	}
	_ = st.EndFix(ctx, a.ID, a.Generation, tip)
	n.Step = store.StepReview
	_, r, _ := st.ClaimNext(ctx, n)
	if _, err := st.EndReview(ctx, r.ID, r.Generation, tip, nil); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestTaskPlaceOf(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	sub := filepath.Join(g.clone, "internal")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := TaskPlaceOf(ctx, sub, GitOrigin)
	if err != nil || p.Repo != "zanetworker/aimux" || !sameDir(p.Clone, g.clone) {
		t.Errorf("from a folder in the clone: %+v, %v", p, err)
	}
	// A linked worktree's place is its main checkout: task worktrees have one home.
	wt := filepath.Join(t.TempDir(), "linked")
	g.git("worktree", "add", "-q", wt, "-b", "side")
	if p, err := TaskPlaceOf(ctx, wt, GitOrigin); err != nil || !sameDir(p.Clone, g.clone) {
		t.Errorf("from a linked worktree: %+v, %v", p, err)
	}
	if _, err := TaskPlaceOf(ctx, t.TempDir(), GitOrigin); err == nil {
		t.Error("a folder outside any clone has a place")
	}
	noOrigin := func(context.Context, string) (string, error) { return "", errors.New("no origin") }
	if _, err := TaskPlaceOf(ctx, g.clone, noOrigin); err == nil {
		t.Error("a clone without an origin has a place")
	}
}

func TestReadTaskBoard(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	place := TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}
	b, err := ReadTaskBoard(ctx, g.home, place)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Tasks) != 2 || b.Words[g.approved.ID] != "ready to merge" || b.Words[g.waiting.ID] != "waiting" {
		t.Fatalf("board = %+v", b)
	}
	// The branch moves: the approval no longer covers it, and the board says so.
	g.git("commit", "-q", "--allow-empty", "-m", "more")
	g.git("branch", "-f", "task/"+g.approved.ID, "HEAD")
	if b, _ := ReadTaskBoard(ctx, g.home, place); b.Words[g.approved.ID] != "changed since review" {
		t.Errorf("a moved branch reads %q", b.Words[g.approved.ID])
	}
	// Outside a clone of the tasks' repository nothing can be checked: it says so rather than guess.
	for _, other := range []TaskPlace{{}, {Clone: g.clone, Repo: "someone/else"}} {
		if b, _ := ReadTaskBoard(ctx, g.home, other); b.Words[g.approved.ID] != "approved, not checked here" || b.Words[g.waiting.ID] != "waiting" {
			t.Errorf("at %+v: %+v", other, b.Words)
		}
	}
	// No store yet: an empty board, not an error.
	if b, err := ReadTaskBoard(ctx, t.TempDir(), place); err != nil || len(b.Tasks) != 0 {
		t.Errorf("a home with no tasks: %+v, %v", b, err)
	}
	if _, err := ReadTaskBoard(ctx, "relative/home", place); err == nil {
		t.Error("a relative home was read")
	}
}

func TestReadTaskScreenAt(t *testing.T) {
	g := newBoardRig(t)
	ctx := context.Background()
	v, err := ReadTaskScreenAt(ctx, g.home, TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"}, g.approved.ID, false)
	if err != nil || !v.Branch.Exists || v.Status != "ready to merge" {
		t.Errorf("in the task's clone: %+v, %v", v, err)
	}
	// Another repository's clone: a branch of that name there is not the task's, so none is read.
	v, err = ReadTaskScreenAt(ctx, g.home, TaskPlace{Clone: g.clone, Repo: "ZANETWORKER/other"}, g.approved.ID, false)
	if err != nil || v.Branch.Exists {
		t.Errorf("in another repository's clone: %+v, %v", v.Branch, err)
	}
	// GitHub names are not case-sensitive.
	if v, _ := ReadTaskScreenAt(ctx, g.home, TaskPlace{Clone: g.clone, Repo: "ZanetWorker/AIMUX"}, g.approved.ID, false); !v.Branch.Exists {
		t.Error("the task's repository written in other case was taken for another")
	}
	if _, err := ReadTaskScreenAt(ctx, g.home, TaskPlace{}, "t-nope", false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown task: %v", err)
	}
}

func sameDir(a, b string) bool {
	ra, _ := filepath.EvalSymlinks(a)
	rb, _ := filepath.EvalSymlinks(b)
	return ra == rb
}
