package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

const budgetConfig = "parts:\n  inference-proxy:\n    enabled: true\n    engines:\n      vertex:\n        type: vertex\n        project: my-corp-ai-123\n        location: global\n"

func budgetHome(t *testing.T) (home, config string) {
	t.Helper()
	home = t.TempDir()
	config = filepath.Join(home, ".aimux", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(budgetConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, config
}

// readConfig is the test's own config file as text.
func readConfig(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- the test's own temp config file
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// aimux engine budget writes the engine's budget (per month unless said) and says where it stands.
func TestEngineBudget_SetChangeClear(t *testing.T) {
	home, config := budgetHome(t)
	out, err := engineIn(t, home, "budget", "vertex", "300")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if text := readConfig(t, config); !strings.Contains(text, "budget: {limit: 300, per: month}") {
		t.Fatalf("file:\n%s", text)
	}
	if !strings.Contains(out, "vertex: $0.00 of $300.00 this month") {
		t.Errorf("no summary:\n%s", out)
	}
	if _, err := engineIn(t, home, "budget", "vertex", "280", "--per", "week", "--currency", "EUR", "--usd-rate", "0.92", "--warn-at", "90"); err != nil {
		t.Fatal(err)
	}
	if text := readConfig(t, config); !strings.Contains(text, `budget: {limit: 280, per: week, warn_at: "90%", currency: EUR, usd_rate: "0.92"}`) {
		t.Fatalf("changed file:\n%s", text)
	}
	if _, err := engineIn(t, home, "budget", "vertex", "50M", "--tokens", "--per", "day"); err != nil {
		t.Fatal(err)
	}
	if text := readConfig(t, config); !strings.Contains(text, "budget: {tokens: 50000000, per: day}") {
		t.Fatalf("token budget file:\n%s", text)
	}
	if _, err := engineIn(t, home, "budget", "vertex", "--clear"); err != nil {
		t.Fatal(err)
	}
	if text := readConfig(t, config); strings.Contains(text, "budget:") {
		t.Fatalf("cleared, file still has it:\n%s", text)
	}
}

// What cannot be a budget is refused before the file is touched.
func TestEngineBudget_Refusals(t *testing.T) {
	home, config := budgetHome(t)
	before := readConfig(t, config)
	for name, args := range map[string][]string{
		"no amount":        {"budget", "vertex"},
		"words":            {"budget", "vertex", "lots"},
		"a year":           {"budget", "vertex", "300", "--per", "year"},
		"euros, no rate":   {"budget", "vertex", "300", "--currency", "EUR"},
		"no such engine":   {"budget", "nosuch", "300"},
		"clear and amount": {"budget", "vertex", "300", "--clear"},
	} {
		if out, err := engineIn(t, home, args...); err == nil {
			t.Errorf("%s: accepted\n%s", name, out)
		}
		if after := readConfig(t, config); after != before {
			t.Fatalf("%s changed the file", name)
		}
	}
}

// One line says where a budget stands: spent of limit this period, the share, the warning, when it starts again;
// ≥ when the spend may be higher, and what state it is in once past the warning.
func TestBudgetLine(t *testing.T) {
	resets := time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local)
	b := controller.BudgetState{Engine: "vertex", Unit: controller.BudgetMoney, Currency: "USD", Limit: 300, Spent: 212.4, Share: 0.708,
		WarnAt: 0.8, State: controller.BudgetOK, Per: "month", ResetsAt: resets}
	if got, want := budgetLine(b), "vertex: $212.40 of $300.00 this month (71%) · warns at $240.00 · starts again Jan 1"; got != want {
		t.Errorf("ok:\n got %q\nwant %q", got, want)
	}
	b.Spent, b.Share, b.State, b.Floor = 250, 250.0/300, controller.BudgetWarn, true
	if got := budgetLine(b); !strings.Contains(got, "≥$250.00 of $300.00") || !strings.Contains(got, "past its warning") {
		t.Errorf("warn: %q", got)
	}
	b.Spent, b.Share, b.State = 310, 310.0/300, controller.BudgetReached
	if got := budgetLine(b); !strings.Contains(got, "(103%)") || !strings.Contains(got, "reached") {
		t.Errorf("reached: %q", got)
	}
	eur := controller.BudgetState{Engine: "gw", Unit: controller.BudgetMoney, Currency: "EUR", Limit: 100, Spent: 45, Share: 0.45, WarnAt: 0.8,
		State: controller.BudgetOK, Per: "week", ResetsAt: resets}
	if got := budgetLine(eur); !strings.Contains(got, "45.00 EUR of 100.00 EUR this week") {
		t.Errorf("euros: %q", got)
	}
	tokens := controller.BudgetState{Engine: "codex", Unit: controller.BudgetTokens, Limit: 50_000_000, Spent: 12_500_000, Share: 0.25,
		WarnAt: 0.8, State: controller.BudgetOK, Per: "day", ResetsAt: resets}
	if got := budgetLine(tokens); !strings.Contains(got, "12.5M of 50.0M tokens today") {
		t.Errorf("tokens: %q", got)
	}
}

// aimux cost says where each budget stands above its table; the table itself is as before.
func TestCost_ShowsBudgetsAbove(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 300, per: month}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := ledger.OpenWriter(filepath.Join(home, ".aimux", "ledger"), "model-proxy")
	if err != nil {
		t.Fatal(err)
	}
	w.Write(ledger.Line{Kind: ledger.KindModelCall, Session: "s", Engine: "vertex", At: time.Now().Add(-time.Minute),
		ResponseModel: "claude-opus-5-5", InputTokens: 10_000_000, Outcome: ledger.OutcomeOK})
	_ = w.Close()
	t.Setenv("HOME", home)
	cmd := newCostCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--since", "24h"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	at := strings.Index(text, "vertex: $40.00 of $300.00 this month")
	if at < 0 || at > strings.Index(text, "SESSION") {
		t.Fatalf("want the budget line above the table:\n%s", text)
	}
}

// aimux engine list says where each budget stands under the engines, and its JSON (which the dashboard reads)
// carries them.
func TestEngineList_ShowsBudgets(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 300, per: month}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := engineIn(t, home, "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "vertex: $0.00 of $300.00 this month") {
		t.Errorf("no budget line:\n%s", out)
	}
	read, err := readEngines(t.Context(), home, "")
	if err != nil {
		t.Fatal(err)
	}
	doc := enginesDocument(read.rows, read.port, read.roles)
	budgets, ok := doc["budgets"].([]controller.BudgetState)
	if !ok || len(budgets) != 1 || budgets[0].Engine != "vertex" || budgets[0].Limit != 300 {
		t.Errorf("JSON budgets %#v", doc["budgets"])
	}
}

