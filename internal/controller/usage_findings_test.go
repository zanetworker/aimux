package controller

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func findingsLedger(t *testing.T, now time.Time, daysOfRecord int) string {
	t.Helper()
	var lines []ledger.Line
	n := 0
	tool := func(session, agent, name, server, outcome string, age time.Duration) {
		n++
		lines = append(lines, ledger.Line{Kind: ledger.KindToolCall, Session: session, Agent: agent, Call: fmt.Sprintf("t%d", n), At: now.Add(-age),
			ToolName: name, ToolServer: server, Outcome: outcome, Learned: ledger.LearnedSeen})
	}
	// The record starts this long ago.
	tool("s-old", ledger.AgentRoot, "Read", "", ledger.OutcomeOK, time.Duration(daysOfRecord)*24*time.Hour)
	for i := range 20 {
		outcome := ledger.OutcomeOK
		if i < 8 {
			outcome = ledger.OutcomeError
		}
		tool("s-one", ledger.AgentRoot, "Bash", "", outcome, time.Hour)
	}
	for range 30 {
		tool("s-one", ledger.AgentRoot, "Read", "", ledger.OutcomeOK, time.Hour)
	}
	tool("s-one", ledger.AgentRoot, "Edit", "", ledger.OutcomeError, time.Hour) // one failure of two calls: too few to say
	tool("s-one", ledger.AgentRoot, "Edit", "", ledger.OutcomeOK, time.Hour)
	for range 5 {
		tool("s-two", ledger.AgentRoot, "search", "slack", ledger.OutcomeOK, 2*time.Hour)
	}
	// A subagent that only gathered, and spent a lot doing it.
	lines = append(lines,
		ledger.Line{Kind: ledger.KindAgent, Session: "s-one", Agent: "a1", AgentParent: ledger.AgentRoot, AgentType: "general-purpose", At: now.Add(-time.Hour)},
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-one", Agent: "a1", Side: true, Call: "m-a1", At: now.Add(-time.Hour), InputTokens: 900_000, OutputTokens: 2000, Outcome: ledger.OutcomeOK},
		ledger.Line{Kind: ledger.KindToolCall, Session: "s-one", Agent: "a1", Call: "t-web", At: now.Add(-time.Hour), ToolName: "WebFetch", Outcome: ledger.OutcomeOK},
		// Asked for and never came back, and the agent moved on.
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-one", Agent: ledger.AgentRoot, Call: "m1", At: now.Add(-50 * time.Minute), Outcome: ledger.OutcomeOK, Asks: []string{"t-lost"}},
		ledger.Line{Kind: ledger.KindModelCall, Session: "s-one", Agent: ledger.AgentRoot, Call: "m2", At: now.Add(-40 * time.Minute), Outcome: ledger.OutcomeOK},
	)
	dir := meterLedger(t, lines...)
	// What the harness reported: Bash is where the time goes.
	collector, err := ledger.OpenWriter(dir, "collector")
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 21; i++ {
		collector.Write(ledger.Line{Kind: ledger.KindToolCall, Secondary: true, Learned: ledger.LearnedReported, Session: "s-one", Call: fmt.Sprintf("t%d", i), DurationMs: 30_000, At: now.Add(-time.Hour)})
	}
	_ = collector.Close()
	return dir
}

func usageFinding(t *testing.T, r FindingsReport, id string) *UsageFinding {
	t.Helper()
	for i := range r.Findings {
		if r.Findings[i].ID == id {
			return &r.Findings[i]
		}
	}
	return nil
}

