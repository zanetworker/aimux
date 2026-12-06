package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

func costTestReport() controller.MeterReport {
	return controller.MeterReport{
		Rows: []controller.MeterRow{
			{Key: "0b61f1d5-first-session", Requests: 212, Failed: 3, InputTokens: 41200, CachedTokens: 1400000, OutputTokens: 18050, CostUSD: 3.4249,
				Models: []string{"codex:gpt-6.2-sol"}, Asked: []string{"claude-sonnet-5-5", "codex:gpt-6.2-sol"}},
			{Key: "220431f5-second-session", Requests: 5, InputTokens: 900, OutputTokens: 185, Estimated: true, Unpriced: 5,
				Models: []string{"codex:gpt-6.2-sol"}, Asked: []string{"codex:gpt-6.2-sol"}},
		},
		Total: controller.MeterRow{Requests: 217, Failed: 3, InputTokens: 42100, CachedTokens: 1400000, OutputTokens: 18235, Estimated: true, CostUSD: 3.4249, Unpriced: 5},
		UnpricedModels: []string{"mystery-1"},
	}
}

func TestCost_Table(t *testing.T) {
	var out bytes.Buffer
	if err := writeCost(&out, costTestReport(), controller.MeterBySession, "24h", false); err != nil {
		t.Fatal(err)
	}
	want := `Model calls in the last 24h

SESSION   ASKED AS           SERVED             CALLS  FAILED  IN      CACHED  OUT     COST
0b61f1d5  claude-sonnet-5-5  codex:gpt-6.2-sol  212    3       41.2k   1.4M    18.1k   $3.42
220431f5  -                  codex:gpt-6.2-sol  5      0       ~900    0       ~185    unpriced
total                                           217    3       ~42.1k  ~1.4M   ~18.2k  ≥$3.42

COST: list prices in USD; calls on a plan (ChatGPT, a Claude subscription) are not billed per token
≥ 5 calls have no price (mystery-1): COST counts the priced calls only
~ usage was estimated for some of these calls
`
	if out.String() != want {
		t.Fatalf("table:\n%s\nwant:\n%s", out.String(), want)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if len(line) > 100 {
			t.Fatalf("line of %d columns: %q", len(line), line)
		}
	}
}

// By model the key is the served model, so there is no SERVED column.
func TestCost_ByModelAndByDay(t *testing.T) {
	report := controller.MeterReport{Rows: []controller.MeterRow{{Key: "codex:gpt-6.2-sol", Requests: 2, InputTokens: 10, OutputTokens: 5, Asked: []string{"claude-haiku-5-5"}}},
		Total: controller.MeterRow{Requests: 2, InputTokens: 10, OutputTokens: 5}}
	var out bytes.Buffer
	_ = writeCost(&out, report, controller.MeterByModel, "7d", false)
	if got := out.String(); !strings.Contains(got, "MODEL              ASKED AS") || strings.Contains(got, "SERVED") || !strings.Contains(got, "claude-haiku-5-5") || !strings.Contains(got, "in the last 7d") {
		t.Fatalf("by model:\n%s", got)
	}
	// By model the engine that served each model is named, where the other views name the served models.
	report.Rows[0].Engines = []string{"codex"}
	out.Reset()
	_ = writeCost(&out, report, controller.MeterByModel, "7d", false)
	if got := out.String(); !strings.Contains(got, "ASKED AS          ENGINE  CALLS") || !strings.Contains(got, "claude-haiku-5-5  codex ") {
		t.Fatalf("by model, with engines:\n%s", got)
	}
	report.Rows[0].Engines = nil
	out.Reset()
	report.Rows[0].Key, report.Rows[0].Models = "2026-11-25", []string{"codex:gpt-6.2-sol"}
	_ = writeCost(&out, report, controller.MeterByDay, "all", false)
	if got := out.String(); !strings.Contains(got, "DAY         ASKED AS") || !strings.Contains(got, "2026-11-25") || !strings.Contains(got, "Model calls, all recorded") {
		t.Fatalf("by day:\n%s", got)
	}
}

