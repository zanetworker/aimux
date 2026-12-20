package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/zanetworker/aimux/internal/task"
)

// EventRevised is written when the owner sends a task back for a fix with words of their own; its data is the words.
const EventRevised = "task.revised"

// Revise sends an approved task, or one waiting for the owner, back for a fix that must answer note, the owner's
// words. They are recorded as the owner's, not as a review round, so the loop's rounds and its stop rules stay the
// reviewers'. An empty note is ErrInvalid; an unknown task ErrNotFound; a task in any other state ErrStale.
func (s *Store) Revise(ctx context.Context, taskID, note string) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return fmt.Errorf("%w: say what to change", ErrInvalid)
	}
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
	switch task.Status(status) {
	case task.StatusApproved, task.StatusBlocked, task.StatusPending: // pending: a word more for the fix to come
	default:
		return fmt.Errorf("%w: task %s is %s", ErrStale, taskID, status)
	}
	if task.Status(status) == task.StatusBlocked {
		// A review that was itself blocked (its branch lost the fix it should read) is not revised: a fix sent back
		// would work without that fix. The branch is put right first.
		var step string
		var reviewed int
		if err := tx.QueryRowContext(ctx, `SELECT a.step, (SELECT COUNT(*) FROM review r WHERE r.attempt = a.id) FROM attempt a
			WHERE a.task = ? ORDER BY a.generation DESC LIMIT 1`, taskID).Scan(&step, &reviewed); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if Step(step) == StepReview && reviewed == 0 {
			return fmt.Errorf("%w: task %s's review was blocked, not a fix; see why: aimux tasks get %s", ErrStale, taskID, taskID)
		}
	}
	now := s.now().UTC()
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ? WHERE id = ?`, string(task.StatusPending), taskID); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, taskID, now, EventRevised, note); err != nil {
		return err
	}
	return tx.Commit()
}

// OwnerNotes are the owner's words (Revise) no fix has answered yet: those written after the last fix that left a
// ready branch, oldest first.
func (s *Store) OwnerNotes(ctx context.Context, taskID string) ([]string, error) {
	// By the events' order, never the clock: the last fix that left a ready branch, then the words written after it.
	var since int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM event WHERE task = ? AND kind = ? AND data = ?`,
		taskID, EventAttemptEnded, string(EndBranchReady)).Scan(&since); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM event WHERE task = ? AND kind = ? AND seq > ? ORDER BY seq`, taskID, EventRevised, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var notes []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

// AnsweredNotes is the owner's words the latest fix answered: those written after the fix before it left a ready
// branch and before it did, in order. Its review reads them, so it can check the change does what the owner asked
// as well as what the task says; words an earlier fix answered are not asked for again.
func (s *Store) AnsweredNotes(ctx context.Context, taskID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq FROM event WHERE task = ? AND kind = ? AND data = ? ORDER BY seq DESC LIMIT 2`,
		taskID, EventAttemptEnded, string(EndBranchReady))
	if err != nil {
		return nil, err
	}
	var ready []int64
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ready = append(ready, seq)
	}
	if err := rows.Err(); err != nil { // a read that stopped early is not "no ready fix"
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(ready) == 0 {
		return nil, nil
	}
	latest, before := ready[0], int64(0)
	if len(ready) == 2 {
		before = ready[1]
	}
	notes, err := s.db.QueryContext(ctx, `SELECT data FROM event WHERE task = ? AND kind = ? AND seq > ? AND seq < ? ORDER BY seq`,
		taskID, EventRevised, before, latest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = notes.Close() }()
	var out []string
	for notes.Next() {
		var n string
		if err := notes.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, notes.Err()
}
