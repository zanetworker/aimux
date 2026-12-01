package controller

import (
	"strings"
	"testing"
	"time"
)

func overviewSnapshot() SystemSnapshot {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	yes := true
	return SystemSnapshot{
		At: at,
		Services: StatusOverview{CLIBuild: "v0.14.0-457", Services: []ServiceStatus{
			{Name: "model proxy", State: ServiceOK, Build: "v0.14.0-457"},
			{Name: "mcp proxy", State: ServiceOK, Build: "v0.14.0-457"},
			{Name: "collector", State: ServiceOK, Build: "v0.14.0-457"},
		}},
		Doctor: ProxyReport{Port: 7385, Findings: []ProxyFinding{
			{ID: "health", Level: FindingOK, Detail: "answers"},
			{ID: "served", Level: FindingOK, Detail: "history; none since the running proxy started"},
		}, Allowance: []string{"Claude allowance: 4% of the week used, starts again in 6d15h (seen 0m ago)"}},
		Engines: []EngineRow{{Name: "codex", On: true, Stated: true, Running: &yes}, {Name: "anthropic", On: true, Stated: true, Running: &yes}},
		Roles:   []RoleRow{{Role: "main"}},
		Subagents: []SubagentRow{{Name: "code-reviewer"}, {Name: "test-engineer"}},
		Meter: MeterReport{Files: 3, Rows: []MeterRow{
			{Key: "main", Requests: 180, Failed: 2},
			{Key: "subagent", Requests: 36, Failed: 1},
		}},
		MeterSince: at.Add(-24 * time.Hour),
		Findings: FindingsReport{Since: at.Add(-7 * 24 * time.Hour), Files: 3, Findings: []UsageFinding{
			{ID: "sandboxes", Level: FindingWarn, Title: "3 sandboxes are in Error", Fix: "openshell sandbox get <name>",
				Rows: []FindingRow{{Name: "eng-coding", Value: "in Error"}}},
			{ID: "failing-tools", Level: FindingWarn, Title: "2 tools fail often", Session: "0fd19e22-3d75-4a7e-9c1f-111111111111",
				Fix: "aimux timeline 0fd19e22"},
			{ID: "slow-tools", Level: FindingNote, Title: "where tool time goes"},
		}},
	}
}

// The overview answers "does anything need me" in one screen: a verdict, the items that need the owner with
// where their details are, and a line per page, each with the window its figures cover.
func TestSystemOverview(t *testing.T) {
	o := SystemOverview(overviewSnapshot())

	verdict := strings.Join(o.Verdict, " · ")
	for _, want := range []string{"3 services ok", "2 need you", "Claude allowance: 4% of the week used"} {
		if !strings.Contains(verdict, want) {
			t.Errorf("verdict %q lacks %q", verdict, want)
		}
	}
	if strings.Contains(verdict, "seen 0m ago") {
		t.Errorf("verdict carries the allowance's age: %q", verdict)
	}
	if o.Level != FindingWarn {
		t.Errorf("level %q, want warn", o.Level)
	}

	// Only what needs the owner: the two warnings, not the note, and not the history the doctor calls ok.
	if len(o.NeedsYou) != 2 {
		t.Fatalf("needs you: %+v", o.NeedsYou)
	}
	if o.NeedsYou[0].Page != PageFindings || o.NeedsYou[1].Session != "0fd19e22-3d75-4a7e-9c1f-111111111111" {
		t.Errorf("needs you items: %+v", o.NeedsYou)
	}

	// One line per page, keyed 1 to 6 in a fixed order, each saying what it covers.
	var ids []string
	for i, p := range o.Pages {
		ids = append(ids, p.ID)
		if want := string(rune('1' + i)); p.Key != want {
			t.Errorf("page %s key %q, want %q", p.ID, p.Key, want)
		}
		if p.Line == "" || p.Window == "" {
			t.Errorf("page %s has no line or no window: %+v", p.ID, p)
		}
	}
	if got := strings.Join(ids, " "); got != "findings services proxy engines calls machine" {
		t.Errorf("pages %q", got)
	}
	page := func(id string) OverviewPage {
		for _, p := range o.Pages {
			if p.ID == id {
				return p
			}
		}
		t.Fatalf("no page %s", id)
		return OverviewPage{}
	}
	if p := page(PageFindings); p.Window != "last 7 days" || p.Level != FindingWarn {
		t.Errorf("findings page %+v", p)
	}
	if p := page(PageCalls); p.Window != "last 24h" || !strings.Contains(p.Line, "216 calls") || !strings.Contains(p.Line, "3 failed") {
		t.Errorf("calls page %+v", p)
	}
	if p := page(PageEngines); !strings.Contains(p.Line, "codex, anthropic on") {
		t.Errorf("engines page %+v", p)
	}
	if p := page(PageProxy); p.Level != FindingOK {
		t.Errorf("proxy page warns about history: %+v", p)
	}
	if p := page(PageMachine); !strings.Contains(p.Line, "3 sandboxes are in Error") {
		t.Errorf("machine page %+v", p)
	}
}

// A service that is down is said first, and makes the whole verdict a failure.
func TestSystemOverview_ServiceDown(t *testing.T) {
	s := overviewSnapshot()
	s.Services.Services[2] = ServiceStatus{Name: "collector", State: ServiceDown, Reason: "does not answer",
		Attention: []Attention{{Problem: "does not answer", Fix: "aimux setup --apply"}}}
	o := SystemOverview(s)
	if o.Level != FindingFail || !strings.Contains(strings.Join(o.Verdict, " "), "1 of 3 services down") {
		t.Errorf("verdict %v level %q", o.Verdict, o.Level)
	}
	if len(o.NeedsYou) == 0 || o.NeedsYou[0].Level != FindingFail || !strings.Contains(o.NeedsYou[0].Text, "collector") {
		t.Errorf("first item %+v", o.NeedsYou)
	}
}

// A part that could not be read says so on its line, and an empty machine says nothing needs the owner.
func TestSystemOverview_UnreadAndQuiet(t *testing.T) {
	s := SystemSnapshot{At: time.Now(), MeterErr: "the ledger could not be opened", FindingsErr: "no index"}
	o := SystemOverview(s)
	if len(o.NeedsYou) != 0 || o.Level == FindingFail {
		t.Errorf("an empty machine needs nothing: %+v", o)
	}
	for _, p := range o.Pages {
		if p.ID == PageCalls && !strings.Contains(p.Line, "could not be read") {
			t.Errorf("calls page %+v", p)
		}
	}
}

// A Model calls page that could not be read warns, as every other unread page does.
func TestSystemOverview_UnreadCallsWarn(t *testing.T) {
	o := SystemOverview(SystemSnapshot{At: time.Now(), MeterErr: "the ledger could not be opened"})
	for _, p := range o.Pages {
		if p.ID == PageCalls && p.Level != FindingWarn {
			t.Errorf("unread calls page level %q, want warn", p.Level)
		}
	}
	if o := SystemOverview(SystemSnapshot{At: time.Now()}); o.Pages[4].Level != FindingOK {
		t.Errorf("an empty ledger is not a warning: %+v", o.Pages[4])
	}
}