func TestUsageFindings_SayWhatIsWorthALookAndWhatToDo(t *testing.T) {
	now := time.Date(2026, 11, 28, 20, 0, 0, 0, time.UTC)
	in := FindingsInputs{
		LedgerDir: findingsLedger(t, now, 12), Now: now, Since: now.Add(-7 * 24 * time.Hour),
		MCPServers: []string{"slack", "claude.ai Gmail", "jira"},
		Sandboxes:  []SandboxState{{Name: "ops-agent", Phase: "Ready"}, {Name: "wingman-work", Phase: "Error"}, {Name: "eng-coding", Phase: "Error"}},
		Attention:  []Attention{{Problem: "collector: build 334 is older than the CLI (377)", Fix: "aimux upgrade collector"}},
	}
	r, err := UsageFindings(in)
	if err != nil {
		t.Fatal(err)
	}
	// What can break or cost now comes first; what is only good to know, after.
	var order []string
	for _, f := range r.Findings {
		order = append(order, f.ID)
	}
	if got := strings.Join(order, ","); got != "services,sandboxes,failing-tools,not-returned,unused-servers,slow-tools,subagent-spend" {
		t.Fatalf("order %s", got)
	}
	if f := usageFinding(t, r, "failing-tools"); f.Level != FindingWarn || len(f.Rows) != 1 || f.Rows[0].Name != "Bash" || f.Rows[0].Value != "8 of 20 failed (40%)" || f.Fix != "aimux timeline s-one   (the session where Bash failed most)" {
		t.Errorf("failing tools: %+v", f)
	}
	if f := usageFinding(t, r, "slow-tools"); f.Rows[0].Name != "Bash" || f.Rows[0].Value != "10.0m over 20 calls, 30.0s each" {
		t.Errorf("slow tools: %+v", f)
	}
	// A server is called unused only against the days the record covers, and only the ones the owner configured.
	if f := usageFinding(t, r, "unused-servers"); len(f.Rows) != 2 || f.Rows[0].Name != "claude.ai Gmail" || f.Rows[1].Name != "jira" || !strings.Contains(f.Title, "12 days of sessions the ledger saw") || f.Level != FindingNote {
		t.Errorf("unused servers: %+v", f)
	}
	if f := usageFinding(t, r, "subagent-spend"); f.Level != FindingNote || f.Rows[0].Name != "general-purpose · gathers" || f.Rows[0].Value != "1 run, 902.0K tokens" {
		t.Errorf("subagent spend: %+v", f)
	}
	if f := usageFinding(t, r, "not-returned"); f.Rows[0].Name != "s-one" || f.Rows[0].Value != "1 call" {
		t.Errorf("not returned: %+v", f)
	}
	if f := usageFinding(t, r, "sandboxes"); len(f.Rows) != 2 || f.Rows[0].Name != "eng-coding" || !strings.Contains(f.Fix, "openshell sandbox get") || strings.Contains(f.Fix, "restart") {
		t.Errorf("sandboxes: %+v", f)
	}
	if f := usageFinding(t, r, "services"); f.Rows[0].Value != "aimux upgrade collector" {
		t.Errorf("services: %+v", f)
	}
}

func TestUsageFindings_SayNothingTheyCannotKnow(t *testing.T) {
	now := time.Date(2026, 11, 28, 20, 0, 0, 0, time.UTC)
	// One day of record: too little to call a server unused.
	r, err := UsageFindings(FindingsInputs{LedgerDir: findingsLedger(t, now, 1), Now: now, Since: now.Add(-7 * 24 * time.Hour), MCPServers: []string{"jira"}})
	if err != nil {
		t.Fatal(err)
	}
	if f := usageFinding(t, r, "unused-servers"); f != nil {
		t.Errorf("a server called unused after one day of record: %+v", f)
	}
	if usageFinding(t, r, "sandboxes") != nil || usageFinding(t, r, "services") != nil {
		t.Error("findings about sandboxes or services nobody gave")
	}
	// A quiet machine: no findings, and it says so by having none; no ledger at all is not an error.
	quiet, err := UsageFindings(FindingsInputs{LedgerDir: t.TempDir() + "/none", Now: now, Since: now.Add(-time.Hour)})
	if err != nil || len(quiet.Findings) != 0 || quiet.Findings == nil || quiet.Files != 0 {
		t.Errorf("no ledger: %+v %v", quiet, err)
	}
	// Outside the window nothing of the busy hour is reported.
	later, _ := UsageFindings(FindingsInputs{LedgerDir: findingsLedger(t, now, 12), Now: now.Add(48 * time.Hour), Since: now.Add(24 * time.Hour)})
	if usageFinding(t, later, "failing-tools") != nil || usageFinding(t, later, "slow-tools") != nil {
		t.Errorf("findings from outside the window: %+v", later.Findings)
	}
}

// A services row refers to the service it is about, so the overview folds it into that service's item.
func TestUsageFindings_ServicesRowsReferToTheirService(t *testing.T) {
	r, err := UsageFindings(FindingsInputs{Attention: []Attention{{Problem: "model proxy: old", Fix: "x", Service: "model-proxy", Kind: AttentionOlderBuild}, {Problem: "other: down"}}})
	if err != nil {
		t.Fatal(err)
	}
	var rows []FindingRow
	for _, f := range r.Findings {
		if f.ID == "services" {
			rows = f.Rows
		}
	}
	if len(rows) != 2 || rows[0].Ref != "service:model-proxy:older-build" || rows[1].Ref != "" {
		t.Errorf("services rows = %+v", rows)
	}
}