// What the ledger could not show is said under the table.
func TestCost_NotesWhatIsMissing(t *testing.T) {
	report := costTestReport()
	report.Unmatched, report.Skipped, report.Torn, report.Incomplete = 2, 1, 1, true
	report.Gaps = map[string][]ledger.Gap{"model-proxy": {{From: 4, To: 6}, {From: 9, To: 9}}}
	var out bytes.Buffer
	_ = writeCost(&out, report, controller.MeterBySession, "24h", false)
	for _, want := range []string{
		"2 calls with no session: the (no session) row, counted in the total",
		"1 line skipped: written by another version of aimux",
		"1 line not whole",
		"4 lines missing from model-proxy (line 4 to 6, line 9)",
		"totals are incomplete",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestCost_EmptyLedgerSaysWhatToDo(t *testing.T) {
	var out bytes.Buffer
	_ = writeCost(&out, controller.MeterReport{Rows: []controller.MeterRow{}}, controller.MeterBySession, "24h", false)
	if got := out.String(); !strings.Contains(got, "No model calls recorded in the last 24h") || !strings.Contains(got, "aimux upgrade model-proxy") {
		t.Fatalf("empty ledger:\n%s", got)
	}
	// A ledger that exists and had a quiet day needs no upgrade.
	out.Reset()
	_ = writeCost(&out, controller.MeterReport{Rows: []controller.MeterRow{}, Files: 1}, controller.MeterBySession, "24h", false)
	if got := out.String(); got != "No model calls recorded in the last 24h.\n" {
		t.Fatalf("a quiet day:\n%s", got)
	}
}

func TestCost_JSONCarriesTheReport(t *testing.T) {
	var out bytes.Buffer
	if err := writeCost(&out, costTestReport(), controller.MeterBySession, "24h", true); err != nil {
		t.Fatal(err)
	}
	var got controller.MeterReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if len(got.Rows) != 2 || got.Rows[0].Key != "0b61f1d5-first-session" || got.Total.Requests != 217 {
		t.Fatalf("report %+v", got)
	}
}

func TestCostOptions(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	for since, want := range map[string]time.Time{"24h": now.Add(-24 * time.Hour), "7d": now.Add(-7 * 24 * time.Hour), "90m": now.Add(-90 * time.Minute), "all": {}} {
		opts, err := costOptions(since, "session", "", now)
		if err != nil || !opts.Since.Equal(want) {
			t.Errorf("--since %s: %v, %v; want %v", since, opts.Since, err, want)
		}
	}
	if _, err := costOptions("24h", "week", "", now); err == nil || !strings.Contains(err.Error(), "session, model, day, role, tool or subagent") {
		t.Fatalf("--by week: %v", err)
	}
	for _, bad := range []string{"soon", "-3h", "0", "99999999d"} {
		if _, err := costOptions(bad, "session", "", now); err == nil || !strings.Contains(err.Error(), "--since") {
			t.Fatalf("--since %s: %v", bad, err)
		}
	}
	if opts, _ := costOptions("24h", "day", "0b61f1d5", now); opts.By != controller.MeterByDay || opts.Session != "0b61f1d5" {
		t.Fatalf("options %+v", opts)
	}
}

func TestCostCount(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1.0k", 41200: "41.2k", 999949: "999.9k", 1400000: "1.4M", 12345678: "12.3M"} {
		if got := costCount(n); got != want {
			t.Errorf("costCount(%d) = %q, want %q", n, got, want)
		}
	}
}

// By role the rows are kinds of work.
func TestCost_ByRole(t *testing.T) {
	report := controller.MeterReport{Rows: []controller.MeterRow{
		{Key: "main", Requests: 3, InputTokens: 30, OutputTokens: 9, Models: []string{"claude-opus-5-5"}},
		{Key: "subagent", Requests: 2, InputTokens: 10, OutputTokens: 5, Models: []string{"codex:gpt-6.2-sol"}},
	}, Total: controller.MeterRow{Requests: 5, InputTokens: 40, OutputTokens: 14}}
	var out bytes.Buffer
	_ = writeCost(&out, report, controller.MeterByRole, "7d", false)
	got := out.String()
	for _, want := range []string{"ROLE ", "main", "subagent", "codex:gpt-6.2-sol"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if _, err := costOptions("7d", "role", "", time.Now()); err != nil {
		t.Errorf("--by role refused: %v", err)
	}
}

func TestCost_ByTool(t *testing.T) {
	report := controller.ToolReport{
		Rows: []controller.ToolRow{
			{Tool: "Bash", Calls: 41, Failed: 3, Timed: 40, DurationMs: 95_000},
			{Server: "slack", Tool: "search", Calls: 7, Timed: 0},
			{Tool: "", Calls: 1},
		},
		Total:       controller.ToolRow{Calls: 49, Failed: 3, Timed: 40, DurationMs: 95_000},
		NotReturned: 2, Reported: 1, Files: 2,
	}
	var out bytes.Buffer
	if err := writeToolCost(&out, report, "7d", false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"Tool calls in the last 7d",
		"TOOL         SERVER  CALLS  FAILED  TIME  TIMED",
		"Bash         -       41     3       1.6m  40 of 41",
		"search       slack   7      0       -     0 of 7",
		"(not named)  -       1      0       -     0 of 1",
		"total                49     3       1.6m  40 of 49",
		"2 calls a model asked for never came back",
		"1 call reported by a harness with no record of the call",
		"TIME sums the calls whose duration is known",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	// Nothing yet: it says why, and which command changes that.
	out.Reset()
	_ = writeToolCost(&out, controller.ToolReport{Files: 1}, "24h", false)
	if !strings.Contains(out.String(), "No tool calls recorded in the last 24h.") || !strings.Contains(out.String(), "aimux upgrade model-proxy") {
		t.Errorf("empty: %s", out.String())
	}
	out.Reset()
	_ = writeToolCost(&out, controller.ToolReport{}, "24h", true)
	var decoded controller.ToolReport
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded.Rows == nil {
		t.Errorf("JSON: %v %s", err, out.String())
	}
	if opts, err := costOptions("7d", "tool", "", time.Now()); err != nil || opts.By != controller.MeterByTool {
		t.Errorf("--by tool: %+v %v", opts, err)
	}
}

func TestCost_BySubagent(t *testing.T) {
	report := controller.SubagentReport{
		Rows: []controller.SubagentWorkRow{
			{Type: "general-purpose", Did: controller.DidGathers, Runs: 12, ModelCalls: 96, ToolCalls: 140, Tokens: 4_200_000},
			{Type: "unknown", Did: controller.DidNotRecorded, Runs: 1, ModelCalls: 2, Tokens: 900},
		},
		Total: controller.SubagentWorkRow{Runs: 13, ModelCalls: 98, ToolCalls: 140, Tokens: 4_200_900},
		Runs:  []controller.SubagentRun{}, Files: 1,
	}
	var out bytes.Buffer
	if err := writeSubagentCost(&out, report, "7d", false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Subagent runs in the last 7d",
		"KIND             DID                RUNS  MODEL CALLS  TOOL CALLS  TOKENS",
		"general-purpose  gathers            12    96           140         4.2M",
		"unknown          no tools recorded  1     2            0           900",
		"total                               13    98           140         4.2M",
		"what it used, not what it achieved",
		"unknown: nothing recorded the run's kind",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	out.Reset()
	_ = writeSubagentCost(&out, controller.SubagentReport{Rows: []controller.SubagentWorkRow{}, Runs: []controller.SubagentRun{}}, "24h", false)
	if !strings.Contains(out.String(), "No subagent runs recorded in the last 24h.") {
		t.Errorf("empty: %s", out.String())
	}
	out.Reset()
	_ = writeSubagentCost(&out, report, "7d", true)
	var decoded controller.SubagentReport
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded.Total.Runs != 13 {
		t.Errorf("JSON: %v", err)
	}
}

func TestCostMoney(t *testing.T) {
	cases := []struct {
		row  controller.MeterRow
		want string
	}{
		{controller.MeterRow{}, "$0.00"}, // no calls: nothing spent, not "unpriced"
		{controller.MeterRow{Requests: 2, CostUSD: 1.234}, "$1.23"},
		{controller.MeterRow{Requests: 2, Unpriced: 2}, "unpriced"},
		{controller.MeterRow{Requests: 2, Unpriced: 1, CostUSD: 1}, "≥$1.00"},
		{controller.MeterRow{Requests: 2, UsageUnknown: 1, CostUSD: 1}, "≥$1.00"},
		{controller.MeterRow{Requests: 2, Estimated: true, CostUSD: 1}, "~$1.00"},
		{controller.MeterRow{Requests: 2, PriceFloor: 1, CostUSD: 1}, "≥$1.00"},
		{controller.MeterRow{Requests: 2, Partial: 1, CostUSD: 1}, "≥$1.00"},
	}
	for _, c := range cases {
		if got := costMoney(c.row); got != c.want {
			t.Errorf("costMoney(%+v) = %q; want %q", c.row, got, c.want)
		}
	}
}

// A model name comes from a request; it is printed cleaned, as session keys are.
func TestCost_UnpricedModelNamesArePrintedClean(t *testing.T) {
	report := controller.MeterReport{Rows: []controller.MeterRow{{Key: "s", Requests: 1, Unpriced: 1}},
		Total: controller.MeterRow{Requests: 1, Unpriced: 1}, UnpricedModels: []string{"evil\x1b]0;title\x07"}}
	var out bytes.Buffer
	_ = writeCost(&out, report, controller.MeterBySession, "24h", false)
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Fatalf("control characters printed: %q", out.String())
	}
}

// By session, the calls with no session are a row of their own, named so.
func TestCost_NoSessionRowIsNamed(t *testing.T) {
	report := controller.MeterReport{Rows: []controller.MeterRow{{Key: "", Requests: 2}}, Total: controller.MeterRow{Requests: 2}, Unmatched: 2}
	var out bytes.Buffer
	_ = writeCost(&out, report, controller.MeterBySession, "24h", false)
	if !strings.Contains(out.String(), "\n(no session)  ") { // the row's key, not the note under the table
		t.Fatalf("no (no session) row:\n%s", out.String())
	}
}

// Calls priced at the cheap end of a guess, and calls whose final usage never came, are said under the table.
func TestCost_NotesFloorAndPartial(t *testing.T) {
	report := controller.MeterReport{Rows: []controller.MeterRow{{Key: "s", Requests: 3, CostUSD: 1, PriceFloor: 2, Partial: 1}},
		Total: controller.MeterRow{Requests: 3, CostUSD: 1, PriceFloor: 2, Partial: 1}}
	var out bytes.Buffer
	_ = writeCost(&out, report, controller.MeterBySession, "24h", false)
	for _, want := range []string{
		"≥ 2 calls wrote cache entries of unknown lifetime: priced at the five-minute rate",
		"≥ 1 call ended before its final usage: priced on what arrived",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
}
