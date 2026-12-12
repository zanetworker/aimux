package controller

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/ledger/index"
)

// An agent whose session the ledger holds shows the ledger's priced cost, each call priced on its own, with the
// floor mark when part of it was priced at the cheap end of a guess. One the ledger does not hold keeps the
// estimate its transcript gave.
func TestSessionSpend_AppliesTheLedgersCost(t *testing.T) {
	nine := int64(900)
	split := modelCall("s-proxy", meterDay, "claude-opus-5-5", "claude-opus-5-5", 2000, 0, 10, ledger.OutcomeOK)
	split.CacheWrite, split.CacheWrite1h = 1000, &nine
	unknownLifetime := modelCall("s-floor", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK)
	unknownLifetime.CacheWrite = 1000
	dir := meterLedger(t, split, unknownLifetime)

	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{
		{SessionID: "s-proxy", EstCostUSD: 99},
		{SessionID: "s-floor", EstCostUSD: 99},
		{SessionID: "s-direct", EstCostUSD: 7.5}, // talked to its provider directly: not in the ledger
		{EstCostUSD: 3},                          // no session id
	}
	s.Apply(agents)

	wantProxy := (1000*4.00 + 100*5.00 + 900*8.00 + 10*20.00) / 1e6
	if !near(agents[0].EstCostUSD, wantProxy) || !agents[0].CostFromLedger || agents[0].CostFloor {
		t.Errorf("proxy session: %+v; want %v from the ledger, not a floor", agents[0], wantProxy)
	}
	if !near(agents[1].EstCostUSD, 1000*5.00/1e6) || !agents[1].CostFloor {
		t.Errorf("unknown lifetime: %+v; want the five-minute price, marked a floor", agents[1])
	}
	if agents[2].EstCostUSD != 7.5 || agents[2].CostFromLedger || agents[3].EstCostUSD != 3 {
		t.Errorf("sessions the ledger does not hold changed: %+v %+v", agents[2], agents[3])
	}
}

// A reading that fails keeps the last good one, and no ledger at all changes nothing.
func TestSessionSpend_FailedReadKeepsTheLast(t *testing.T) {
	dir := meterLedger(t, modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	// Break the index: a folder where the database file should be.
	matches, _ := filepath.Glob(filepath.Join(dir, "index-v*.db*"))
	for _, m := range matches {
		_ = os.RemoveAll(m)
	}
	if err := os.Mkdir(filepath.Join(dir, index.Name), 0o700); err != nil {
		t.Fatal(err)
	}
	s.Refresh()
	agents := []agent.Agent{{SessionID: "s"}}
	s.Apply(agents)
	if !near(agents[0].EstCostUSD, 1000*4.00/1e6) {
		t.Errorf("after a failed read: %+v; want the last good cost", agents[0])
	}

	none := &SessionSpend{LedgerDir: filepath.Join(t.TempDir(), "no-ledger")}
	none.Refresh()
	agents = []agent.Agent{{SessionID: "s", EstCostUSD: 2}}
	none.Apply(agents)
	if agents[0].EstCostUSD != 2 || agents[0].CostFromLedger {
		t.Errorf("no ledger: %+v; want it left as it was", agents[0])
	}
}

// A nil SessionSpend (a frontend built without one) leaves the agents alone; the first Apply starts a reading.
func TestSessionSpend_NilAndFirstApply(t *testing.T) {
	var none *SessionSpend
	agents := []agent.Agent{{SessionID: "s", EstCostUSD: 1}}
	none.Apply(agents)
	if agents[0].EstCostUSD != 1 {
		t.Fatal("a nil SessionSpend changed an agent")
	}
	dir := meterLedger(t, modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK))
	s := &SessionSpend{LedgerDir: dir, TTL: time.Hour}
	s.Apply(agents) // starts a reading on the side
	deadline := time.Now().Add(5 * time.Second)
	for !agents[0].CostFromLedger && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		s.Apply(agents)
	}
	if !agents[0].CostFromLedger {
		t.Fatal("Apply never started a reading")
	}
}

// The headers' total: every agent's cost, a floor when any of them is.
func TestTotalCost(t *testing.T) {
	if usd, floor := TotalCost(nil); usd != 0 || floor {
		t.Errorf("no agents: %v %v", usd, floor)
	}
	usd, floor := TotalCost([]agent.Agent{{EstCostUSD: 1.5}, {EstCostUSD: 2}})
	if !near(usd, 3.5) || floor {
		t.Errorf("exact: %v %v", usd, floor)
	}
	for _, agents := range [][]agent.Agent{
		{{EstCostUSD: 1}, {EstCostUSD: 2, CostFloor: true}},
		{{EstCostUSD: 2, CostFloor: true}, {EstCostUSD: 1}}, // first or last, it counts
	} {
		if _, floor := TotalCost(agents); !floor {
			t.Errorf("one floor makes the total a floor: %+v", agents)
		}
	}
}

