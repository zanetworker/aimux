package controller

import (
	"github.com/zanetworker/aimux/internal/evals"
	"slices"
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
		Engines:   []EngineRow{{Name: "codex", On: true, Stated: true, Running: &yes}, {Name: "anthropic", On: true, Stated: true, Running: &yes}},
		Roles:     []RoleRow{{Role: "main"}},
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
	// A sandbox in Error is an item of its own, on the Machine page where sandboxes are listed.
	if o.NeedsYou[0].Page != PageMachine || o.NeedsYou[1].Session != "0fd19e22-3d75-4a7e-9c1f-111111111111" {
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
	if got := strings.Join(ids, " "); got != "findings services proxy engines calls machine evals" {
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

// Each problem is one item with one ID (service:<id>[:<kind>], proxy:<check>, <finding>[:<row>]), wherever it
// was seen: a stale model proxy is the service's own
// attention, the proxy doctor's build check and a row of the services finding, and shows once, owned by
// the service, with the other two as its evidence. A sandbox in Error is an item of its own.
func TestSystemOverview_OneItemPerProblem(t *testing.T) {
	s := overviewSnapshot()
	s.Services.Services = []ServiceStatus{
		{ID: "model-proxy", Name: "model proxy", State: ServiceOK, Build: "v0.14.0-450",
			Attention: []Attention{{Problem: "build 450 is older than the CLI (457)", Fix: "aimux upgrade model-proxy", Kind: AttentionOlderBuild}}},
		{ID: "collector", Name: "collector", State: ServiceOK,
			Attention: []Attention{{Problem: "its job is still named com.azaalouk.aimux-collect", Fix: "aimux setup --apply", Kind: AttentionFormerLabel}}},
	}
	s.Doctor.Findings = []ProxyFinding{
		{ID: "build", Level: FindingWarn, Detail: "its build 450 is older than the CLI (457), so it lacks what was fixed since", Fix: "aimux upgrade model-proxy"},
		{ID: "served", Level: FindingWarn, Detail: "3 calls answered by another model"},
	}
	s.Findings.Findings = []UsageFinding{
		{ID: "services", Level: FindingWarn, Title: "2 services need attention", Rows: []FindingRow{
			{Name: "model proxy: build 450 is older than the CLI (457)", Value: "aimux upgrade model-proxy", Ref: "service:model-proxy:older-build"},
			{Name: "collector: its job is still named com.azaalouk.aimux-collect", Value: "aimux setup --apply", Ref: "service:collector:former-label"},
		}},
		{ID: "sandboxes", Level: FindingWarn, Title: "2 sandboxes are in Error", Fix: "openshell sandbox get <name>",
			Rows: []FindingRow{{Name: "dev-1", Value: "in Error"}, {Name: "dev-2", Value: "in Error"}}},
		{ID: "failing-tools", Level: FindingWarn, Title: "2 tools fail often", Fix: "aimux timeline 0fd19e22"},
	}
	o := SystemOverview(s)

	byID := map[string]NeedsYou{}
	var ids []string
	for _, n := range o.NeedsYou {
		if _, dup := byID[n.ID]; dup {
			t.Errorf("two items with ID %q", n.ID)
		}
		byID[n.ID] = n
		ids = append(ids, n.ID)
	}
	want := []string{"service:model-proxy:older-build", "service:collector:former-label", "proxy:served", "sandboxes:dev-1", "sandboxes:dev-2", "failing-tools"}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Fatalf("item IDs %v, want %v", ids, want)
	}
	stale := byID["service:model-proxy:older-build"]
	if stale.Text != "model proxy: build 450 is older than the CLI (457)" || stale.Kind != AttentionOlderBuild || stale.Service != "model-proxy" {
		t.Errorf("stale proxy item = %+v; want the service's own words, kind and service", stale)
	}
	if len(stale.Evidence) != 2 || !strings.Contains(stale.Evidence[0], "its build 450") || !strings.Contains(stale.Evidence[1], "older than the CLI") {
		t.Errorf("stale proxy evidence = %q; want the doctor's check and the services row", stale.Evidence)
	}
	if c := byID["service:collector:former-label"]; c.Kind != AttentionFormerLabel || c.Service != "collector" || len(c.Evidence) != 1 {
		t.Errorf("collector item = %+v", c)
	}
	if d := byID["sandboxes:dev-1"]; d.Text != "sandbox dev-1 is in Error" || d.Row != "dev-1" || d.Page != PageMachine || d.Kind != AttentionSandboxError {
		t.Errorf("sandbox item = %+v; want its own sentence, its row and the Machine page", d)
	}
	if n := byID["proxy:served"]; n.Page != PageProxy {
		t.Errorf("doctor item = %+v", n)
	}
}

// A service with no ID (an older reader) still gets a stable item ID from its name.
func TestSystemOverview_ServiceWithoutIDUsesItsName(t *testing.T) {
	s := overviewSnapshot()
	s.Services.Services = []ServiceStatus{{Name: "tool gateway", State: ServiceDown, Attention: []Attention{{Problem: "not running"}}}}
	s.Findings.Findings = nil
	o := SystemOverview(s)
	if len(o.NeedsYou) != 1 || o.NeedsYou[0].ID != "service:tool gateway:not-running" || o.NeedsYou[0].Level != FindingFail {
		t.Errorf("items = %+v", o.NeedsYou)
	}
}

// Two problems of one service are two items; a services row no other source owns is an item of its own.
func TestSystemOverview_DistinctProblemsStayDistinct(t *testing.T) {
	s := overviewSnapshot()
	s.Services.Services = []ServiceStatus{{ID: "model-proxy", Name: "model proxy", State: ServiceDegraded,
		Attention: []Attention{{Problem: "degraded"}, {Problem: "the ledger is off"}}}}
	s.Findings.Findings = []UsageFinding{{ID: "services", Level: FindingWarn, Title: "1 service needs attention",
		Rows: []FindingRow{{Name: "elsewhere: down", Value: "fix it"}}}}
	var ids []string
	for _, n := range SystemOverview(s).NeedsYou {
		ids = append(ids, n.ID)
	}
	want := []string{"service:model-proxy:degraded", "service:model-proxy:the-ledger-is-off", "services:elsewhere: down"}
	if strings.Join(ids, " | ") != strings.Join(want, " | ") {
		t.Errorf("item IDs:\n got  %v\n want %v", ids, want)
	}
}

// A budget is seen on the overview: its head in the verdict, a mention on the Engines line, and an item that
// needs the owner once it is past its warning (red at its limit).
func TestSystemOverview_Budgets(t *testing.T) {
	resets := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	b := BudgetState{Engine: "vertex", Unit: BudgetMoney, Currency: "USD", Limit: 300, Spent: 191.7, Share: 0.639, WarnAt: 0.8,
		State: BudgetOK, Per: "month", PeriodStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), ResetsAt: resets}
	s := overviewSnapshot()
	s.Budgets = []BudgetState{b}
	o := SystemOverview(s)
	if !slices.Contains(o.Verdict, "vertex $191.70 of $300.00 this month (64%)") {
		t.Errorf("verdict %q", o.Verdict)
	}
	engines := o.Pages[slices.IndexFunc(o.Pages, func(p OverviewPage) bool { return p.ID == PageEngines })]
	if !strings.Contains(engines.Line, "vertex 64% of its budget") || strings.Contains(engines.Line, "≥") {
		t.Errorf("engines line %q", engines.Line)
	}
	floor := b
	floor.Floor = true
	s.Budgets = []BudgetState{floor}
	if o := SystemOverview(s); !strings.Contains(o.Pages[slices.IndexFunc(o.Pages, func(p OverviewPage) bool { return p.ID == PageEngines })].Line, "vertex ≥64% of its budget") {
		t.Errorf("a floor is not marked on the engines line")
	}
	s.Budgets = []BudgetState{b}
	if slices.ContainsFunc(o.NeedsYou, func(n NeedsYou) bool { return strings.HasPrefix(n.ID, "budget:") }) {
		t.Errorf("a budget under its warning needs nobody: %+v", o.NeedsYou)
	}
	for _, c := range []struct {
		state, level string
	}{{BudgetWarn, FindingWarn}, {BudgetReached, FindingFail}} {
		b.State = c.state
		s.Budgets = []BudgetState{b}
		o = SystemOverview(s)
		at := slices.IndexFunc(o.NeedsYou, func(n NeedsYou) bool { return n.ID == "budget:vertex" })
		if at < 0 || o.NeedsYou[at].Level != c.level || o.NeedsYou[at].Page != PageEngines || !strings.Contains(o.NeedsYou[at].Text, "vertex") {
			t.Errorf("%s: needs you %+v", c.state, o.NeedsYou)
		}
		// The fix must not reset the budget's other settings: it points at the setting, not a bare command.
		if fix := o.NeedsYou[at].Fix; strings.Contains(fix, "aimux engine budget vertex <amount>") || !strings.Contains(fix, "engines.vertex.budget") {
			t.Errorf("%s: fix %q", c.state, fix)
		}
	}
	// A budget that could not be read is said, never left out as if there were none.
	s.Budgets, s.BudgetsErr = nil, "line 9: a budget needs a limit"
	o = SystemOverview(s)
	if !slices.ContainsFunc(o.Verdict, func(v string) bool { return strings.Contains(v, "budgets could not be read") }) {
		t.Errorf("verdict %q", o.Verdict)
	}
}

// A service that is not installed is not counted: the services line says what the installed ones are doing,
// as aimux status does, so a machine without remote serve is not told forever that one needs a look.
func TestSystemOverview_NotInstalledIsNotCounted(t *testing.T) {
	s := overviewSnapshot()
	s.Services.Services = append(s.Services.Services, ServiceStatus{ID: "remote-serve", Name: "remote serve", State: ServiceNotInstalled})
	o := SystemOverview(s)
	var line string
	var level string
	for _, p := range o.Pages {
		if p.ID == PageServices {
			line, level = p.Line, p.Level
		}
	}
	if !strings.HasPrefix(line, "3 ok") || level != FindingOK {
		t.Errorf("services line %q level %q; want the three installed ones ok", line, level)
	}
	s.Services.Services[0].State = ServiceDegraded
	for _, p := range SystemOverview(s).Pages {
		if p.ID == PageServices && !strings.HasPrefix(p.Line, "2 ok, 1 need a look") {
			t.Errorf("with one degraded: %q; want 2 ok, 1 need a look", p.Line)
		}
	}
}

// The seventh page holds the corrections detection recorded: its line says how many in the last week and the newest,
// says when none were found, and says when they could not be read.
func TestSystemOverview_EvalsPage(t *testing.T) {
	at := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	evalsPage := func(s SystemSnapshot) OverviewPage {
		t.Helper()
		o := SystemOverview(s)
		i := slices.IndexFunc(o.Pages, func(p OverviewPage) bool { return p.ID == PageEvals })
		if i < 0 {
			t.Fatalf("no evals page in %+v", o.Pages)
		}
		return o.Pages[i]
	}
	turn, ft := "3", "invisible_output"
	c := evals.Correction{SessionID: "s", TurnID: &turn, Project: "research", Kind: evals.KindError, FailureType: &ft, CapturedAt: at}
	pref := c
	pref.Kind, pref.FailureType, pref.Project = evals.KindPreference, nil, "blog"

	p := evalsPage(SystemSnapshot{At: at, Corrections: CorrectionList{Items: []evals.Correction{c, pref}}})
	if p.Key != "7" || p.Name != "Evals" || p.Window != "last 7 days" || p.Level != FindingNote ||
		!strings.Contains(p.Line, "2 corrections") || !strings.Contains(p.Line, "research") || !strings.Contains(p.Line, "invisible_output") {
		t.Errorf("two corrections: %+v", p)
	}
	if p := evalsPage(SystemSnapshot{At: at, Corrections: CorrectionList{Items: []evals.Correction{pref}}}); !strings.Contains(p.Line, "1 correction ") ||
		!strings.Contains(p.Line, "preference") {
		t.Errorf("one preference: %+v", p)
	}
	if p := evalsPage(SystemSnapshot{At: at}); p.Level != FindingOK || !strings.Contains(p.Line, "No corrections") {
		t.Errorf("none: %+v", p)
	}
	if p := evalsPage(SystemSnapshot{At: at, CorrectionsErr: "permission denied"}); p.Level != FindingWarn || !strings.Contains(p.Line, "permission denied") {
		t.Errorf("unreadable: %+v", p)
	}
}

// Lines of the corrections file that could not be read are said, with a warning: none read is not "none recorded",
// and a count beside unreadable lines is a floor.
func TestSystemOverview_EvalsPage_Unreadable(t *testing.T) {
	page := func(list CorrectionList) OverviewPage {
		o := SystemOverview(SystemSnapshot{Corrections: list})
		return o.Pages[slices.IndexFunc(o.Pages, func(p OverviewPage) bool { return p.ID == PageEvals })]
	}
	if p := page(CorrectionList{Unreadable: 2}); p.Level != FindingWarn || !strings.Contains(p.Line, "2 lines could not be read") || strings.Contains(p.Line, "No corrections") {
		t.Errorf("none readable: %+v", p)
	}
	turn := "1"
	one := evals.Correction{SessionID: "s", TurnID: &turn, Project: "aimux", Kind: evals.KindPreference}
	if p := page(CorrectionList{Items: []evals.Correction{one}, Unreadable: 1}); p.Level != FindingWarn || !strings.Contains(p.Line, "1 correction") || !strings.Contains(p.Line, "1 line could not be read") {
		t.Errorf("some readable: %+v", p)
	}
}

// New corrections that have waited more than a week make the Evals line say so, with the oldest one's date.
func TestSystemOverview_EvalsWaiting(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	page := func(s SystemSnapshot) OverviewPage {
		o := SystemOverview(s)
		return o.Pages[slices.IndexFunc(o.Pages, func(p OverviewPage) bool { return p.ID == PageEvals })]
	}
	turn := "1"
	c := func(days int) evals.Correction {
		return evals.Correction{SessionID: "s", TurnID: &turn, Project: "aimux", Kind: evals.KindError, CapturedAt: now.AddDate(0, 0, -days)}
	}
	waiting := SystemSnapshot{At: now, EvalsQueue: CorrectionList{Items: []evals.Correction{c(2), c(9), c(12)}}}
	if p := page(waiting); !strings.Contains(p.Line, "2 corrections waiting since "+c(12).CapturedAt.Local().Format("Jan 02")) { // the local day
		t.Errorf("line %q", p.Line)
	}
	fresh := SystemSnapshot{At: now, EvalsQueue: CorrectionList{Items: []evals.Correction{c(2), c(7)}}}
	if p := page(fresh); strings.Contains(p.Line, "waiting") {
		t.Errorf("nothing older than a week, yet %q", p.Line)
	}
}
