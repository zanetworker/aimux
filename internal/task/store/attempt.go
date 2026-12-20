package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/zanetworker/aimux/internal/task"
)

var (
	// ErrNotFound is a task or attempt the store does not have.
	ErrNotFound = errors.New("not found")
	// ErrClaimed is a task that already has an active attempt.
	ErrClaimed = errors.New("task already has an active attempt")
	// ErrStale is a write from an attempt that has ended or been superseded: a runner whose claim lapsed.
	ErrStale = errors.New("attempt is no longer active")
)

// Events written by attempts.
const (
	EventAttemptStarted = "attempt.started"
	EventAttemptEnded   = "attempt.ended"
)

// Step is what an attempt does for its task.
type Step string

const (
	StepFix       Step = "fix"
	StepReview    Step = "review"
	StepCheck     Step = "check"
	StepArbitrate Step = "arbitrate"
)

func (s Step) valid() bool {
	switch s {
	case StepFix, StepReview, StepCheck, StepArbitrate:
		return true
	}
	return false
}

// EndReason is why an attempt ended. The task service decides what happens next from it: a crash is retried,
// an expired login waits for the owner.
type EndReason string

const (
	EndBranchReady  EndReason = "branch_ready"
	EndReviewed     EndReason = "reviewed"
	EndChecked      EndReason = "checked"
	EndBlocked      EndReason = "blocked"
	EndReleased     EndReason = "released"
	EndCrashed      EndReason = "crashed"
	EndLoginExpired EndReason = "login_expired"
	EndDeadline     EndReason = "deadline"
	EndBudget       EndReason = "budget"
)

// afterEnd is where an attempt's end leaves its task. A finished step moves it on, so no runner takes it as a
// fix again. An agent's block or release, or a lapsed login, waits for the owner. A crash, a deadline or a spent
// budget lets the same step be tried again: a fix goes back to the fix queue, any later step waits for itself.
func afterEnd(step Step, reason EndReason) task.Status {
	switch reason {
	case EndBranchReady, EndReviewed, EndChecked:
		return task.StatusInProgress
	case EndBlocked, EndReleased, EndLoginExpired:
		return task.StatusBlocked
	}
	if step == StepFix {
		return task.StatusPending
	}
	return task.StatusInProgress
}

func (r EndReason) valid() bool {
	switch r {
	case EndBranchReady, EndReviewed, EndChecked, EndBlocked, EndReleased, EndCrashed, EndLoginExpired, EndDeadline, EndBudget:
		return true
	}
	return false
}

// Attempt is one session doing one step of a task. Generation counts the task's attempts; every write an
// attempt makes carries it, so a runner whose claim lapsed cannot write over its successor.
type Attempt struct {
	ID         string
	TaskID     string
	Step       Step
	Session    string
	Generation int
	Model      string // the model the attempt's session runs on
	Vendor     string // the company behind Model, as told when the attempt was claimed
}

