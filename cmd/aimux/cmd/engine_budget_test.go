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

// The System screens' reading carries the budgets, and says when they could not be read.
func TestSystemReader_Budgets(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 300, per: month}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := SystemReader(home, "test", "")(t.Context())
	if len(snap.Budgets) != 1 || snap.Budgets[0].Engine != "vertex" || snap.BudgetsErr != "" {
		t.Fatalf("budgets %+v, error %q", snap.Budgets, snap.BudgetsErr)
	}
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 280, per: month, currency: EUR}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if snap := SystemReader(home, "test", "")(t.Context()); snap.BudgetsErr == "" || len(snap.Budgets) != 0 {
		t.Fatalf("a broken budget: %+v, error %q", snap.Budgets, snap.BudgetsErr)
	}
}

func TestReadBudgets_PublishedLedgerLoss(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 300, per: day}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(home, ".aimux", "budgets.json")
	for _, tc := range []struct {
		name        string
		when        time.Time
		lost, floor bool
	}{
		{"prior period", at.Add(-time.Nanosecond), true, false},
		{"healthy", at, false, false},
		{"loss at period start", at, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The age and contents of the old rows must not replace the live config and ledger.
			err := controller.WriteBudgetsFile(path, func(time.Time) ([]controller.BudgetState, error) {
				return []controller.BudgetState{{Engine: "old", Spent: 20}}, nil
			}, func() bool { return tc.lost }, tc.when)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := readBudgets(home, at.Add(time.Hour))
			if err != nil || len(rows) != 1 {
				t.Fatalf("rows=%v err=%v", rows, err)
			}
			b := rows[0]
			if b.Floor != tc.floor || b.Incomplete != tc.floor || strings.Contains(b.Line, "≥$0.00") != tc.floor || b.Spent != 0 || b.Engine != "vertex" || b.Limit != 300 {
				t.Fatalf("budget = %+v, want live vertex budget, floor %v", b, tc.floor)
			}
		})
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBudgets(home, at); err == nil {
		t.Fatal("malformed loss report presented as complete")
	}
}

// When the budget is saved but where it stands cannot be read, the command
// says the budget was saved before it reports why the reading failed.
func TestEngineBudget_SavedEvenWhenTheReadingFails(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(filepath.Join(home, ".aimux", "budgets.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := engineIn(t, home, "budget", "vertex", "300")
	if err == nil || !strings.Contains(err.Error(), "budgets.json") {
		t.Fatalf("err %v; want the reading's error named", err)
	}
	if !strings.Contains(out, "vertex: budget saved") {
		t.Errorf("output %q; want it to say the budget was saved", out)
	}
	if text := readConfig(t, config); !strings.Contains(text, "budget: {limit: 300, per: month}") {
		t.Errorf("file:\n%s", text)
	}
}

// The dashboard's engines document says when the budgets could not be read, so a page can tell that from none.
func TestEnginesReader_SaysBudgetsUnread(t *testing.T) {
	home, config := budgetHome(t)
	if err := os.WriteFile(config, []byte(budgetConfig+"        budget: {limit: 300, per: month}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := EnginesReader(home, "")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if m := doc.(map[string]any); m["budgets_error"] != nil || len(m["budgets"].([]controller.BudgetState)) != 1 {
		t.Fatalf("a readable budget: %v, %v", m["budgets"], m["budgets_error"])
	}
	// A ledger that cannot be read: the engines still list, and the document says the budgets are unread.
	// (A budget with a mistake fails the whole file, so the engines' error says it.)
	ledger := filepath.Join(home, ".aimux", "ledger")
	if err := os.RemoveAll(ledger); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledger, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err = EnginesReader(home, "")(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if m := doc.(map[string]any); m["budgets_error"] == nil || len(m["budgets"].([]controller.BudgetState)) != 0 {
		t.Fatalf("an unreadable budget: %v, %v", m["budgets"], m["budgets_error"])
	}
}
