package controller

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// TaskActionResult is what an action on a task did: the task's status word after it, whether it released a task a
// runner left (Released), and anything the owner should know about its worktree and branch (Note).
type TaskActionResult struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Released bool   `json:"released,omitempty"`
	Note     string `json:"note,omitempty"`
}

// RetryTask puts a task that needs the owner back where it left off (a fix waits for a fix, a review for a
// review), and asks for a review of an approved task whose branch moved since. A running task is released only
// with abandoned, the owner's word that its runner was killed, and only while nothing of it is seen running. A
// task with nothing to retry is an error saying what to run instead; an unknown one is store.ErrNotFound.
func RetryTask(ctx context.Context, home string, place TaskPlace, id string, abandoned bool) (TaskActionResult, error) {
	unlock, err := waitForAccept(home, id)
	if err != nil {
		return TaskActionResult{}, err
	}
	defer unlock()
	st, ok, err := openTasks(home)
	if err != nil {
		return TaskActionResult{}, err
	}
	if !ok {
		return TaskActionResult{}, fmt.Errorf("%w: no task %s; see: aimux tasks", store.ErrNotFound, id)
	}
	defer func() { _ = st.Close() }()
	v, err := ReadTaskScreen(ctx, st, home, place, id, false)
	if err != nil {
		return TaskActionResult{}, err
	}
	if abandoned && v.Task.Status != task.StatusClaimed {
		return TaskActionResult{}, refused("%s is not running (it is %s); --abandoned only releases a running task. See it with: aimux tasks get %s", id, TaskStatusWord(v.Task.Status), id)
	}
	res := TaskActionResult{ID: id}
	switch v.Task.Status {
	case task.StatusApproved:
		if !v.Moved {
			return res, refused("%s is approved at the commit its branch is at; nothing to retry", id)
		}
		err = st.ReviewAgain(ctx, id)
	case task.StatusPending:
		return res, refused("%s is already waiting for a fix; run it with: aimux tasks start", id)
	case task.StatusInProgress:
		return res, refused("%s is already waiting for a review; run it with: aimux tasks start", id)
	case task.StatusClaimed:
		// Running, as far as aimux can tell: only the owner can say nothing of it runs any more.
		if !abandoned {
			return res, refused("%s is running; see it with: aimux tasks get %s. If its runner was killed and nothing of it still runs: aimux tasks retry --abandoned %s", id, id, id)
		}
		released, err := st.ReleaseAbandoned(ctx, id, AttemptAlive)
		if err != nil {
			return res, err
		}
		if !released {
			return res, refused("%s still runs (its runner or its agent session is running); see it with: aimux tasks get %s", id, id)
		}
		res.Released = true
	case task.StatusCompleted, task.StatusDead:
		return res, refused("%s is %s; nothing to retry", id, TaskStatusWord(v.Task.Status))
	default:
		err = st.Retry(ctx, id)
	}
	if err != nil {
		return res, err
	}
	res.Status = statusWordOf(ctx, st, id)
	return res, nil
}

