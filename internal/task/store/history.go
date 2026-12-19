package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zanetworker/aimux/internal/task"
)

// History is every attempt of a task in the order they ran: what the task screen's rounds are built from. An
// unknown task has none.
func (s *Store) History(ctx context.Context, taskID string) ([]AttemptRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, generation, model, vendor, head, step, session, end_reason, detail, started_at
		FROM attempt WHERE task = ? ORDER BY generation`, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AttemptRecord
	for rows.Next() {
		var a AttemptRecord
		var step, reason string
		var started int64
		if err := rows.Scan(&a.ID, &a.Generation, &a.Model, &a.Vendor, &a.Head, &step, &a.Session, &reason, &a.Detail, &started); err != nil {
			return nil, err
		}
		a.Step, a.EndReason, a.Started = Step(step), EndReason(reason), time.Unix(0, started)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Events written when the owner sends an approved task back for review, and when the owner drops a task.
const (
	EventReviewAgain = "task.review_again"
	EventDropped     = "task.dropped"
)

// ReviewAgain sends an approved task back for another review: its branch changed since the review that approved
// it, so that approval no longer covers it. ErrStale for a task that is not approved.
func (s *Store) ReviewAgain(ctx context.Context, taskID string) error {
	return s.move(ctx, taskID, []task.Status{task.StatusApproved}, task.StatusInProgress, EventReviewAgain)
}

// Drop ends a task the owner gives up on (its status is dead): it is never claimed again. A task a session is
// working on is refused, and so is one already finished (ErrStale).
func (s *Store) Drop(ctx context.Context, taskID string) error {
	return s.move(ctx, taskID, []task.Status{task.StatusPending, task.StatusInProgress, task.StatusBlocked, task.StatusApproved},
		task.StatusDead, EventDropped)
}

// move puts a task in status to, with an event, when its status now is one of from.
func (s *Store) move(ctx context.Context, taskID string, from []task.Status, to task.Status, event string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var status string
	switch err := tx.QueryRowContext(ctx, `SELECT status FROM task WHERE id = ?`, taskID).Scan(&status); {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("%w: task %s", ErrNotFound, taskID)
	case err != nil:
		return err
	}
	if !slices.Contains(from, task.Status(status)) {
		return fmt.Errorf("%w: task %s is %s", ErrStale, taskID, status)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ? WHERE id = ?`, string(to), taskID); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, taskID, s.now().UTC(), event, string(to)); err != nil {
		return err
	}
	return tx.Commit()
}
