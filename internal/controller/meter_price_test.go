package controller

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// A ledger line's input is the whole prompt, cache reads and writes included; each is charged once, at its
// own rate. Measured on the owner's ledger: a Sonnet call of 85,948 input tokens, 85,946 of them cache writes.
func TestCallCost_CacheWritesAreChargedOnce(t *testing.T) {
	l := ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "claude-sonnet-5-5",
		InputTokens: 85948, CacheWrite: 85946, OutputTokens: 4}
	got, priced := CallCost(l)
	want := (2*2.00 + 85946*2.50 + 4*10.00) / 1e6 // 2 ordinary input tokens, the writes, the output
	if !priced || !near(got, want) {
		t.Fatalf("CallCost = %v, %v; want %v, true", got, priced, want)
	}
}

func TestCallCost_CacheReadsAtTheirRate(t *testing.T) {
	l := ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "claude-opus-5-5",
		InputTokens: 10000, CacheRead: 9000, OutputTokens: 100}
	got, _ := CallCost(l)
	want := (1000*4.00 + 9000*0.20 + 100*20.00) / 1e6
	if !near(got, want) {
		t.Fatalf("CallCost = %v; want %v", got, want)
	}
}

// The served model is priced; without one, the model asked for, less its engine's prefix.
func TestCallCost_WhichModelIsPriced(t *testing.T) {
	opus := (1000*4.00 + 10*20.00) / 1e6
	cases := []struct {
		name string
		line ledger.Line
	}{
		{"served with a version", ledger.Line{ResponseModel: "claude-opus-5-5@20261101"}},
		{"asked with its engine prefix", ledger.Line{RequestModel: "vertex:claude-opus-5-5", Engine: "vertex"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.line.Kind, c.line.InputTokens, c.line.OutputTokens = ledger.KindModelCall, 1000, 10
			got, priced := CallCost(c.line)
			if !priced || !near(got, opus) {
				t.Fatalf("CallCost = %v, %v; want %v, true", got, priced, opus)
			}
		})
	}
}

func TestCallCost_UnknownModelIsUnpricedNotFree(t *testing.T) {
	got, priced := CallCost(ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "mystery-1", InputTokens: 500})
	if priced || got != 0 {
		t.Fatalf("CallCost = %v, %v; want 0, false", got, priced)
	}
	// A prefix that is not the line's engine is part of the name, not stripped.
	if _, priced := CallCost(ledger.Line{Kind: ledger.KindModelCall, RequestModel: "other:claude-opus-5-5", Engine: "vertex"}); priced {
		t.Fatal("a prefix other than the line's engine was stripped")
	}
}

// Bad figures (more cached than the whole prompt) never give a negative charge.
func TestCallCost_OrdinaryInputNeverNegative(t *testing.T) {
	got, _ := CallCost(ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "claude-opus-5-5", InputTokens: 100, CacheRead: 300})
	if want := 300 * 0.20 / 1e6; !near(got, want) {
		t.Fatalf("CallCost = %v; want %v", got, want)
	}
}

// Haiku 5.5's long-prompt rate is chosen per call: two 60k calls are not one 120k prompt.
func TestMeter_LongPromptRateIsPerCall(t *testing.T) {
	dir := meterLedger(t,
		modelCall("s", meterDay, "claude-haiku-5-5", "claude-haiku-5-5", 60000, 0, 0, ledger.OutcomeOK),
		modelCall("s", meterDay.Add(time.Minute), "claude-haiku-5-5", "claude-haiku-5-5", 60000, 0, 0, ledger.OutcomeOK),
		modelCall("s", meterDay.Add(2*time.Minute), "claude-haiku-5-5", "claude-haiku-5-5", 120000, 0, 0, ledger.OutcomeOK),
	)
	got, err := Meter(dir, MeterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := (120000*0.10 + 120000*0.50) / 1e6 // two calls at the standard rate, one at the long-prompt rate
	if !near(got.Total.CostUSD, want) {
		t.Fatalf("total cost %v; want %v", got.Total.CostUSD, want)
	}
}

func TestMeter_RowsCarryCostAndUnpricedCalls(t *testing.T) {
	dir := meterLedger(t,
		modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 10, ledger.OutcomeOK),
		modelCall("s", meterDay.Add(time.Minute), "mystery-1", "mystery-1", 5000, 0, 50, ledger.OutcomeOK),
	)
	got, err := Meter(dir, MeterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := (1000*4.00 + 10*20.00) / 1e6
	if len(got.Rows) != 1 || !near(got.Rows[0].CostUSD, want) || got.Rows[0].Unpriced != 1 {
		t.Fatalf("rows %+v; want one row costing %v with 1 unpriced call", got.Rows, want)
	}
	if !near(got.Total.CostUSD, want) || got.Total.Unpriced != 1 || !slices.Equal(got.UnpricedModels, []string{"mystery-1"}) {
		t.Fatalf("total %+v, unpriced models %v", got.Total, got.UnpricedModels)
	}
}

func TestMeter_NoCallsCostNothing(t *testing.T) {
	got, err := Meter(meterLedger(t), MeterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Total.CostUSD != 0 || got.Total.Unpriced != 0 || len(got.UnpricedModels) != 0 {
		t.Fatalf("empty ledger %+v", got)
	}
}

// An answered call whose usage never arrived cost something nobody can say: the row says its cost is
// incomplete. A failed call with no figures was not answered, so it leaves the cost complete.
func TestMeter_AnsweredCallWithNoUsageMakesTheCostIncomplete(t *testing.T) {
	noUsage := func(outcome string) ledger.Line {
		l := modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 0, 0, 0, outcome)
		l.UsageUnknown = true
		return l
	}
	got, err := Meter(meterLedger(t, noUsage(ledger.OutcomeOK), noUsage(ledger.OutcomeOK), noUsage("timeout")), MeterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows[0].UsageUnknown != 2 || got.Total.UsageUnknown != 2 {
		t.Fatalf("row %+v total %+v; want 2 answered calls with unknown usage", got.Rows[0], got.Total)
	}
}