// DropTask gives up on a task: it is never run again. Its worktree in the clone place names is removed (only one
// aimux made, and never one holding changes); its branch is kept, so its work can still be read or merged by hand.
// A task a session is running is refused (store.ErrStale); an unknown one is store.ErrNotFound.
func DropTask(ctx context.Context, home string, place TaskPlace, id string) (TaskActionResult, error) {
	unlock, err := waitForAccept(home, id)
	if err != nil {
		return TaskActionResult{}, err
	}
	defer unlock()
	st, ok, err := openTasks(home)
	if err != nil {
		return TaskActionResult{}, err
	}
	if !ok {
		return TaskActionResult{}, fmt.Errorf("%w: no task %s; see: aimux tasks", store.ErrNotFound, id)
	}
	defer func() { _ = st.Close() }()
	if err := st.Drop(ctx, id); errors.Is(err, store.ErrStale) {
		return TaskActionResult{}, &TaskRefusal{Msg: id + " is running, and a running task is not dropped", Err: err}
	} else if err != nil {
		return TaskActionResult{}, err
	}
	note := "its branch task/" + id + " is kept"
	if place.Clone != "" {
		_, root := TaskPaths(home, place.Clone)
		m := &worktree.Manager{Root: root, Clone: place.Clone}
		// A worktree switched off the task's branch, or detached, may hold commits on no branch: it is never removed.
		dropped := TaskActionResult{ID: id, Status: TaskStatusWord(task.StatusDead)}
		switch wt, err := m.Open(ctx, id); {
		case errors.Is(err, worktree.ErrNotFound): // none to remove
		case err != nil: // its branch could not be read: kept, as one that may hold work
			dropped.Note = "its worktree is kept, since its branch could not be read (" + err.Error() + "); " + note
			return dropped, nil
		case wt.Branch != "task/"+id:
			dropped.Note = "its worktree is kept, since it is not on task/" + id + " (" + filepath.Join(root, id) + "); " + note
			return dropped, nil
		}
		// Remove, never a forced one: a worktree holding changes of yours (ignored files too) stays.
		switch err := m.Remove(ctx, id); {
		case err == nil:
			note = "its worktree is removed; " + note
		case errors.Is(err, worktree.ErrDirty):
			note = "its worktree is kept, since it holds changes (" + filepath.Join(root, id) + "); " + note
		case !errors.Is(err, worktree.ErrNotFound):
			note = "its worktree could not be removed (" + err.Error() + "); " + note
		}
	}
	return TaskActionResult{ID: id, Status: TaskStatusWord(task.StatusDead), Note: note}, nil
}

// statusWordOf is task id's status word now; "" when it is not there.
func statusWordOf(ctx context.Context, st *store.Store, id string) string {
	all, err := st.List(ctx, store.Filter{})
	if err != nil {
		return ""
	}
	for _, t := range all {
		if t.ID == id {
			return TaskStatusWord(t.Status)
		}
	}
	return ""
}

// TaskRefusal is an action a task's state does not allow (nothing to retry, a running task to drop): the owner's
// to deal with, not a failure. Msg says why and what to run instead.
type TaskRefusal struct {
	Msg string
	Err error // what the store said, when it said it
}

func (r *TaskRefusal) Error() string { return r.Msg }
func (r *TaskRefusal) Unwrap() error { return r.Err }

func refused(format string, args ...any) error {
	return &TaskRefusal{Msg: fmt.Sprintf(format, args...)}
}

// ReviseTask sends task id back for a fix that must answer note, the owner's words (store.Revise): an approved task,
// one waiting for the owner, or one already waiting for a fix (a word more for it). No words, or a running task, is a
// TaskRefusal; an unknown task store.ErrNotFound.
func ReviseTask(ctx context.Context, home, id, note string) (TaskActionResult, error) {
	unlock, err := waitForAccept(home, id)
	if err != nil {
		return TaskActionResult{}, err
	}
	defer unlock()
	st, ok, err := openTasks(home)
	if err != nil {
		return TaskActionResult{}, err
	}
	if !ok {
		return TaskActionResult{}, fmt.Errorf("%w: no task %s; see: aimux tasks", store.ErrNotFound, id)
	}
	defer func() { _ = st.Close() }()
	switch err := st.Revise(ctx, id, note); {
	case errors.Is(err, store.ErrInvalid):
		return TaskActionResult{}, &TaskRefusal{Msg: "say what to change: aimux tasks revise " + id + ` "<what to change>"`, Err: err}
	case errors.Is(err, store.ErrStale) && strings.Contains(err.Error(), "review was blocked"):
		return TaskActionResult{}, &TaskRefusal{Msg: id + "'s review was blocked, not its fix: deal with why (aimux tasks get " + id + "), then aimux tasks retry " + id, Err: err}
	case errors.Is(err, store.ErrStale):
		return TaskActionResult{}, &TaskRefusal{Msg: id + " is being worked on now; revise it once it is ready for review or needs you", Err: err}
	case err != nil:
		return TaskActionResult{}, err
	}
	return TaskActionResult{ID: id, Status: statusWordOf(ctx, st, id)}, nil
}
