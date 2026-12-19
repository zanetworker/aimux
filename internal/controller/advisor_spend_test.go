package controller

import (
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/parts"
)

// withAdvisor is a call whose answer consulted the advisor: two calls on Fable, apart from the executor's figures.
func withAdvisor(l ledger.Line) ledger.Line {
	l.AdvisorModel, l.AdvisorCalls = "claude-fable-5-2", 2
	l.AdvisorInputTokens, l.AdvisorCacheRead, l.AdvisorCacheWrite, l.AdvisorOutputTokens = 60000, 30000, 0, 1200
	return l
}

// The readers that price from the ledger's index (a session's spend, an engine's budget) count the advisor's part,
// so a session that used the advisor costs what CallPrice says, not only its executor's figures.
func TestAdvisor_PricedThroughTheIndex(t *testing.T) {
	call := withAdvisor(modelCall("s-adv", meterDay, "claude-opus-5-5", "claude-opus-5-5", 2000, 0, 10, ledger.OutcomeOK))
	want := CallPrice(call)
	executorOnly := CallPrice(modelCall("x", meterDay, "claude-opus-5-5", "claude-opus-5-5", 2000, 0, 10, ledger.OutcomeOK))
	if !(want.USD > executorOnly.USD) {
		t.Fatalf("the advisor's part should add to the price: %v vs %v", want.USD, executorOnly.USD)
	}

	s := &SessionSpend{LedgerDir: meterLedger(t, call)}
	s.Refresh()
	agents := []agent.Agent{{SessionID: "s-adv"}}
	s.Apply(agents)
	if !near(agents[0].EstCostUSD, want.USD) || !agents[0].CostFromLedger {
		t.Errorf("session spend: %+v; want %v", agents[0], want.USD)
	}

	now := meterDay.Add(time.Hour)
	vertex := withAdvisor(vertexCall(meterDay, 2000, 10))
	got, err := Budgets(meterLedger(t, vertex), map[string]parts.Budget{"vertex": {Limit: 300, Currency: "USD", Per: parts.PerMonth, WarnAt: 0.8}}, now)
	if err != nil || len(got) != 1 {
		t.Fatalf("budgets: %v %+v", err, got)
	}
	if !near(got[0].Spent, CallPrice(vertex).USD) {
		t.Errorf("budget spent %v; want %v with the advisor", got[0].Spent, CallPrice(vertex).USD)
	}
}

// aimux cost reads the ledger's files: the advisor's part is in its total, and a token budget counts the advisor's
// tokens, since they run on the same engine.
func TestAdvisor_InTheMeterAndTokenBudgets(t *testing.T) {
	call := withAdvisor(modelCall("s-adv", meterDay, "claude-opus-5-5", "claude-opus-5-5", 2000, 0, 10, ledger.OutcomeOK))
	report, err := Meter(meterLedger(t, call), MeterOptions{By: "session"})
	if err != nil {
		t.Fatal(err)
	}
	if !near(report.Total.CostUSD, CallPrice(call).USD) {
		t.Errorf("meter total %v; want %v with the advisor", report.Total.CostUSD, CallPrice(call).USD)
	}
	vertex := withAdvisor(vertexCall(meterDay, 2000, 10))
	got, err := Budgets(meterLedger(t, vertex), map[string]parts.Budget{"vertex": {Tokens: 1_000_000, Per: parts.PerMonth, WarnAt: 0.8}}, meterDay.Add(time.Hour))
	if err != nil || len(got) != 1 {
		t.Fatalf("token budget: %v %+v", err, got)
	}
	if want := float64(2000 + 10 + 60000 + 1200); got[0].Spent != want {
		t.Errorf("token budget spent %v; want %v (executor and advisor)", got[0].Spent, want)
	}
}
