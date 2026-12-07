package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readBudgetsFile(t *testing.T, path string) BudgetsFile {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	var f BudgetsFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// The proxy publishes the budgets for the status line: the whole reading with when it was written, readable by
// the owner alone.
func TestPublishBudgets_WritesTheReading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	read := func(time.Time) ([]BudgetState, error) {
		return []BudgetState{{Engine: "vertex", Unit: BudgetMoney, Currency: "USD", Limit: 300, Spent: 102.07, State: BudgetOK}}, nil
	}
	if err := WriteBudgetsFile(path, read, func() bool { return false }, at); err != nil {
		t.Fatal(err)
	}
	f := readBudgetsFile(t, path)
	if f.SchemaVersion != 1 || !f.WrittenAt.Equal(at) || f.LedgerLost || len(f.Budgets) != 1 || f.Budgets[0].Spent != 102.07 {
		t.Fatalf("file %+v", f)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
}

// A proxy whose ledger is off or failing writes is losing calls the files cannot show: every budget says so.
func TestPublishBudgets_LostLedgerMarksThemIncomplete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	read := func(time.Time) ([]BudgetState, error) {
		return []BudgetState{{Engine: "vertex", Limit: 300, State: BudgetOK}}, nil
	}
	if err := WriteBudgetsFile(path, read, func() bool { return true }, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := readBudgetsFile(t, path)
	if !f.LedgerLost || !f.Budgets[0].Incomplete || !f.Budgets[0].Floor {
		t.Fatalf("file %+v; want the ledger lost and the budget incomplete", f)
	}
}

// A reading that fails leaves the last good file, and its written_at, in place: a stale figure with its age, never
// a fresh $0.
func TestPublishBudgets_FailedReadKeepsTheLastFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	good := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	_ = WriteBudgetsFile(path, func(time.Time) ([]BudgetState, error) { return []BudgetState{{Engine: "vertex", Spent: 50}}, nil }, func() bool { return false }, good)
	err := WriteBudgetsFile(path, func(time.Time) ([]BudgetState, error) { return nil, errors.New("index locked") }, func() bool { return false }, good.Add(time.Hour))
	if err == nil {
		t.Fatal("a failed read said nothing")
	}
	if f := readBudgetsFile(t, path); !f.WrittenAt.Equal(good) || f.Budgets[0].Spent != 50 {
		t.Fatalf("file %+v; want the last good one", f)
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".budgets-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files left: %v", matches)
	}
}

// PublishBudgets writes at start and then every interval until it is stopped, and reports a failed reading.
func TestPublishBudgets_Loop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	ctx, cancel := context.WithCancel(context.Background())
	reads := 0
	read := func(time.Time) ([]BudgetState, error) {
		reads++
		if reads == 2 {
			return nil, errors.New("index locked")
		}
		if reads >= 3 {
			cancel()
		}
		return []BudgetState{{Engine: "vertex"}}, nil
	}
	var stderr bytes.Buffer
	done := make(chan struct{})
	go func() { PublishBudgets(ctx, read, func() bool { return false }, path, 10*time.Millisecond, &stderr); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PublishBudgets did not stop")
	}
	if reads < 3 || !strings.Contains(stderr.String(), "index locked") {
		t.Fatalf("reads %d, stderr %q", reads, stderr.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("no file written")
	}
}
