package controller

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/parts"
)

// A budget's unit and state.
const (
	BudgetMoney  = "money"
	BudgetTokens = "tokens"

	BudgetOK      = "ok"
	BudgetWarn    = "warn"    // at or past the warning share
	BudgetReached = "reached" // at or past the limit
)

// BudgetState is how far one engine is into its budget this period: the spend through this engine, which the
// ledger holds (Google's or a gateway's bill can count more: traffic that did not pass the proxy).
type BudgetState struct {
	Engine      string    `json:"engine"`
	Unit        string    `json:"unit"`               // money or tokens
	Currency    string    `json:"currency,omitempty"` // money budgets
	Limit       float64   `json:"limit"`
	Spent       float64   `json:"spent"` // in the budget's currency, or tokens
	Share       float64   `json:"share"` // Spent / Limit, unrounded
	WarnAt      float64   `json:"warn_at"`
	State       string    `json:"state"` // ok, warn or reached
	Per         string    `json:"per"`
	PeriodStart time.Time `json:"period_start"`
	ResetsAt    time.Time `json:"resets_at"`
	Calls       int       `json:"calls"`
	// Floor: part of the spend was priced at the cheap end of a guess or not at all, so it may be higher.
	Floor bool `json:"floor"`
	// Incomplete: the ledger has lines missing or torn, so calls may be left out (it is then a floor too).
	Incomplete bool `json:"incomplete,omitempty"`
	// Line is BudgetLine's words for it, so a page draws it without wording of its own.
	Line string `json:"line"`
}

// Budgets is each budgeted engine's spend in its current period, read from the ledger's index: every call on the
// engine whose start falls in [PeriodStart, ResetsAt) on now's clock, every role, sessions or none. Money is
// each call's list price (CallPrice), in the budget's currency at its usd_rate. Engines come out by name.
func Budgets(ledgerDir string, budgets map[string]parts.Budget, now time.Time) ([]BudgetState, error) {
	if len(budgets) == 0 {
		return []BudgetState{}, nil
	}
	out := make([]BudgetState, 0, len(budgets))
	byEngine := map[string]*BudgetState{}
	for engine, b := range budgets {
		start, end := budgetPeriod(b.Per, now)
		st := BudgetState{Engine: engine, Per: b.Per, WarnAt: b.WarnAt, PeriodStart: start, ResetsAt: end}
		if b.Tokens > 0 {
			st.Unit, st.Limit = BudgetTokens, float64(b.Tokens)
		} else {
			st.Unit, st.Limit, st.Currency = BudgetMoney, b.Limit, b.Currency
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Engine < out[j].Engine })
	for i := range out {
		byEngine[out[i].Engine] = &out[i]
	}
	if err := addBudgetSpend(ledgerDir, budgets, byEngine); err != nil {
		return nil, err // never half-summed budgets
	}
	for i := range out {
		st := &out[i]
		st.Share = st.Spent / st.Limit
		switch {
		case st.Share >= 1:
			st.State = BudgetReached
		case st.Share >= st.WarnAt:
			st.State = BudgetWarn
		default:
			st.State = BudgetOK
		}
		st.Line = BudgetLine(*st)
	}
	return out, nil
}

