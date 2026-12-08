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

// A proxy whose ledger is off or failing writes is losing calls the files cannot show: every budget whose period
// holds now says so. (Budgets always carry the period that holds the time they were read at.)
func TestPublishBudgets_LostLedgerMarksThemIncomplete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	read := func(now time.Time) ([]BudgetState, error) {
		return []BudgetState{{Engine: "vertex", Limit: 300, State: BudgetOK, PeriodStart: now.Add(-time.Hour), ResetsAt: now.Add(time.Hour)}}, nil
	}
	if err := WriteBudgetsFile(path, read, func() bool { return true }, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := readBudgetsFile(t, path)
	if !f.LedgerLost || !f.Budgets[0].Incomplete || !f.Budgets[0].Floor || !strings.Contains(f.Budgets[0].Line, "≥$0.00") {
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
	go func() { PublishBudgets(ctx, read, func() bool { return false }, func() {}, path, 10*time.Millisecond, &stderr); close(done) }()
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

func TestApplyPublishedLedgerLoss_PeriodAndErrors(t *testing.T) {
	at := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "budgets.json")
	rows := []BudgetState{{PeriodStart: at, ResetsAt: at.Add(time.Hour)}, {PeriodStart: at.Add(-time.Hour), ResetsAt: at}, {PeriodStart: at.Add(time.Hour), ResetsAt: at.Add(2 * time.Hour)}}
	if err := ApplyPublishedLedgerLoss(path, rows); err != nil || rows[0].Floor {
		t.Fatalf("no publisher: %+v, %v", rows, err)
	}
	if err := WriteBudgetsFile(path, func(time.Time) ([]BudgetState, error) { return nil, nil }, func() bool { return true }, at); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPublishedLedgerLoss(path, rows); err != nil || !rows[0].Incomplete || rows[1].Incomplete || rows[2].Incomplete {
		t.Fatalf("loss at the boundary: %+v, %v", rows, err)
	}
	for _, bad := range []string{`{"written_at":"2026-12-07T00:00:00Z","schema_version":2}`, `{"schema_version":1}`} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if err := ApplyPublishedLedgerLoss(path, rows); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if err := ApplyPublishedLedgerLoss(filepath.Dir(path), rows); err == nil {
		t.Fatal("unreadable report was ignored")
	}
	if err := ApplyPublishedLedgerLoss(filepath.Dir(path), nil); err != nil {
		t.Fatalf("no budgets should need no report: %v", err)
	}
}

// The time of the latest known loss survives every rewrite of the file,
// a restarted proxy's healthy reports included, and marks the budgets whose
// period holds it.
func TestWriteBudgetsFile_LossSurvivesHealthyRewrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	day := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	today := func(now time.Time) ([]BudgetState, error) {
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		return []BudgetState{{Engine: "vertex", Limit: 300, Unit: BudgetMoney, PeriodStart: start, ResetsAt: start.AddDate(0, 0, 1)}}, nil
	}
	lostAt := day.Add(9 * time.Hour)
	if err := WriteBudgetsFile(path, today, func() bool { return true }, lostAt); err != nil {
		t.Fatal(err)
	}
	// The proxy restarts with a working ledger later the same day.
	if err := WriteBudgetsFile(path, today, func() bool { return false }, day.Add(15*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f := readBudgetsFile(t, path)
	if f.LedgerLost || f.LedgerLostAt == nil || !f.LedgerLostAt.Equal(lostAt) {
		t.Fatalf("file %+v; want not losing now, the loss at %v kept", f, lostAt)
	}
	if !f.Budgets[0].Incomplete || !f.Budgets[0].Floor || !strings.Contains(f.Budgets[0].Line, "≥") {
		t.Fatalf("budget %+v; want today's budget still marked by this morning's loss", f.Budgets[0])
	}
	// Tomorrow the loss is in an earlier period: the new budget is exact.
	if err := WriteBudgetsFile(path, today, func() bool { return false }, day.AddDate(0, 0, 1).Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f = readBudgetsFile(t, path)
	if f.Budgets[0].Incomplete || f.Budgets[0].Floor || f.LedgerLostAt == nil || !f.LedgerLostAt.Equal(lostAt) {
		t.Fatalf("next day %+v; want an exact budget and the old loss time still recorded", f)
	}
}

// Readers judge a budget by when calls were lost, not when the report was
// written; a report from a proxy that predates ledger_lost_at falls back to
// its written_at; a report that omits ledger_lost is not taken as healthy.
func TestApplyPublishedLedgerLoss_LossTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	mon := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	tue := mon.AddDate(0, 0, 1)
	tuesday := func() []BudgetState { return []BudgetState{{Unit: BudgetMoney, Limit: 300, PeriodStart: tue, ResetsAt: tue.AddDate(0, 0, 1)}} }
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, body string
		floor      bool
	}{
		{"Monday's loss, reported Tuesday", `{"schema_version":1,"written_at":"2026-12-08T09:00:00Z","ledger_lost":false,"ledger_lost_at":"2026-12-07T22:00:00Z"}`, false},
		{"Tuesday's loss", `{"schema_version":1,"written_at":"2026-12-08T09:00:00Z","ledger_lost":false,"ledger_lost_at":"2026-12-08T08:00:00Z"}`, true},
		{"older proxy, losing now", `{"schema_version":1,"written_at":"2026-12-08T09:00:00Z","ledger_lost":true}`, true},
		{"older proxy, healthy", `{"schema_version":1,"written_at":"2026-12-08T09:00:00Z","ledger_lost":false}`, false},
	} {
		write(tc.body)
		rows := tuesday()
		if err := ApplyPublishedLedgerLoss(path, rows); err != nil || rows[0].Floor != tc.floor || rows[0].Incomplete != tc.floor {
			t.Errorf("%s: %+v, %v; want floor %v", tc.name, rows[0], err, tc.floor)
		}
	}
	for _, body := range []string{
		`{"schema_version":1,"written_at":"2026-12-08T09:00:00Z"}`,
		`{"schema_version":1,"written_at":"2026-12-08T09:00:00Z","ledger_lost":null}`,
	} {
		write(body)
		if err := ApplyPublishedLedgerLoss(path, tuesday()); err == nil {
			t.Errorf("accepted %s as a healthy report", body)
		}
	}
}

// PublishBudgets acknowledges a report only once it is written: a write that
// fails is not published, so the loss it carried is reported again.
func TestPublishBudgets_AcknowledgesOnlyWrittenReports(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "budgets.json")
	if err := os.Mkdir(path, 0o700); err != nil { // a directory where the file goes: the rename fails
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	reads, acks := 0, 0
	read := func(time.Time) ([]BudgetState, error) {
		reads++
		if reads == 2 {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
		}
		if reads >= 3 {
			cancel()
		}
		return nil, nil
	}
	var stderr bytes.Buffer
	PublishBudgets(ctx, read, func() bool { return true }, func() { acks++ }, path, time.Millisecond, &stderr)
	// Only the first write fails; every later one is acknowledged (the ticker may fire once more
	// before the cancel is seen, so count against the reads).
	if reads < 3 || acks != reads-1 || !strings.Contains(stderr.String(), "budgets not updated") {
		t.Fatalf("reads %d, acks %d, stderr %q; want every write but the failed first acknowledged", reads, acks, stderr.String())
	}
}

// A previous report that exists but cannot be read is no evidence that
// nothing was lost: the new report counts it as a loss now.
func TestWriteBudgetsFile_UnreadablePreviousIsALoss(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	read := func(now time.Time) ([]BudgetState, error) {
		return []BudgetState{{Engine: "vertex", Limit: 300, Unit: BudgetMoney, PeriodStart: now.Add(-time.Hour), ResetsAt: now.Add(time.Hour)}}, nil
	}
	if err := WriteBudgetsFile(path, read, func() bool { return false }, now); err != nil {
		t.Fatal(err)
	}
	f := readBudgetsFile(t, path)
	if f.LedgerLostAt == nil || !f.LedgerLostAt.Equal(now) || !f.Budgets[0].Floor {
		t.Fatalf("file %+v; want the unreadable history counted as a loss now", f)
	}
	// No previous report at all is no loss.
	fresh := filepath.Join(t.TempDir(), "budgets.json")
	if err := WriteBudgetsFile(fresh, read, func() bool { return false }, now); err != nil {
		t.Fatal(err)
	}
	if f := readBudgetsFile(t, fresh); f.LedgerLostAt != nil || f.Budgets[0].Floor {
		t.Fatalf("first report %+v; want no loss", f)
	}
}

// A failure that happens while the budgets are being read is not dated by
// that report's time: the report checks for losses before it reads, so the
// failure is dated by the next report, in the period it fell in.
func TestWriteBudgetsFile_FailureDuringTheReadDatedByTheNextReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "budgets.json")
	failed := false
	read := func(now time.Time) ([]BudgetState, error) {
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		failed = true // a ledger write fails while this read runs, just after midnight
		return []BudgetState{{Engine: "vertex", Limit: 300, Unit: BudgetMoney, PeriodStart: start, ResetsAt: start.AddDate(0, 0, 1)}}, nil
	}
	lost := func() bool { return failed }
	beforeMidnight := time.Date(2026, 12, 7, 23, 59, 59, 0, time.UTC)
	if err := WriteBudgetsFile(path, read, lost, beforeMidnight); err != nil {
		t.Fatal(err)
	}
	if f := readBudgetsFile(t, path); f.LedgerLostAt != nil {
		t.Fatalf("the report started before the failure dated it at %v", f.LedgerLostAt)
	}
	next := time.Date(2026, 12, 8, 0, 0, 59, 0, time.UTC)
	if err := WriteBudgetsFile(path, read, lost, next); err != nil {
		t.Fatal(err)
	}
	f := readBudgetsFile(t, path)
	if f.LedgerLostAt == nil || !f.LedgerLostAt.Equal(next) || !f.Budgets[0].Floor {
		t.Fatalf("next report %+v; want the failure dated today and today's budget a floor", f)
	}
}
