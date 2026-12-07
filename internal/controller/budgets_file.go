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
	SchemaVersion int           `json:"schema_version"`
	WrittenAt     time.Time     `json:"written_at"`
	LedgerLost    bool          `json:"ledger_lost"` // the proxy's ledger is off or failed a write: calls may be missing
	Budgets       []BudgetState `json:"budgets"`
}

// WriteBudgetsFile reads the budgets at now and replaces path with them atomically (0600). A proxy that is
// losing ledger lines (lost) marks every budget incomplete. A reading that fails writes nothing, so the last good
// file stays with its written_at.
func WriteBudgetsFile(path string, read func(time.Time) ([]BudgetState, error), lost func() bool, now time.Time) error {
	budgets, err := read(now)
	if err != nil {
		return err
	}
	f := BudgetsFile{SchemaVersion: 1, WrittenAt: now, LedgerLost: lost(), Budgets: budgets}
	if f.Budgets == nil {
		f.Budgets = []BudgetState{}
	}
	if f.LedgerLost {
		for i := range f.Budgets {
			f.Budgets[i].Incomplete, f.Budgets[i].Floor = true, true
		}
	}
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

// PublishBudgets writes the budgets file now and then every interval until ctx ends. A failed reading is
// reported on stderr and leaves the last good file in place.
func PublishBudgets(ctx context.Context, read func(time.Time) ([]BudgetState, error), lost func() bool, path string, every time.Duration, stderr io.Writer) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if err := WriteBudgetsFile(path, read, lost, time.Now()); err != nil && ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "model proxy: budgets not updated: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
