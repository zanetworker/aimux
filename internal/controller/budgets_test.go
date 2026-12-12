package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/ledger/index"
	"github.com/zanetworker/aimux/internal/parts"
)

func vertexCall(at time.Time, input, output int64) ledger.Line {
	l := modelCall("s", at, "vertex:claude-opus-5-5", "claude-opus-5-5", input, 0, output, ledger.OutcomeOK)
	l.Engine = "vertex"
	return l
}

// The month is counted from the 1st at local midnight: November's calls and another engine's are not in
// December's Vertex budget; a call with no session is.
func TestBudgets_MonthOnOneEngine(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, berlin)
	other := vertexCall(now.Add(-time.Hour), 1_000_000, 0)
	other.Engine = "anthropic"
	noSession := vertexCall(now.Add(-2*time.Hour), 1_000_000, 0)
	noSession.Session = ""
	dir := meterLedger(t,
		vertexCall(time.Date(2026, 12, 1, 0, 30, 0, 0, berlin), 10_000_000, 0),   // just after the month began here
		vertexCall(time.Date(2026, 11, 30, 23, 30, 0, 0, berlin), 50_000_000, 0), // November
		noSession,
		other,
	)
	got, err := Budgets(dir, map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("budgets %+v", got)
	}
	b := got[0]
	wantSpent := 11_000_000 * 4.00 / 1e6 // $44: 11M input tokens of Opus 5.5
	if b.Engine != "vertex" || b.Unit != BudgetMoney || !near(b.Spent, wantSpent) || b.Limit != 300 || b.State != BudgetOK || b.Calls != 2 {
		t.Fatalf("budget %+v; want $%v of $300, ok, 2 calls", b, wantSpent)
	}
	if !b.PeriodStart.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, berlin)) || !b.ResetsAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, berlin)) {
		t.Fatalf("period %v to %v", b.PeriodStart, b.ResetsAt)
	}
	if !near(b.Share, wantSpent/300) {
		t.Fatalf("share %v", b.Share)
	}
	if b.Line != BudgetLine(b) || !strings.HasPrefix(b.Line, "vertex: $44.00 of $300.00 this month") {
		t.Fatalf("line %q", b.Line)
	}
}

// The state follows the unrounded spend: warn from the warning share, reached from the limit.
func TestBudgets_States(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t, vertexCall(now.Add(-time.Hour), 10_000_000, 0)) // $40
	for _, c := range []struct {
		limit float64
		want  string
	}{
		{100, BudgetOK},     // 40%
		{50, BudgetWarn},    // exactly 80%
		{50.01, BudgetOK},   // just under 80%
		{40, BudgetReached}, // exactly the limit
		{30, BudgetReached},
	} {
		got, err := Budgets(dir, map[string]parts.Budget{"vertex": {Limit: c.limit, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
		if err != nil {
			t.Fatal(err)
		}
		if got[0].State != c.want {
			t.Errorf("$40 of $%v: %s, want %s", c.limit, got[0].State, c.want)
		}
	}
}

// A week starts on Monday at local midnight, a day at midnight.
func TestBudgets_WeekAndDay(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) // a Sunday
	dir := meterLedger(t,
		vertexCall(time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC), 1_000_000, 0),  // Monday of this week
		vertexCall(time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC), 1_000_000, 0), // Sunday before
		vertexCall(time.Date(2026, 12, 6, 0, 30, 0, 0, time.UTC), 1_000_000, 0),  // today
	)
	got, err := Budgets(dir, map[string]parts.Budget{
		"vertex": {Limit: 100, Currency: "USD", Per: parts.PerWeek, WarnAt: 0.8},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Calls != 2 || !got[0].PeriodStart.Equal(time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)) || !got[0].ResetsAt.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("week: %+v", got[0])
	}
	got, _ = Budgets(dir, map[string]parts.Budget{"vertex": {Limit: 100, Currency: "USD", Per: parts.PerDay, WarnAt: 0.8}}, now)
	if got[0].Calls != 1 || !got[0].ResetsAt.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("day: %+v", got[0])
	}
}