// A project's total is a floor when any of its agents' costs is.
func TestCostsByProject_CarriesTheFloor(t *testing.T) {
	got := CostsByProject([]agent.Agent{
		{Name: "b", WorkingDir: "/src/alpha", EstCostUSD: 2, CostFloor: true}, // the floor first: a later agent keeps it
		{Name: "a", WorkingDir: "/src/alpha", EstCostUSD: 1},
		{Name: "c", WorkingDir: "/src/beta", EstCostUSD: 5},
	})
	if len(got) != 2 {
		t.Fatalf("projects %+v; want two", got)
	}
	for _, p := range got {
		if want := p.CostUSD == 3; p.CostFloor != want {
			t.Errorf("project %+v: floor %v, want %v", p, p.CostFloor, want)
		}
	}
}

// A session with a call whose model has no price is a floor: that call is in no sum.
func TestSessionSpend_UnpricedCallMakesAFloor(t *testing.T) {
	dir := meterLedger(t,
		modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK),
		modelCall("s", meterDay.Add(time.Minute), "mystery-1", "mystery-1", 5000, 0, 0, ledger.OutcomeOK))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{{SessionID: "s"}}
	s.Apply(agents)
	if !agents[0].CostFloor || !near(agents[0].EstCostUSD, 1000*4.00/1e6) {
		t.Fatalf("%+v; want the priced call's cost, marked a floor", agents[0])
	}
}

// Two processes can hold one session; the ledger's cost of that session is counted once in a total.
func TestTotalCost_LedgerSessionCountedOnce(t *testing.T) {
	agents := []agent.Agent{
		{SessionID: "s", EstCostUSD: 5, CostFromLedger: true, WorkingDir: "/src/alpha"},
		{SessionID: "s", EstCostUSD: 5, CostFromLedger: true, WorkingDir: "/src/alpha"},
		{SessionID: "t", EstCostUSD: 1, WorkingDir: "/src/alpha"}, // a transcript estimate: its own figure
		{SessionID: "t", EstCostUSD: 1, WorkingDir: "/src/alpha"},
	}
	if usd, _ := TotalCost(agents); !near(usd, 5+1+1) {
		t.Errorf("total %v; want the ledger session once and each transcript estimate", usd)
	}
	if got := CostsByProject(agents); len(got) != 1 || !near(got[0].CostUSD, 7) {
		t.Errorf("projects %+v; want one at 7", got)
	}
}

// A session with a call whose final usage never came, or an answered call with no usage at all, is a floor.
func TestSessionSpend_PartialAndUnknownUsageMakeAFloor(t *testing.T) {
	partial := modelCall("p", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, "client_gone")
	partial.Partial = true
	unknown := modelCall("u", meterDay, "claude-opus-5-5", "claude-opus-5-5", 0, 0, 0, ledger.OutcomeOK)
	unknown.UsageUnknown = true
	failedUnknown := modelCall("f", meterDay, "claude-opus-5-5", "claude-opus-5-5", 0, 0, 0, "upstream_error")
	failedUnknown.UsageUnknown = true // refused before it ran: no cost, nothing missing
	s := &SessionSpend{LedgerDir: meterLedger(t, partial, unknown, failedUnknown)}
	s.Refresh()
	agents := []agent.Agent{{SessionID: "p"}, {SessionID: "u"}, {SessionID: "f"}}
	s.Apply(agents)
	if !agents[0].CostFloor || !agents[1].CostFloor || agents[2].CostFloor {
		t.Fatalf("floors %v %v %v; want partial and answered-unknown floors, a refused call not", agents[0].CostFloor, agents[1].CostFloor, agents[2].CostFloor)
	}
}

// Apply reads the ledger again once the last reading is older than the TTL, and not before.
func TestSessionSpend_ReadsAgainAfterTheTTL(t *testing.T) {
	dir := meterLedger(t, modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK))
	readAt := func(s *SessionSpend) time.Time { s.mu.Lock(); defer s.mu.Unlock(); return s.readAt }

	fresh := &SessionSpend{LedgerDir: dir, TTL: time.Hour}
	fresh.Refresh()
	first := readAt(fresh)
	fresh.Apply(nil)
	time.Sleep(50 * time.Millisecond)
	if !readAt(fresh).Equal(first) {
		t.Error("read again within the TTL")
	}

	stale := &SessionSpend{LedgerDir: dir, TTL: time.Nanosecond}
	stale.Refresh()
	first = readAt(stale)
	time.Sleep(time.Millisecond)
	stale.Apply(nil)
	deadline := time.Now().Add(5 * time.Second)
	for readAt(stale).Equal(first) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if readAt(stale).Equal(first) {
		t.Error("did not read again after the TTL")
	}
}

