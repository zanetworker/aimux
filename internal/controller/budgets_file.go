package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// BudgetsFile is ~/.aimux/budgets.json, which the status line (claude-hud) reads: every budget as
// controller.Budgets reads it, when it was written, and whether the proxy is losing calls its ledger should hold.
type BudgetsFile struct {
	SchemaVersion int       `json:"schema_version"`
	WrittenAt     time.Time `json:"written_at"`
	LedgerLost    bool      `json:"ledger_lost"` // since the last report the proxy had no ledger or a write failed
	// LedgerLostAt is the latest time calls are known to have been lost. Every rewrite carries it forward, a
	// restarted proxy's healthy reports included, so a budget whose period holds it stays a floor until it resets.
	LedgerLostAt *time.Time    `json:"ledger_lost_at,omitempty"`
	Budgets      []BudgetState `json:"budgets"`
}

// lossReport is what a reader needs from a budgets file: when calls were last lost, if ever.
type lossReport struct {
	SchemaVersion int        `json:"schema_version"`
	WrittenAt     time.Time  `json:"written_at"`
	LedgerLost    *bool      `json:"ledger_lost"` // a pointer, so a report without it is not taken as healthy
	LedgerLostAt  *time.Time `json:"ledger_lost_at"`
}

// readLossReport reads path and returns when calls were last lost (nil: never), or an error for a file that
// cannot say. A report from a proxy that predates ledger_lost_at dates a loss by when it was written.
func readLossReport(path string) (*time.Time, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the installed proxy's budgets file
	if err != nil {
		return nil, fmt.Errorf("read budget loss report: %w", err)
	}
	var r lossReport
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("read budget loss report %s: %w", path, err)
	}
	if r.SchemaVersion != 1 || r.WrittenAt.IsZero() || r.LedgerLost == nil {
		return nil, fmt.Errorf("invalid budget loss report %s: expected schema 1, written_at and ledger_lost", path)
	}
	switch {
	case r.LedgerLostAt != nil:
		return r.LedgerLostAt, nil
	case *r.LedgerLost:
		return &r.WrittenAt, nil
	}
	return nil, nil
}

// markLossAt marks every budget whose period holds at as incomplete and a floor.
func markLossAt(budgets []BudgetState, at *time.Time) {
	if at == nil {
		return
	}
	for i := range budgets {
		if b := &budgets[i]; !at.Before(b.PeriodStart) && at.Before(b.ResetsAt) {
			b.markLedgerLoss()
		}
	}
}

func (b *BudgetState) markLedgerLoss() {
	b.Incomplete, b.Floor = true, true
	b.Line = BudgetLine(*b)
}

// ApplyPublishedLedgerLoss marks the live readings whose period holds the latest loss the installed proxy
// reported. A machine without a publisher has no extra evidence. Spend and limits never come from the report.
func ApplyPublishedLedgerLoss(path string, budgets []BudgetState) error {
	if len(budgets) == 0 {
		return nil
	}
	at, err := readLossReport(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	markLossAt(budgets, at)
	return nil
}

// WriteBudgetsFile reads the budgets at now and replaces path with them atomically (0600). lost says the proxy
// lost calls since the last report; then now is the latest loss, else the last file's loss carries forward (a
// last file that exists but cannot be read counts as a loss now). Budgets whose period holds the latest loss are marked incomplete. A
// reading that fails writes nothing, so the last good file stays with its written_at.
func WriteBudgetsFile(path string, read func(time.Time) ([]BudgetState, error), lost func() bool, now time.Time) error {
	// Losses are checked before the read: one that happens while it runs is dated by the next report, in
	// the period it fell in, rather than by now, which may be the period before.
	lostNow := lost()
	budgets, err := read(now)
	if err != nil {
		return err
	}
	f := BudgetsFile{SchemaVersion: 1, WrittenAt: now, LedgerLost: lostNow, Budgets: budgets}
	if f.Budgets == nil {
		f.Budgets = []BudgetState{}
	}
	switch previous, err := readLossReport(path); {
	case f.LedgerLost:
		f.LedgerLostAt = &now
	case err == nil, errors.Is(err, os.ErrNotExist):
		f.LedgerLostAt = previous
	default:
		// A report that exists but cannot be read may have held a loss: count one now rather than drop it.
		f.LedgerLostAt = &now
	}
	markLossAt(f.Budgets, f.LedgerLostAt)
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the budgets: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".budgets-*.json")
	if err != nil {
		return fmt.Errorf("write the budgets: %w", err)
	}
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write the budgets: %w", errors.Join(werr, cerr))
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// PublishBudgets writes the budgets file now and then every interval until ctx ends. published is called after
// each file written, so a loss is acknowledged only once a report shows it. A failed reading or write is reported
// on stderr and leaves the last good file in place.
func PublishBudgets(ctx context.Context, read func(time.Time) ([]BudgetState, error), lost func() bool, published func(), path string, every time.Duration, stderr io.Writer) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := WriteBudgetsFile(path, read, lost, time.Now()); err == nil {
			published()
		} else if ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "model proxy: budgets not updated: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
