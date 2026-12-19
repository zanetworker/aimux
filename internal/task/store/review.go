package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zanetworker/aimux/internal/task"
)

// EventReviewed is written when a review ends, with its verdict as data.
const EventReviewed = "task.reviewed"

// Verdict is what a review concluded.
type Verdict string

const (
	VerdictApprove Verdict = "approve" // no P0 or P1 finding
	VerdictChanges Verdict = "changes" // at least one P0 or P1: the change goes back for a fix
)

// Finding is one thing a review found: P0 to P3 (P0 and P1 block), where, and what.
type Finding struct {
	Severity string `json:"severity"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Summary  string `json:"summary"`
}

func (f Finding) blocking() bool { return f.Severity == "P0" || f.Severity == "P1" }

// Review is one review of a task's branch.
type Review struct {
	Attempt  string
	Head     string // the commit reviewed
	TaskID   string
	Round    int
	Model    string
	Verdict  Verdict
	Findings []Finding
}

// Review rounds go on only while P0 or P1 findings remain: up to minRounds, and up to maxRounds while each review
// finds fewer than the one before.
const (
	minRounds = 3
	maxRounds = 5
)

// anotherRound says whether a fix may follow reviews whose blocking counts were blocking, oldest first.
func anotherRound(blocking []int) bool {
	n := len(blocking)
	if n < minRounds {
		return true
	}
	falling := true
	for i := 1; i < n; i++ {
		falling = falling && blocking[i] < blocking[i-1]
	}
	return falling && n < maxRounds
}

// EndReview ends an active review attempt with its findings and moves the task on: nothing blocking approves
// it (it waits for the owner); a P0 or P1 sends it back for a fix while rounds remain, and to the owner when
// none do. It is refused for a finding outside P0 to P3 or without a summary (ErrInvalid), an attempt that is
// not a review (ErrInvalid), and an attempt no longer active or of another generation (ErrStale).
func (s *Store) EndReview(ctx context.Context, attemptID string, generation int, head string, findings []Finding) (Review, error) {
	blocking := 0
	for _, f := range findings {
		if !slices.Contains([]string{"P0", "P1", "P2", "P3"}, f.Severity) || f.Summary == "" {
			return Review{}, fmt.Errorf("%w: a finding needs a severity from P0 to P3 and a summary", ErrInvalid)
		}
		if f.blocking() {
			blocking++
		}
	}
	data, err := json.Marshal(append([]Finding{}, findings...))
	if err != nil {
		return Review{}, err
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Review{}, err
	}
	defer func() { _ = tx.Rollback() }()
	r := Review{Attempt: attemptID, Head: head, Findings: findings}
	var step string
	var gen int
	var ended int64
	switch err := tx.QueryRowContext(ctx, `SELECT task, step, generation, ended_at, model FROM attempt WHERE id = ?`, attemptID).
		Scan(&r.TaskID, &step, &gen, &ended, &r.Model); {
	case errors.Is(err, sql.ErrNoRows):
		return Review{}, fmt.Errorf("%w: attempt %s", ErrNotFound, attemptID)
	case err != nil:
		return Review{}, err
	}
	if ended != 0 || gen != generation {
		return Review{}, fmt.Errorf("%w: attempt %s", ErrStale, attemptID)
	}
	if Step(step) != StepReview {
		return Review{}, fmt.Errorf("%w: attempt %s is a %s, not a review", ErrInvalid, attemptID, step)
	}
	counts, err := blockingCounts(ctx, tx, r.TaskID)
	if err != nil {
		return Review{}, err
	}
	counts = append(counts, blocking)
	r.Round = len(counts)
	next := task.StatusApproved
	r.Verdict = VerdictApprove
	switch {
	case blocking == 0:
	case anotherRound(counts):
		r.Verdict, next = VerdictChanges, task.StatusPending
	default:
		r.Verdict, next = VerdictChanges, task.StatusBlocked
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO review (attempt, task, round, model, verdict, findings, blocking, at, head) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		attemptID, r.TaskID, r.Round, r.Model, string(r.Verdict), string(data), blocking, now.UnixNano(), head); err != nil {
		return Review{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attempt SET ended_at = ?, end_reason = ? WHERE id = ?`, now.UnixNano(), string(EndReviewed), attemptID); err != nil {
		return Review{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ? WHERE id = ? AND status = ?`, string(next), r.TaskID, string(task.StatusClaimed)); err != nil {
		return Review{}, err
	}
	if err := addEvent(ctx, tx, r.TaskID, now, EventAttemptEnded, string(EndReviewed)); err != nil {
		return Review{}, err
	}
	if err := addEvent(ctx, tx, r.TaskID, now, EventReviewed, string(r.Verdict)); err != nil {
		return Review{}, err
	}
	return r, tx.Commit()
}

func blockingCounts(ctx context.Context, tx *sql.Tx, taskID string) ([]int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT blocking FROM review WHERE task = ? ORDER BY round`, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Reviews returns a task's reviews, first round first.
func (s *Store) Reviews(ctx context.Context, taskID string) ([]Review, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT attempt, round, model, verdict, findings, head FROM review WHERE task = ? ORDER BY round`, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Review
	for rows.Next() {
		r := Review{TaskID: taskID}
		var verdict, findings string
		if err := rows.Scan(&r.Attempt, &r.Round, &r.Model, &verdict, &findings, &r.Head); err != nil {
			return nil, err
		}
		r.Verdict = Verdict(verdict)
		if err := json.Unmarshal([]byte(findings), &r.Findings); err != nil {
			return nil, fmt.Errorf("review %s: findings: %w", r.Attempt, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AttemptRecord is one attempt as the store keeps it: its step, model and vendor, its session, the commit a fix
// left, and how it ended. LastReadyFix fills the fields up to Head.
type AttemptRecord struct {
	ID         string
	Generation int
	Model      string
	Vendor     string
	Head       string
	Step       Step
	Session    string
	EndReason  EndReason // "" while it runs
	Detail     string    // why it ended as it did, in words, when the runner said
	Started    time.Time
}

// LastReadyFix is the task's latest fix that left a ready branch; the zero AttemptRecord when none has.
func (s *Store) LastReadyFix(ctx context.Context, taskID string) (AttemptRecord, error) {
	var a AttemptRecord
	err := s.db.QueryRowContext(ctx, `SELECT id, generation, model, vendor, head FROM attempt
		WHERE task = ? AND step = ? AND end_reason = ? AND head != '' ORDER BY generation DESC LIMIT 1`,
		taskID, string(StepFix), string(EndBranchReady)).Scan(&a.ID, &a.Generation, &a.Model, &a.Vendor, &a.Head)
	if errors.Is(err, sql.ErrNoRows) {
		return AttemptRecord{}, nil
	}
	return a, err
}

// EventRetried is written when the owner puts a blocked task back in its queue.
const EventRetried = "task.retried"

// Retry puts a blocked task back where its last attempt left it waiting: a review again when that was a review of a
// fix whose vendor is known, a fix otherwise. ErrNotFound for an unknown task, ErrStale for one that is not blocked.
func (s *Store) Retry(ctx context.Context, taskID string) error {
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
	if task.Status(status) != task.StatusBlocked {
		return fmt.Errorf("%w: task %s is %s, not waiting for you", ErrStale, taskID, status)
	}
	var step string
	if err := tx.QueryRowContext(ctx, `SELECT step FROM attempt WHERE task = ? ORDER BY generation DESC LIMIT 1`, taskID).Scan(&step); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	next := task.StatusPending
	var reviewed int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM review WHERE attempt IN (SELECT id FROM attempt WHERE task = ? ORDER BY generation DESC LIMIT 1)`, taskID).Scan(&reviewed); err != nil {
		return err
	}
	if Step(step) == StepReview && reviewed == 0 {
		// The review itself was blocked: it runs again, unless the fix it would review has no known vendor (made
		// before vendors were recorded), which no review can be independent of: then the fix is made again.
		var vendor string
		err := tx.QueryRowContext(ctx, `SELECT vendor FROM attempt WHERE task = ? AND step = ? AND end_reason = ? AND head != ''
			ORDER BY generation DESC LIMIT 1`, taskID, string(StepFix), string(EndBranchReady)).Scan(&vendor)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if vendor != "" {
			next = task.StatusInProgress
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET status = ? WHERE id = ?`, string(next), taskID); err != nil {
		return err
	}
	if err := addEvent(ctx, tx, taskID, s.now().UTC(), EventRetried, string(next)); err != nil {
		return err
	}
	return tx.Commit()
}