// An agent whose cost nothing measured makes the total and its project's total floors.
func TestTotalCost_UnknownIsAFloor(t *testing.T) {
	if _, floor := TotalCost([]agent.Agent{{EstCostUSD: 1}, {CostUnknown: true}}); !floor {
		t.Error("an unknown cost left the total exact")
	}
	got := CostsByProject([]agent.Agent{{Name: "s", WorkingDir: "/sandbox", CostUnknown: true}, {Name: "a", WorkingDir: "/src/alpha", EstCostUSD: 1}})
	for _, p := range got {
		if want := p.Project == "sandbox"; p.CostFloor != want {
			t.Errorf("project %+v: floor %v, want %v", p, p.CostFloor, want)
		}
	}
}

// When the ledger holds an agent's session its cost is known, whatever the row said before.
func TestSessionSpend_LedgerMakesTheCostKnown(t *testing.T) {
	dir := meterLedger(t, modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{{SessionID: "s", CostUnknown: true}}
	s.Apply(agents)
	if agents[0].CostUnknown || !agents[0].CostFromLedger {
		t.Errorf("agent %+v; want the ledger's cost, known", agents[0])
	}
}

// sandboxSessionLine is a session line saying the session runs in a sandbox, as the model proxy's sandbox entrance writes it.
func sandboxSessionLine(session, sandbox string, at time.Time) ledger.Line {
	return ledger.Line{Kind: ledger.KindSession, Session: session, Harness: "claude-code", Place: ledger.PlaceSandbox,
		Sandbox: sandbox, Profile: "research", At: at, Learned: ledger.LearnedSeen}
}

func opusCall(session string, at time.Time, input int64) ledger.Line {
	return modelCall(session, at, "claude-opus-5-5", "claude-opus-5-5", input, 0, 0, ledger.OutcomeOK)
}

// A sandbox row (no session of its own) shows what the ledger recorded for its sandbox since the sandbox was created:
// every call of each session that started in it at or after the row's StartTime. A session of an earlier sandbox
// of the same name, another sandbox's session and a host session are not its.
func TestSessionSpend_SandboxRowShowsItsSandboxsSpend(t *testing.T) {
	created := meterDay
	dir := meterLedger(t,
		sandboxSessionLine("old", "aimux-research", created.Add(-time.Hour)), opusCall("old", created.Add(-time.Hour), 9000),
		sandboxSessionLine("q1", "aimux-research", created.Add(time.Minute)), opusCall("q1", created.Add(time.Minute), 1000),
		opusCall("q1", created.Add(2*time.Minute), 2000),
		sandboxSessionLine("q2", "aimux-research", created.Add(time.Hour)), opusCall("q2", created.Add(time.Hour), 3000),
		sandboxSessionLine("other", "exp-triage", created.Add(time.Minute)), opusCall("other", created.Add(time.Minute), 5000),
		opusCall("host", created.Add(time.Minute), 7000))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{
		{Name: "aimux-research", SandboxName: "aimux-research", Location: "remote", StartTime: created, CostUnknown: true},
		{Name: "ops-agent", SandboxName: "ops-agent", Location: "remote", StartTime: created, CostUnknown: true},
	}
	s.Apply(agents)
	want := (1000 + 2000 + 3000) * 4.00 / 1e6
	if r := agents[0]; !near(r.EstCostUSD, want) || !r.CostFromLedger || r.CostUnknown || r.CostFloor {
		t.Errorf("aimux-research: %+v; want %v from the ledger, known, not a floor", r, want)
	}
	if r := agents[1]; r.EstCostUSD != 0 || r.CostFromLedger || !r.CostUnknown {
		t.Errorf("ops-agent (calls bypass the proxy): %+v; want it left unknown", r)
	}
}

// A sandbox row with no creation time counts every session the ledger recorded in that sandbox, and a floor in any
// of them makes the row's cost a floor.
func TestSessionSpend_SandboxRowWithoutStartTimeAndFloor(t *testing.T) {
	unpriced := modelCall("q2", meterDay.Add(time.Hour), "mystery-1", "mystery-1", 100, 0, 0, ledger.OutcomeOK)
	dir := meterLedger(t,
		sandboxSessionLine("q1", "box", meterDay), opusCall("q1", meterDay, 1000),
		sandboxSessionLine("q2", "box", meterDay.Add(time.Hour)), opusCall("q2", meterDay.Add(time.Hour), 2000), unpriced)
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{{SandboxName: "box", Location: "remote", CostUnknown: true}}
	s.Apply(agents)
	if r := agents[0]; !near(r.EstCostUSD, 3000*4.00/1e6) || !r.CostFloor || r.CostUnknown {
		t.Errorf("%+v; want every session's priced calls, marked a floor", r)
	}
}

// A sandbox the ledger knows only from before the row's creation (an earlier sandbox of the same name) stays unknown.
func TestSessionSpend_SandboxRowOnlyEarlierSessionsStaysUnknown(t *testing.T) {
	dir := meterLedger(t, sandboxSessionLine("old", "box", meterDay), opusCall("old", meterDay, 1000))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{{SandboxName: "box", Location: "remote", StartTime: meterDay.Add(time.Second), CostUnknown: true}}
	s.Apply(agents)
	if r := agents[0]; !r.CostUnknown || r.CostFromLedger || r.EstCostUSD != 0 {
		t.Errorf("%+v; want it left unknown", r)
	}
}

// A session listed as its own row is counted there and not again in its sandbox's row, so totals count it once.
func TestSessionSpend_SandboxRowLeavesOutSessionsWithTheirOwnRow(t *testing.T) {
	dir := meterLedger(t,
		sandboxSessionLine("q1", "box", meterDay), opusCall("q1", meterDay, 1000),
		sandboxSessionLine("q2", "box", meterDay), opusCall("q2", meterDay, 2000))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{
		{SandboxName: "box", Location: "remote", WorkingDir: "/sandbox", CostUnknown: true},
		{SessionID: "q2", WorkingDir: "/sandbox"},
	}
	s.Apply(agents)
	if !near(agents[0].EstCostUSD, 1000*4.00/1e6) || !near(agents[1].EstCostUSD, 2000*4.00/1e6) {
		t.Fatalf("sandbox %v, session %v; want q1 on the sandbox row and q2 on its own", agents[0].EstCostUSD, agents[1].EstCostUSD)
	}
	if usd, _ := TotalCost(agents); !near(usd, 3000*4.00/1e6) {
		t.Errorf("total %v; want each session once", usd)
	}
}

// Sandbox rows priced from the ledger have no session id: each sandbox is counted once in totals, two different
// sandboxes both count, and a sandbox listed twice counts once.
func TestTotalCost_SandboxRowsKeyedBySandbox(t *testing.T) {
	agents := []agent.Agent{
		{SandboxName: "a", WorkingDir: "/sandbox", EstCostUSD: 1, CostFromLedger: true},
		{SandboxName: "b", WorkingDir: "/sandbox", EstCostUSD: 2, CostFromLedger: true},
		{SandboxName: "b", WorkingDir: "/sandbox", EstCostUSD: 2, CostFromLedger: true},
	}
	if usd, _ := TotalCost(agents); !near(usd, 3) {
		t.Errorf("total %v; want 3", usd)
	}
	if got := CostsByProject(agents); len(got) != 1 || !near(got[0].CostUSD, 3) {
		t.Errorf("projects %+v; want one at 3", got)
	}
}

// Apply names what each ledger-priced cost is counted once by (CostKey), so a frontend summing the costs itself (the
// dashboard) counts by the same rule as TotalCost: the session, or the sandbox for a sandbox row; nothing for a cost
// the ledger did not give.
func TestSessionSpend_SetsTheCostKey(t *testing.T) {
	dir := meterLedger(t,
		sandboxSessionLine("q1", "box", meterDay), opusCall("q1", meterDay, 1000),
		opusCall("host", meterDay, 2000))
	s := &SessionSpend{LedgerDir: dir}
	s.Refresh()
	agents := []agent.Agent{
		{SandboxName: "box", Location: "remote", CostUnknown: true},
		{SandboxName: "box", Location: "remote", CostUnknown: true},
		{SessionID: "host"},
		{SessionID: "direct", EstCostUSD: 0.5},
		{SandboxName: "bypass", Location: "remote", CostUnknown: true},
	}
	s.Apply(agents)
	want := []string{"sandbox:box", "sandbox:box", "host", "", ""}
	for i, a := range agents {
		if a.CostKey != want[i] {
			t.Errorf("agent %d CostKey %q; want %q", i, a.CostKey, want[i])
		}
	}
}