// Claim starts an attempt on a task and marks the task claimed. A task has at most one active attempt, which
// the store enforces (ErrClaimed), so two runners racing for one task cannot both win. A task that does not
// exist is ErrNotFound; a finished one (completed, failed or dead) is ErrStale.
func (s *Store) Claim(ctx context.Context, taskID string, step Step, session string) (Attempt, error) {
	if !step.valid() {
		return Attempt{}, fmt.Errorf("%w: step %q is not fix, review, check or arbitrate", ErrInvalid, step)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Attempt{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var status string
	switch err := tx.QueryRowContext(ctx, `SELECT status FROM task WHERE id = ?`, taskID).Scan(&status); {
	case errors.Is(err, sql.ErrNoRows):
		return Attempt{}, fmt.Errorf("%w: task %s", ErrNotFound, taskID)
	case err != nil:
		return Attempt{}, err
	}
	if t := (task.Task{Status: task.Status(status)}); t.IsTerminal() {
		return Attempt{}, fmt.Errorf("%w: task %s is %s", ErrStale, taskID, status)
	}
	return s.claimIn(ctx, tx, taskID, step, session, "", "", 0)
}

// Next is what ClaimNext may take: a task of Repo (whatever its case) whose kind is one of Kinds and that waits
// for Step: a fix waits as pending, a review as in progress (its fix left a ready branch). Model is recorded on
// the attempt.
type Next struct {
	Repo    string
	Kinds   []task.Kind
	Session string
	Step    Step // StepFix when empty
	Model   string
	Vendor  string // the company behind Model, kept with the attempt: a later change of settings does not alter it
	// RunnerPID is the process that runs the attempt, so a claim whose runner is gone can be released.
	RunnerPID int
}

// ClaimNext takes the most urgent waiting task n allows and starts its fix, in one write transaction, so two
// runners never take the same task and none takes a task another has moved on. ErrNotFound when none waits.
func (s *Store) ClaimNext(ctx context.Context, n Next) (task.Task, Attempt, error) {
	if len(n.Kinds) == 0 {
		return task.Task{}, Attempt{}, fmt.Errorf("%w: no task kinds to take", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil) // _txlock=immediate: the write lock is held from the selection on
	if err != nil {
		return task.Task{}, Attempt{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := `SELECT ` + taskColumns + ` FROM task WHERE status = ? AND repo = ? COLLATE NOCASE AND kind IN (` +
		strings.TrimSuffix(strings.Repeat("?,", len(n.Kinds)), ",") + `) ORDER BY priority_rank, created_at, id LIMIT 1`
	step, waiting := StepFix, task.StatusPending
	switch n.Step {
	case "", StepFix:
	case StepReview:
		step, waiting = StepReview, task.StatusInProgress
	default:
		return task.Task{}, Attempt{}, fmt.Errorf("%w: ClaimNext takes a fix or a review, not %q", ErrInvalid, n.Step)
	}
	args := []any{string(waiting), n.Repo}
	for _, k := range n.Kinds {
		args = append(args, string(k))
	}
	// The whole task is read before the claim commits: nothing can fail after it, leaving a claim no one ends.
	t, err := scanTask(tx.QueryRowContext(ctx, q, args...))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return task.Task{}, Attempt{}, fmt.Errorf("%w: no waiting task for %s", ErrNotFound, n.Repo)
	case err != nil:
		return task.Task{}, Attempt{}, err
	}
	a, err := s.claimIn(ctx, tx, t.ID, step, n.Session, n.Model, n.Vendor, n.RunnerPID)
	if err != nil {
		return task.Task{}, Attempt{}, err
	}
	t.Status = task.StatusClaimed
	return t, a, nil
}

// claimIn starts an attempt on taskID inside tx and commits it.
func (s *Store) claimIn(ctx context.Context, tx *sql.Tx, taskID string, step Step, session, model, vendor string, runner int) (Attempt, error) {
	id, err := newID()
	if err != nil {
		return Attempt{}, err
	}
	id = "a" + id[1:]
	now := s.now().UTC()
	var generation int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) + 1 FROM attempt WHERE task = ?`, taskID).Scan(&generation); err != nil {
		return Attempt{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO attempt (id, task, step, session, generation, started_at, ended_at, end_reason, model, vendor, runner_pid)
		VALUES (?, ?, ?, ?, ?, ?, 0, '', ?, ?, ?)`, id, taskID, string(step), session, generation, now.UnixNano(), model, vendor, runner)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Attempt{}, fmt.Errorf("%w: task %s", ErrClaimed, taskID)
		}
		return Attempt{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ? WHERE id = ?`, string(task.StatusClaimed), taskID); err != nil {
		return Attempt{}, err
	}
	if err := addEvent(ctx, tx, taskID, now, EventAttemptStarted, string(step)); err != nil {
		return Attempt{}, err
	}
	if err := tx.Commit(); err != nil {
		if strings.Contains(err.Error(), "SQLITE_BUSY") {
			return Attempt{}, fmt.Errorf("%w: task %s", ErrClaimed, taskID)
		}
		return Attempt{}, err
	}
	return Attempt{ID: id, TaskID: taskID, Step: step, Session: session, Generation: generation, Model: model, Vendor: vendor}, nil
}

// EndAttempt ends an active attempt for reason and moves its task to the status afterEnd gives its step and reason. It is
// refused (ErrStale) unless the attempt is still active and generation is its own, so a runner whose claim
// lapsed cannot end its successor's work.
func (s *Store) EndAttempt(ctx context.Context, attemptID string, generation int, reason EndReason) error {
	return s.endAttempt(ctx, attemptID, generation, reason, "", "", anyGroup)
}

// EndAttemptWith is EndAttempt with detail: why the attempt ended as it did, in words, kept so the task screen
// can say it later (the runner prints it once, when it happens).
func (s *Store) EndAttemptWith(ctx context.Context, attemptID string, generation int, reason EndReason, detail string) error {
	return s.endAttempt(ctx, attemptID, generation, reason, "", detail, anyGroup)
}

// EndFix ends a fix attempt whose branch is ready at commit head: the commit a review of it must see.
func (s *Store) EndFix(ctx context.Context, attemptID string, generation int, head string) error {
	return s.endAttempt(ctx, attemptID, generation, EndBranchReady, head, "", anyGroup)
}

// anyGroup, as endAttempt's group, ends the attempt whatever session group it has recorded.
const anyGroup = -1

// endAttempt ends the attempt when it is still the given generation and, unless group is anyGroup, its session's
// recorded group is still group; otherwise it is ErrStale.
func (s *Store) endAttempt(ctx context.Context, attemptID string, generation int, reason EndReason, head, detail string, group int) error {
	if !reason.valid() {
		return fmt.Errorf("%w: end reason %q", ErrInvalid, reason)
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var taskID, step string
	var gen, recorded int
	var ended int64
	switch err := tx.QueryRowContext(ctx, `SELECT task, step, generation, ended_at, session_group FROM attempt WHERE id = ?`, attemptID).Scan(&taskID, &step, &gen, &ended, &recorded); {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: attempt %s", ErrNotFound, attemptID)
	case err != nil:
		return err
	}
	if ended != 0 || gen != generation || (group != anyGroup && recorded != group) {
		return fmt.Errorf("%w: attempt %s", ErrStale, attemptID)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attempt SET ended_at = ?, end_reason = ?, head = ?, detail = ? WHERE id = ?`, now.UnixNano(), string(reason), head, detail, attemptID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ? WHERE id = ? AND status = ?`,
		string(afterEnd(Step(step), reason)), taskID, string(task.StatusClaimed)); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, taskID, now, EventAttemptEnded, string(reason)); err != nil {
		return err
	}
	return tx.Commit()
}