// addBudgetSpend sums each engine's calls in its period. No ledger is nothing spent.
func addBudgetSpend(ledgerDir string, budgets map[string]parts.Budget, byEngine map[string]*BudgetState) error {
	ix, ok, err := openLedgerIndex(ledgerDir)
	if err != nil || !ok {
		return err
	}
	defer func() { _ = ix.Close() }()
	engines := make([]any, 0, len(byEngine))
	for engine := range byEngine {
		engines = append(engines, engine)
	}
	rows, err := ix.DB().Query(`SELECT engine, at, request_model, response_model, input_tokens, cached_tokens, cache_write_tokens,
		cache_write_1h_tokens, output_tokens, partial, usage_unknown, outcome, advisor_model, advisor_calls, advisor_input_tokens,
		advisor_cached_tokens, advisor_cache_write_tokens, advisor_output_tokens FROM model_calls
		WHERE engine IN (?`+strings.Repeat(",?", len(engines)-1)+`)`, engines...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if stats := ix.Stats(); stats.Torn > 0 || stats.Missing > 0 {
		for _, st := range byEngine {
			st.Incomplete, st.Floor = true, true
		}
	}
	for rows.Next() {
		var l ledger.Line
		var at int64
		var oneHour sql.NullInt64
		if err := rows.Scan(&l.Engine, &at, &l.RequestModel, &l.ResponseModel, &l.InputTokens, &l.CacheRead, &l.CacheWrite,
			&oneHour, &l.OutputTokens, &l.Partial, &l.UsageUnknown, &l.Outcome, &l.AdvisorModel, &l.AdvisorCalls, &l.AdvisorInputTokens,
			&l.AdvisorCacheRead, &l.AdvisorCacheWrite, &l.AdvisorOutputTokens); err != nil {
			return err
		}
		st := byEngine[l.Engine]
		started := time.UnixMilli(at)
		if st == nil || started.Before(st.PeriodStart) || !started.Before(st.ResetsAt) {
			continue
		}
		if oneHour.Valid {
			l.CacheWrite1h = &oneHour.Int64
		}
		st.Calls++
		if st.Unit == BudgetTokens {
			// The advisor runs on the same engine, so its tokens count against the same budget.
			st.Spent += float64(l.InputTokens + l.OutputTokens + l.AdvisorInputTokens + l.AdvisorOutputTokens)
			st.Floor = st.Floor || l.Partial || (l.UsageUnknown && l.Outcome == ledger.OutcomeOK)
			continue
		}
		p := CallPrice(l)
		rate := 1.0
		if b := budgets[l.Engine]; b.Currency != "" && b.Currency != "USD" {
			rate = b.USDRate
		}
		st.Spent += p.USD * rate
		st.Floor = st.Floor || p.Floor || !p.Priced || l.Partial || (l.UsageUnknown && l.Outcome == ledger.OutcomeOK)
	}
	return rows.Err()
}

// budgetPeriod is the calendar period holding now, on now's clock: a day from midnight, a week from Monday, a
// month from the 1st.
func budgetPeriod(per string, now time.Time) (start, end time.Time) {
	y, m, d := now.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch per {
	case parts.PerDay:
		return midnight, midnight.AddDate(0, 0, 1)
	case parts.PerWeek:
		monday := midnight.AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
		return monday, monday.AddDate(0, 0, 7)
	}
	first := time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
	return first, first.AddDate(0, 1, 0)
}

// BudgetHead is a budget in a few words: the engine, spent of limit, the period, the share; ≥ when the spend may
// be higher. The System overview's verdict shows it.
func BudgetHead(b BudgetState) string {
	return b.Engine + " " + budgetAmounts(b)
}

// BudgetLine says where a budget stands, in a line: what BudgetHead says, then where it warns or that it is past
// that, and when it starts again. aimux cost, aimux engine list and the System screens show it.
func BudgetLine(b BudgetState) string {
	line := b.Engine + ": " + budgetAmounts(b)
	switch b.State {
	case BudgetReached:
		line += " · reached"
	case BudgetWarn:
		line += " · past its warning"
	default:
		line += " · warns at " + budgetAmount(b, b.Limit*b.WarnAt)
	}
	return line + " · starts again " + b.ResetsAt.Local().Format("Jan 2")
}

func budgetAmounts(b BudgetState) string {
	spent := budgetAmount(b, b.Spent)
	if b.Floor {
		spent = "≥" + spent
	}
	limit := budgetAmount(b, b.Limit)
	if b.Unit == BudgetTokens {
		limit += " tokens"
	}
	period := map[string]string{parts.PerDay: "today", parts.PerWeek: "this week", parts.PerMonth: "this month"}[b.Per]
	return fmt.Sprintf("%s of %s %s (%.0f%%)", spent, limit, period, b.Share*100)
}

func budgetAmount(b BudgetState, n float64) string {
	if b.Unit == BudgetTokens {
		switch {
		case n < 1000:
			return fmt.Sprintf("%.0f", n)
		case n < 999950:
			return fmt.Sprintf("%.1fk", n/1e3)
		}
		return fmt.Sprintf("%.1fM", n/1e6)
	}
	if b.Currency == "USD" || b.Currency == "" {
		return fmt.Sprintf("$%.2f", n)
	}
	return fmt.Sprintf("%.2f %s", n, b.Currency)
}
