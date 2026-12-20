package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// TaskPlace is the clone a frontend reads tasks from: its main checkout (the same for every linked worktree of it)
// and the GitHub repository its origin is fetched from. The zero TaskPlace is no clone: tasks are listed, but
// nothing is checked against a branch.
type TaskPlace struct {
	Clone, Repo string
}

// GitOrigin is the address git fetches origin from in clone, git's own rewrites applied.
func GitOrigin(ctx context.Context, clone string) (string, error) {
	return taskGit(ctx, clone, "remote", "get-url", "origin")
}

// TaskPlaceOf is the place dir is in, its origin read with origin (GitOrigin, outside tests). It is an error when
// dir is in no clone with a checkout, or the clone's origin is not on GitHub. Never gh's choice of repository,
// which GH_REPO or a default remote could point at another one than the one task worktrees are made from.
func TaskPlaceOf(ctx context.Context, dir string, origin func(context.Context, string) (string, error)) (TaskPlace, error) {
	common, err := taskGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return TaskPlace{}, fmt.Errorf("aimux tasks runs in a clone of the repository: %w", err)
	}
	if filepath.Base(common) != ".git" {
		return TaskPlace{}, errors.New("aimux tasks needs a clone with a checkout, not a bare repository")
	}
	clone := filepath.Dir(common)
	address, err := origin(ctx, clone)
	if err != nil {
		return TaskPlace{}, errors.New("this clone has no origin, and tasks are a GitHub repository's issues")
	}
	repo, err := RepoFromRemote(address)
	if err != nil {
		return TaskPlace{}, err
	}
	return TaskPlace{Clone: clone, Repo: repo}, nil
}

// of is the clone to read t's branch in: the place's, when it is a clone of t's repository (GitHub names are not
// case-sensitive), and none otherwise, since another repository's branch of that name is not t's.
func (p TaskPlace) of(t task.Task) string {
	if p.Clone == "" || !strings.EqualFold(p.Repo, t.Repo) {
		return ""
	}
	return p.Clone
}

// TaskBoard is the task list as every frontend shows it: the tasks, and each one's status word.
type TaskBoard struct {
	Tasks []task.Task
	Words map[string]string // by task id
}

// errRelativeHome is a home folder that is not an absolute path: tasks are kept under it.
var errRelativeHome = errors.New("the home folder is not an absolute path, and the task list is kept there; set HOME")

// ReadTaskBoard reads the tasks kept under home. An approval covers the commit it read, so an approved task
// whose branch moved since reads "changed since review"; that is known only in a clone of the task's
// repository, and elsewhere it reads "approved, not checked here". A home with no task store yet is an empty
// board: reading never creates one.
func ReadTaskBoard(ctx context.Context, home string, place TaskPlace) (TaskBoard, error) {
	st, ok, err := openTasks(home)
	if err != nil || !ok {
		return TaskBoard{Words: map[string]string{}}, err
	}
	defer func() { _ = st.Close() }()
	all, err := st.List(ctx, store.Filter{})
	if err != nil {
		return TaskBoard{}, err
	}
	b := TaskBoard{Tasks: all, Words: make(map[string]string, len(all))}
	for _, t := range all {
		b.Words[t.ID] = TaskStatusWord(t.Status)
		if t.Status != task.StatusApproved {
			continue
		}
		switch current, err := ApprovalCurrent(ctx, st, t.ID, place.of(t)); {
		case place.of(t) == "" || err != nil:
			b.Words[t.ID] = "approved, not checked here"
		case !current:
			b.Words[t.ID] = "changed since review"
		default:
			if a, ok, err := st.Acceptance(ctx, t.ID); err == nil && ok && a.PR > 0 && a.Merge == "" {
				b.Words[t.ID] = "pull request open" // accept opened it; the owner merges it on GitHub
			}
		}
	}
	return b, nil
}

// ReadTaskScreenAt reads one task's screen (ReadTaskDetail) from the store under home, with its branch and
// worktree when place is a clone of the task's repository, and its spend from the ledger when withCost. An
// unknown task, or a home with no task store, is store.ErrNotFound.
func ReadTaskScreenAt(ctx context.Context, home string, place TaskPlace, id string, withCost bool) (TaskDetail, error) {
	st, ok, err := openTasks(home)
	if err != nil {
		return TaskDetail{}, err
	}
	if !ok {
		return TaskDetail{}, fmt.Errorf("%w: no task %s; see: aimux tasks", store.ErrNotFound, id)
	}
	defer func() { _ = st.Close() }()
	return ReadTaskScreen(ctx, st, home, place, id, withCost)
}

// ReadTaskScreen is ReadTaskScreenAt over a store already open.
func ReadTaskScreen(ctx context.Context, st *store.Store, home string, place TaskPlace, id string, withCost bool) (TaskDetail, error) {
	ledger := ""
	if withCost {
		ledger = filepath.Join(home, ".aimux", "ledger")
	}
	// The clone is chosen from the task's repository first, so the detail (and the ledger) is read once.
	all, err := st.List(ctx, store.Filter{})
	if err != nil {
		return TaskDetail{}, err
	}
	clone, worktrees := "", ""
	if i := slices.IndexFunc(all, func(t task.Task) bool { return t.ID == id }); i >= 0 {
		if clone = place.of(all[i]); clone != "" {
			_, worktrees = TaskPaths(home, clone)
		}
	}
	return ReadTaskDetail(ctx, st, id, clone, worktrees, ledger) // ErrNotFound for an unknown task
}

// openTasks opens the task store under home; ok is false, with no error, when there is none yet.
func openTasks(home string) (st *store.Store, ok bool, err error) {
	if !filepath.IsAbs(home) {
		return nil, false, errRelativeHome
	}
	dir, _ := TaskPaths(home, "")
	if _, err := os.Stat(filepath.Join(dir, store.FileName)); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	st, err = store.Open(dir)
	return st, err == nil, err
}

// taskGit runs a read-only git command in dir and returns its trimmed output.
func taskGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
