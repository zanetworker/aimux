package controller

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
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

// Cache writes are priced by the lifetime the ledger recorded. With no lifetime recorded they are priced at the
// five-minute rate, the cheaper one, and the price is a floor: the cost may be higher, never lower.
func TestCallPrice_CacheWriteLifetime(t *testing.T) {
	nine, zero := int64(900), int64(0)
	base := ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "claude-opus-5-5", InputTokens: 1000, CacheWrite: 1000}
	split, five, unknown := base, base, base
	split.CacheWrite1h, five.CacheWrite1h = &nine, &zero
	if p := CallPrice(split); !p.Priced || p.Floor || !near(p.USD, (100*5.00+900*8.00)/1e6) {
		t.Errorf("split: %+v", p)
	}
	if p := CallPrice(five); p.Floor || !near(p.USD, 1000*5.00/1e6) {
		t.Errorf("all five-minute: %+v", p)
	}
	if p := CallPrice(unknown); !p.Floor || !near(p.USD, 1000*5.00/1e6) {
		t.Errorf("unknown lifetime: %+v; want the five-minute price, marked a floor", p)
	}
	// No cache writes: nothing to guess.
	if p := CallPrice(ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "claude-opus-5-5", InputTokens: 10}); p.Floor {
		t.Errorf("no writes: %+v", p)
	}
}

// A meter row counts the calls whose price is a floor and those whose usage is partial, so the screens can say
// the figure is at least this much. A failed call's tokens are priced: they were billed.
func TestMeter_FloorPartialAndFailedCalls(t *testing.T) {
	unknownLifetime := modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK)
	unknownLifetime.CacheWrite = 1000
	cut := modelCall("s", meterDay.Add(time.Minute), "claude-opus-5-5", "claude-opus-5-5", 500, 0, 0, "client_gone")
	cut.Partial = true
	got, err := Meter(meterLedger(t, unknownLifetime, cut), MeterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	row := got.Rows[0]
	if row.PriceFloor != 1 || row.Partial != 1 || got.Total.PriceFloor != 1 || got.Total.Partial != 1 {
		t.Fatalf("row %+v; want 1 floor-priced and 1 partial call", row)
	}
	if want := (1000*5.00 + 500*4.00) / 1e6; !near(row.CostUSD, want) {
		t.Fatalf("cost %v; want %v (the cut call's input is priced)", row.CostUSD, want)
	}
}

// A one-hour count past the total (bad figures) is held to the total: no write is charged twice or below zero.
func TestCallPrice_OneHourCountHeldToTheTotal(t *testing.T) {
	over, under := int64(5000), int64(-5)
	l := ledger.Line{Kind: ledger.KindModelCall, ResponseModel: "claude-opus-5-5", InputTokens: 1000, CacheWrite: 1000, CacheWrite1h: &over}
	if p := CallPrice(l); !near(p.USD, 1000*8.00/1e6) {
		t.Errorf("one-hour past the total: %v; want all 1000 at the one-hour rate", p.USD)
	}
	l.CacheWrite1h = &under
	if p := CallPrice(l); !near(p.USD, 1000*5.00/1e6) {
		t.Errorf("negative one-hour count: %v; want all 1000 at the five-minute rate", p.USD)
	}
}

// Advisor calls are priced at the advisor model's rates and added to the executor's price; an advisor part that
// cannot be priced (a model without a price, or calls on more than one model) makes the price a floor, never free.
func TestCallPrice_Advisor(t *testing.T) {
	base := ledger.Line{ResponseModel: "claude-sonnet-5-5", InputTokens: 1000, OutputTokens: 100}
	executor := CallPrice(base)
	if !executor.Priced || executor.Floor {
		t.Fatalf("executor alone: %+v", executor)
	}
	with := base
	with.AdvisorModel, with.AdvisorCalls = "claude-opus-5-5", 1
	with.AdvisorInputTokens, with.AdvisorCacheRead, with.AdvisorCacheWrite, with.AdvisorOutputTokens = 50000, 40000, 2000, 700
	advisorOnly := cost.CalculateRequestSplit("claude-opus-5-5", 50000-40000-2000, 700, 40000, 2000, 0)
	got := CallPrice(with)
	if !got.Priced || math.Abs(got.USD-(executor.USD+advisorOnly)) > 1e-12 {
		t.Fatalf("with advisor: %+v; want %v (executor %v + advisor %v)", got, executor.USD+advisorOnly, executor.USD, advisorOnly)
	}
	if advisorOnly <= 0 {
		t.Fatal("the advisor's part should cost something")
	}
	for name, l := range map[string]ledger.Line{
		"unpriced advisor model": func() ledger.Line { l := with; l.AdvisorModel = "some-unpriced-model"; return l }(),
		"more than one model":    func() ledger.Line { l := with; l.AdvisorModel = ""; return l }(),
	} {
		p := CallPrice(l)
		if !p.Priced || !p.Floor || math.Abs(p.USD-executor.USD) > 1e-12 {
			t.Errorf("%s: %+v; want the executor's price as a floor", name, p)
		}
	}
}

// The advisor's cache writes carry no lifetime, so they are priced at the five-minute rate and the price is a floor;
// with none, a priced advisor leaves the price exact.
func TestCallPrice_AdvisorCacheWritesAreAFloor(t *testing.T) {
	l := ledger.Line{ResponseModel: "claude-sonnet-5-5", InputTokens: 1000, OutputTokens: 100,
		AdvisorModel: "claude-opus-5-5", AdvisorCalls: 1, AdvisorInputTokens: 5000, AdvisorOutputTokens: 100}
	if p := CallPrice(l); !p.Priced || p.Floor {
		t.Fatalf("no advisor cache writes: %+v; want exact", p)
	}
	l.AdvisorCacheWrite = 1
	if p := CallPrice(l); !p.Floor {
		t.Fatalf("one advisor cache write: %+v; want a floor", p)
	}
}
