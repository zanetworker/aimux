package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/zanetworker/aimux/internal/task"
)

// EventAccepted is written when an accepted task's change is merged; its data is the merge commit.
const EventAccepted = "task.accepted"

// Acceptance is the owner accepting a task's change: the reviewed commit it publishes (Head), its pull request once
// opened (PR), and the merge commit once merged (Merge). It is kept so a rerun resumes it, never publishes twice.
type Acceptance struct {
	Head  string
	PR    int
	Merge string
}

// Acceptance is task id's acceptance; ok is false when none was begun.
func (s *Store) Acceptance(ctx context.Context, taskID string) (Acceptance, bool, error) {
	var a Acceptance
	err := s.db.QueryRowContext(ctx, `SELECT head, pr, merge FROM acceptance WHERE task = ?`, taskID).Scan(&a.Head, &a.PR, &a.Merge)
	if errors.Is(err, sql.ErrNoRows) {
		return Acceptance{}, false, nil
	}
	return a, err == nil, err
}

// BeginAccept begins accepting an approved task's change at head, the commit its review read, or resumes the
// acceptance already begun at head. An unfinished one at another commit is replaced (another commit was approved
// since). A task that is not approved is ErrStale; an unknown one ErrNotFound.
func (s *Store) BeginAccept(ctx context.Context, taskID, head string) (Acceptance, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Acceptance{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := approvedAt(ctx, tx, taskID, head); err != nil {
		return Acceptance{}, err
	}
	var a Acceptance
	switch err := tx.QueryRowContext(ctx, `SELECT head, pr, merge FROM acceptance WHERE task = ?`, taskID).Scan(&a.Head, &a.PR, &a.Merge); {
	case err == nil && a.Head == head:
		return a, nil // resumed
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return Acceptance{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO acceptance (task, head, started_at) VALUES (?, ?, ?)
		ON CONFLICT(task) DO UPDATE SET head = excluded.head, pr = 0, merge = '', started_at = excluded.started_at, ended_at = 0`,
		taskID, head, s.now().UTC().UnixNano()); err != nil {
		return Acceptance{}, err
	}
	return Acceptance{Head: head}, tx.Commit()
}

// SetAcceptPR records the pull request task id's acceptance of head opened. It is ErrStale unless that acceptance is
// still under way and the task still approved: a task revised, retried or dropped meanwhile keeps its new state.
func (s *Store) SetAcceptPR(ctx context.Context, taskID, head string, pr int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := approvedAt(ctx, tx, taskID, head); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE acceptance SET pr = ? WHERE task = ? AND head = ? AND ended_at = 0`, pr, taskID, head)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: no acceptance of task %s at %s under way", ErrStale, taskID, head)
	}
	return tx.Commit()
}

// FinishAccept records the merge commit of task id's accepted change at head and completes the task. Finishing an
// acceptance already finished with the same commit is no error, so a rerun after the merge was recorded is safe; one
// of another commit, or of a task no longer approved (revised, retried or dropped meanwhile), is ErrStale.
func (s *Store) FinishAccept(ctx context.Context, taskID, head, merge string) error {
	if merge == "" {
		return fmt.Errorf("%w: no merge commit", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var recorded, accepted, status string
	var ended int64
	switch err := tx.QueryRowContext(ctx, `SELECT a.merge, a.ended_at, a.head, t.status FROM acceptance a JOIN task t ON t.id = a.task WHERE a.task = ?`,
		taskID).Scan(&recorded, &ended, &accepted, &status); {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: no acceptance of task %s", ErrStale, taskID)
	case err != nil:
		return err
	}
	if ended != 0 {
		if recorded == merge {
			return nil
		}
		return fmt.Errorf("%w: task %s was merged as %s", ErrStale, taskID, recorded)
	}
	if accepted != head || task.Status(status) != task.StatusApproved {
		return fmt.Errorf("%w: task %s is no longer approved at %s", ErrStale, taskID, head)
	}
	if err := approvedAt(ctx, tx, taskID, head); err != nil {
		return err
	}
	now := s.now().UTC().UnixNano()
	if _, err := tx.ExecContext(ctx, `UPDATE acceptance SET merge = ?, ended_at = ? WHERE task = ?`, merge, now, taskID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ?, closed_at = ? WHERE id = ?`, string(task.StatusCompleted), now, taskID); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, taskID, s.now().UTC(), EventAccepted, merge); err != nil {
		return err
	}
	return tx.Commit()
}

// approvedAt is nil when task id is approved and its latest review read exactly head: what every acceptance write
// checks inside its own transaction, so no caller can accept a commit no review approved, or one a newer review
// replaced.
func approvedAt(ctx context.Context, tx *sql.Tx, taskID, head string) error {
	var status, reviewed string
	var replaceFree bool
	switch err := tx.QueryRowContext(ctx, `SELECT t.status, COALESCE(r.head, ''), COALESCE(r.replace_free, 0) FROM task t
		LEFT JOIN review r ON r.attempt = (SELECT attempt FROM review WHERE task = t.id ORDER BY round DESC, at DESC LIMIT 1)
		WHERE t.id = ?`, taskID).Scan(&status, &reviewed, &replaceFree); {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: task %s", ErrNotFound, taskID)
	case err != nil:
		return err
	}
	if task.Status(status) != task.StatusApproved {
		return fmt.Errorf("%w: task %s is %s, not approved", ErrStale, taskID, status)
	}
	if reviewed == "" || reviewed != head {
		return fmt.Errorf("%w: task %s's latest review read %s, not %s", ErrStale, taskID, reviewed, head)
	}
	if !replaceFree {
		return fmt.Errorf("%w: task %s's approving review is from before reviews ignored git replace refs; have it reviewed again", ErrStale, taskID)
	}
	return nil
}