// A budget in another currency is the dollars at the owner's rate; a token budget counts input and output.
func TestBudgets_CurrencyAndTokens(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t, vertexCall(now.Add(-time.Hour), 10_000_000, 500_000)) // $40 + $10
	got, err := Budgets(dir, map[string]parts.Budget{
		"vertex": {Limit: 100, Currency: "EUR", USDRate: 0.9, Per: parts.PerMonth, WarnAt: 0.8},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if b := got[0]; b.Currency != "EUR" || !near(b.Spent, 50*0.9) {
		t.Errorf("euros: %+v; want 45 EUR", b)
	}
	got, _ = Budgets(dir, map[string]parts.Budget{"vertex": {Tokens: 20_000_000, Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if b := got[0]; b.Unit != BudgetTokens || b.Spent != 10_500_000 || b.Limit != 20_000_000 || b.State != BudgetOK {
		t.Errorf("tokens: %+v", b)
	}
}

// Spend that may be short says so: a call priced at the cheap end of a guess, or one with no price.
func TestBudgets_FloorAndNoLedger(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	guessed := vertexCall(now.Add(-time.Hour), 1000, 0)
	guessed.CacheWrite = 1000 // lifetime not recorded
	got, err := Budgets(meterLedger(t, guessed), map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if err != nil || !got[0].Floor {
		t.Fatalf("%+v %v; want a floor", got, err)
	}
	// No ledger yet: the budget is there, nothing spent.
	got, err = Budgets(t.TempDir()+"/none", map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if err != nil || len(got) != 1 || got[0].Spent != 0 || got[0].State != BudgetOK {
		t.Fatalf("no ledger: %+v %v", got, err)
	}
	// No budgets: nothing to say.
	if got, err := Budgets(t.TempDir(), nil, now); err != nil || len(got) != 0 {
		t.Fatalf("no budgets: %+v %v", got, err)
	}
}

// A call after the period's end is not in it (a reading taken earlier than a call the ledger holds).
func TestBudgets_CallAfterThePeriodIsLeftOut(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t,
		vertexCall(time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC), 1_000_000, 0),
		vertexCall(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC), 50_000_000, 0))
	got, err := Budgets(dir, map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Calls != 1 || !near(got[0].Spent, 4) {
		t.Fatalf("%+v; want November's one call, $4", got[0])
	}
}

// A ledger with lines missing or torn may be short, so every budget is a floor and says it is incomplete.
func TestBudgets_LedgerGapsMakeItIncomplete(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := meterLedger(t, vertexCall(now.Add(-time.Hour), 1_000_000, 0))
	f, err := os.OpenFile(filepath.Join(dir, "model-proxy.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the test's own ledger
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{not json}\n")
	_ = f.Close()
	got, err := Budgets(dir, map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].Incomplete || !got[0].Floor {
		t.Fatalf("%+v; want incomplete and a floor", got[0])
	}
}

// A read that fails returns no budgets, never half-summed ones.
func TestBudgets_FailedReadReturnsNone(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, index.Name), 0o700); err != nil { // a folder where the index should be
		t.Fatal(err)
	}
	got, err := Budgets(dir, map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, time.Now())
	if err == nil || got != nil {
		t.Fatalf("%+v %v; want no budgets and the error", got, err)
	}
}

// Budgets come out by engine name; a clean ledger is not incomplete.
func TestBudgets_OrderAndCleanLedger(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	got, err := Budgets(meterLedger(t, vertexCall(now.Add(-time.Hour), 1000, 0)), map[string]parts.Budget{
		"vertex":    {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8},
		"anthropic": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8},
		"codex":     {Tokens: 1000, Per: parts.PerDay, WarnAt: 0.8},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Engine != "anthropic" || got[1].Engine != "codex" || got[2].Engine != "vertex" {
		t.Fatalf("order %+v", got)
	}
	for _, b := range got {
		if b.Incomplete || b.Floor {
			t.Errorf("%s: incomplete %v, floor %v on a clean ledger", b.Engine, b.Incomplete, b.Floor)
		}
	}
}

// A refused call with no usage cost nothing and leaves the spend whole; an answered one with no usage, or one
// whose final usage never came, makes it a floor, for money and for tokens.
func TestBudgets_WhatMakesAFloor(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	mk := func(outcome string, unknown, partial bool) ledger.Line {
		l := vertexCall(now.Add(-time.Hour), 1000, 0)
		l.Outcome, l.UsageUnknown, l.Partial = outcome, unknown, partial
		return l
	}
	for _, c := range []struct {
		name  string
		line  ledger.Line
		floor bool
	}{
		{"refused, no usage", mk("upstream_error", true, false), false},
		{"answered, no usage", mk(ledger.OutcomeOK, true, false), true},
		{"partial", mk("client_gone", false, true), true},
	} {
		for _, b := range []parts.Budget{{Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}, {Tokens: 1_000_000, Per: parts.PerMonth, WarnAt: 0.8}} {
			got, err := Budgets(meterLedger(t, c.line), map[string]parts.Budget{"vertex": b}, now)
			if err != nil {
				t.Fatal(err)
			}
			if got[0].Floor != c.floor {
				t.Errorf("%s, %s budget: floor %v, want %v", c.name, got[0].Unit, got[0].Floor, c.floor)
			}
		}
	}
}

// One line says where a budget stands: spent of limit this period, the share, the warning, when it starts again;
// ≥ when the spend may be higher, and what state it is in once past the warning.
func TestBudgetLine(t *testing.T) {
	resets := time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local)
	b := BudgetState{Engine: "vertex", Unit: BudgetMoney, Currency: "USD", Limit: 300, Spent: 212.4, Share: 0.708,
		WarnAt: 0.8, State: BudgetOK, Per: "month", ResetsAt: resets}
	if got, want := BudgetLine(b), "vertex: $212.40 of $300.00 this month (71%) · warns at $240.00 · starts again Jan 1"; got != want {
		t.Errorf("ok:\n got %q\nwant %q", got, want)
	}
	b.Spent, b.Share, b.State, b.Floor = 250, 250.0/300, BudgetWarn, true
	if got := BudgetLine(b); !strings.Contains(got, "≥$250.00 of $300.00") || !strings.Contains(got, "past its warning") {
		t.Errorf("warn: %q", got)
	}
	b.Spent, b.Share, b.State = 310, 310.0/300, BudgetReached
	if got := BudgetLine(b); !strings.Contains(got, "(103%)") || !strings.Contains(got, "reached") {
		t.Errorf("reached: %q", got)
	}
	eur := BudgetState{Engine: "gw", Unit: BudgetMoney, Currency: "EUR", Limit: 100, Spent: 45, Share: 0.45, WarnAt: 0.8,
		State: BudgetOK, Per: "week", ResetsAt: resets}
	if got := BudgetLine(eur); !strings.Contains(got, "45.00 EUR of 100.00 EUR this week") {
		t.Errorf("euros: %q", got)
	}
	tokens := BudgetState{Engine: "codex", Unit: BudgetTokens, Limit: 50_000_000, Spent: 12_500_000, Share: 0.25,
		WarnAt: 0.8, State: BudgetOK, Per: "day", ResetsAt: resets}
	if got := BudgetLine(tokens); !strings.Contains(got, "12.5M of 50.0M tokens today") {
		t.Errorf("tokens: %q", got)
	}
}

// The head of the line is what the System overview's verdict shows: who, spent of limit, this period, the share.
func TestBudgetHead(t *testing.T) {
	b := BudgetState{Engine: "vertex", Unit: BudgetMoney, Currency: "USD", Limit: 300, Spent: 191.7, Share: 0.639, Per: "month", Floor: true}
	if got, want := BudgetHead(b), "vertex ≥$191.70 of $300.00 this month (64%)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Token amounts: whole below a thousand, thousands below a million (999.9k at most), millions from there.
func TestBudgetAmountTokens(t *testing.T) {
	b := BudgetState{Unit: BudgetTokens}
	for n, want := range map[float64]string{999: "999", 1000: "1.0k", 999_949: "999.9k", 999_950: "1.0M", 12_500_000: "12.5M"} {
		if got := budgetAmount(b, n); got != want {
			t.Errorf("budgetAmount(%v) = %q, want %q", n, got, want)
		}
	}
}