// The dashboard's reader serves the budgets aimux engine list shows.
func TestBudgetsReader(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 300, per: month}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := BudgetsReader(home)(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	budgets, _ := doc.(map[string]any)["budgets"].([]controller.BudgetState)
	if len(budgets) != 1 || budgets[0].Engine != "vertex" {
		t.Fatalf("doc %#v", doc)
	}
	if _, err := BudgetsReader("")(t.Context()); err == nil {
		t.Fatal("no home folder read nothing and said nothing")
	}
}

// A budget with a mistake in the file is an error, never left out as if there were none.
func TestReadBudgets_ABrokenBudgetIsAnError(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 280, per: month, currency: EUR}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readBudgets(home, time.Now()); err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("%+v %v; want an error naming the budget", got, err)
	}
}

// With no budget, aimux cost and aimux engine list print no budget lines, not even a blank one.
func TestNoBudgetNoLines(t *testing.T) {
	home, _ := budgetHome(t)
	t.Setenv("HOME", home)
	cmd := newCostCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--since", "24h"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(out.String(), "\n") || strings.Contains(out.String(), "this month") {
		t.Errorf("cost with no budget:\n%q", out.String())
	}
	list, err := engineIn(t, home, "list")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(list, "this month") || strings.Contains(list, "\n\n\n") {
		t.Errorf("engine list with no budget:\n%q", list)
	}
	// Clearing a budget that is not there is an error; so is an amount of zero.
	if _, err := engineIn(t, home, "budget", "vertex", "--clear"); err == nil {
		t.Error("clearing a budget that is not there said nothing")
	}
	if _, err := engineIn(t, home, "budget", "vertex", "0"); err == nil {
		t.Error("a zero budget was accepted")
	}
}
