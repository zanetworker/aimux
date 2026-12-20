package views

import (
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/provider"
)

func systemSnapshot(now time.Time) controller.SystemSnapshot {
	yes := true
	started, last := now.Add(-40*time.Minute), now.Add(-10*time.Second)
	return controller.SystemSnapshot{
		At: now,
		Services: controller.StatusOverview{CLIBuild: "v0.14.0-332-g8c63cdd7", Services: []controller.ServiceStatus{
			{Name: "model proxy", State: controller.ServiceOK, Build: "v0.14.0-326-g2b30bc09", StartedAt: &started, Address: "127.0.0.1:7385", LastActivity: &last, ActivityNote: "turn"},
			{Name: "collector", State: controller.ServiceDown, Reason: "nothing answers", Address: "127.0.0.1:4318",
				Attention: []controller.Attention{{Problem: "it does not answer", Fix: "aimux upgrade collector"}}},
		}},
		Doctor: controller.ProxyReport{Port: 7385, Verdict: controller.FindingWarn,
			Allowance: []string{"Claude allowance: 53% of the week used, starts again in 3d13h (seen 3m ago)"}, Findings: []controller.ProxyFinding{
				{ID: "service", Level: controller.FindingOK, Detail: "answers on 127.0.0.1:7385"},
				{ID: "calls", Level: controller.FindingWarn, Detail: "2 calls hit anthropic's rate limit", Fix: "wait for the limit to pass"},
			}},
		EnginesPort: 7385,
		Engines: []controller.EngineRow{
			{Name: "codex", On: true, Type: "codex-app-server", Stated: true, Running: &yes},
			{Name: "anthropic", On: false, Type: "messages", Stated: true, Running: &yes},
		},
		Roles:     []controller.RoleRow{{Role: "main"}, {Role: "subagent", Entry: "fast", Model: "codex:gpt-6.2-sol", Engine: "codex"}},
		Subagents: []controller.SubagentRow{{Name: "scout", DefinedIn: "~/.claude/agents", RunsOn: "codex", FromRole: true}},
		Meter: controller.MeterReport{Files: 2, NoUsage: 3, Rows: []controller.MeterRow{
			{Key: "main", Requests: 425, Failed: 45, InputTokens: 5_500_000, CachedTokens: 45_000_000, OutputTokens: 142_000, Engines: []string{"anthropic", "codex"}, Estimated: true},
			{Key: "subagent", Requests: 134, InputTokens: 1_800_000, OutputTokens: 33_000, Engines: []string{"codex"}},
		}},
	}
}

// The System view shows, on one screen, what aimux status, aimux model proxy doctor, aimux engine list and aimux
// cost --by role print, with the command that fixes each thing that is wrong.
func TestSystemView_ShowsTheMachine(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetSize(140, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(systemSnapshot(now))
	out := everyPage(v)
	for _, want := range []string{
		// Services, as aimux status shows them, and the fix for the one that is down.
		"SERVICES", "model proxy", "ok", "326", "40m", "127.0.0.1:7385", "turn 10s ago",
		"collector", "down", "nothing answers", "collector: it does not answer", "aimux upgrade collector",
		// The diagnosis: its headline, what is worth a look and what to do; a passing check is counted, not listed.
		"MODEL PROXY", "1 thing to look at; nothing is failing.", "2 calls hit anthropic's rate limit", "wait for the limit to pass", "1 check passes",
		"Claude allowance: 53% of the week used, starts again in 3d13h (seen 3m ago)",
		// Engines, with the difference between the file and the running proxy said.
		"ENGINES", "codex", "anthropic", "off", "yes", "The running proxy and the file differ. To make them match: aimux setup --apply",
		// Roles and subagent definitions.
		"subagent", "fast", "codex:gpt-6.2-sol", "chosen in the session", "scout", "codex (the subagent role)",
		// Model calls by role, with what the figures leave out.
		"MODEL CALLS", "425", "45", "~5.5M", "~45.0M", "134", "1.8M", "anthropic, codex",
		"3 of the calls counted carried no token figures.", "~ marks tokens that are partly estimated.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "answers on 127.0.0.1:7385") {
		t.Error("a passing check is listed; only its count belongs on the screen")
	}
}

// Before the first reading it says it is reading; a part that could not be read says why and the rest stands.
func TestSystemView_ReadingAndErrors(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetSize(140, 200)
	v.SetNow(func() time.Time { return now })
	if out := v.View(); !strings.Contains(out, "Reading this machine") {
		t.Fatalf("before the first reading:\n%s", out)
	}
	snap := systemSnapshot(now)
	snap.DoctorErr, snap.Doctor = "read the model proxy key: the secret store is locked", controller.ProxyReport{}
	snap.EnginesErr, snap.Engines, snap.Roles, snap.Subagents = "config.yaml: line 3: not a mapping", nil, nil, nil
	snap.MeterErr, snap.Meter = "read the ledger: permission denied", controller.MeterReport{}
	v.SetSnapshot(snap)
	out := everyPage(v)
	for _, want := range []string{"model proxy", "Could not be read: read the model proxy key: the secret store is locked",
		"Could not be read: config.yaml: line 3: not a mapping", "Could not be read: read the ledger: permission denied"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	// No ledger yet, and no calls in the time, are said apart.
	snap = systemSnapshot(now)
	snap.Meter = controller.MeterReport{}
	v.SetSnapshot(snap)
	if out := everyPage(v); !strings.Contains(out, "No ledger has been written on this machine yet.") {
		t.Errorf("no ledger:\n%s", out)
	}
	snap.Meter = controller.MeterReport{Files: 1}
	v.SetSnapshot(snap)
	if out := everyPage(v); !strings.Contains(out, "No model calls passed the proxy in the last day.") {
		t.Errorf("no calls:\n%s", out)
	}
}

// A screen shorter than the page scrolls, and never past either end.
func TestSystemView_ConfirmScrollReset(t *testing.T) {
	v := NewSystemView()
	v.SetSnapshot(systemSnapshot(time.Now()))
	v.SetSize(120, 3)
	c := &SystemConfirm{Preview: controller.Preview{Text: strings.Repeat("details\n", 10)}}
	v.SetConfirm(c)
	v.Scroll(5)
	if strings.Contains(v.View(), "ACTION") {
		t.Fatal("preview did not scroll")
	}
	c.Second = true
	v.SetConfirm(c)
	if !strings.Contains(v.View(), "This cannot be undone") {
		t.Error("the warning inherited the preview scroll position")
	}
	v.OpenPage("2")
	first := v.View()
	v.Scroll(2)
	scrolled := v.View()
	v.SetConfirm(nil)
	if first == scrolled || v.View() != scrolled {
		t.Error("closing a hidden panel should preserve the page scroll position")
	}
}

func TestSystemView_Scrolls(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(systemSnapshot(now))
	v.SetSize(140, 200)
	all := strings.Split(strings.TrimRight(v.View(), "\n"), "\n")
	v.SetSize(140, 10)
	// Counted as drawn: the last of the ten lines may be the blank one between two sections.
	if got := strings.Split(v.View(), "\n"); len(got) != 10 || got[0] != all[0] {
		t.Fatalf("the top of a short screen: %d lines, first %q", len(got), got[0])
	}
	v.Scroll(3)
	if got := strings.Split(v.View(), "\n"); got[0] != all[3] {
		t.Errorf("after three lines down: %q, want %q", got[0], all[3])
	}
	// The overview scrolls only as far as the selected line (moving the selection reaches the rest): scrolling far
	// never runs past the end, and selecting the last page brings the bottom into view.
	v.Scroll(10_000)
	if got := strings.Split(strings.TrimRight(v.View(), "\n"), "\n"); len(got) != 10 || !slices.Contains(all, got[len(got)-1]) {
		t.Errorf("scrolled far: %d lines, last %q", len(got), got[len(got)-1])
	}
	v.Move(100)
	if got := strings.Split(strings.TrimRight(v.View(), "\n"), "\n"); got[len(got)-1] != all[len(all)-1] &&
		!strings.Contains(got[len(got)-1], "7 Evals") {
		t.Errorf("the last page selected: last line %q, want the bottom %q", got[len(got)-1], all[len(all)-1])
	}
	v.Move(-100)
	v.Scroll(-10_000)
	if got := strings.Split(v.View(), "\n"); got[0] != all[0] {
		t.Errorf("back at the top: %q", got[0])
	}
}

// Text that comes from files and services is shown as text: a control character in a subagent's definition or a
// service's answer never reaches the terminal.
func TestSystemView_ControlCharactersAreNotWritten(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	snap.Subagents = []controller.SubagentRow{{Name: "sc\x1b[2Jout", DefinedIn: ".claude/agents", Model: "codex:\x1b]0;owned\agpt", RunsOn: "codex"}}
	snap.Doctor.Findings[1].Detail = "calls \x1b[31mfailed\x07"
	snap.Doctor.Allowance = []string{"Claude allowance: \x1b[2Jodd"}
	snap.Services.Services[0].Reason = "odd\x1b[0m\r\nreason"
	snap.EnginesErr = ""
	snap.Meter.Rows[0].Key = "ma\x1bin"
	ft := "ty\x1b[2Jpe"
	snap.Corrections = controller.CorrectionList{Items: []evals.Correction{{SessionID: "s", Project: "pro\x1b]0;x\aject", Kind: evals.KindError,
		FailureType: &ft, CapturedAt: now, Said: evals.Said{Text: "said \x1b[31mthis\x07"}}}}
	v := NewSystemView()
	v.SetSize(140, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	out := v.View() + everyPage(v) // the overview names the newest correction's project and type
	for _, bad := range []string{"\x1b", "\a", "\r"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q reached the screen:\n%q", bad, out)
		}
	}
	for _, want := range []string{"out", "gpt", "failed", "reason", "this", "ject", "pe"} {
		if !strings.Contains(out, want) {
			t.Errorf("the text around a control character was lost: no %q", want)
		}
	}
}

// On a narrow terminal no line is wider than the screen, and a long finding wraps instead of being cut.
func TestSystemView_FitsANarrowTerminal(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	snap.Doctor.Findings[1].Detail = "of 128 in the last hour: 5 calls to codex did not fit the model's context window; the session was told so, and compacts; 2 calls hit the rate limit at the very end"
	snap.Doctor.Findings[1].Fix = "in a session that stays stuck: /compact, or /model to a model with a larger window and then /compact again"
	v := NewSystemView()
	v.SetSize(60, 400)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	out := everyPage(v)
	for _, line := range strings.Split(out, "\n") {
		if w := lipgloss.Width(line); w > 60 {
			t.Errorf("%d columns wide: %q", w, line)
		}
	}
	for _, want := range []string{"at the very end", "/compact again"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Errorf("a long line lost its end: no %q in:\n%s", want, out)
		}
	}
}

// Calls that could not be given a session are not said to be no calls.
func TestSystemView_UncountedCallsAreNotNoCalls(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	snap.Meter = controller.MeterReport{Files: 1, Unmatched: 4}
	v := NewSystemView()
	v.SetSize(140, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	out := everyPage(v)
	if strings.Contains(out, "No model calls passed the proxy") || !strings.Contains(out, "4 calls with no session are counted in a row of their own.") {
		t.Errorf("four calls with no session:\n%s", out)
	}
}

// The System screen opens with what is worth a look, each finding with what to do, and carries what the Health
// screen showed: the harnesses installed and the sandboxes' gateway. One screen answers "is anything wrong".
func TestSystemView_FindingsFirstAndHealthFoldedIn(t *testing.T) {
	now := time.Date(2026, 11, 28, 20, 0, 0, 0, time.Local)
	snap := systemSnapshot(now)
	snap.Findings = controller.FindingsReport{Findings: []controller.UsageFinding{
		{ID: "failing-tools", Level: controller.FindingWarn, Title: "1 tool fails often",
			Rows: []controller.FindingRow{{Name: "Bash", Value: "8 of 20 failed (40%)"}}, Fix: "aimux timeline 0b61f1d5-full   (the session where Bash failed most)"},
		{ID: "slow-tools", Level: controller.FindingNote, Title: "where tool time goes",
			Rows: []controller.FindingRow{{Name: "Bash\x1b[31m", Value: "54.1m over 228 calls, 14.2s each"}}, Fix: "aimux cost --by tool"},
	}}
	v := NewSystemView()
	v.SetNow(func() time.Time { return now })
	v.SetSize(150, 200)
	v.SetSnapshot(snap)
	v.SetHealth(provider.SystemHealth{Providers: []provider.ProviderHealth{
		{Name: "claude", Kind: "local", BinaryOK: true, BinaryPath: "/Users/me/.local/bin/claude", Version: "2.1.332", Agents: 39},
	}})
	view := everyPage(v)
	for _, want := range []string{
		"WORTH A LOOK", "aimux findings",
		"! 1 tool fails often", "8 of 20 failed (40%)", "do: aimux timeline 0b61f1d5-full",
		"where tool time goes", "54.1m over 228 calls",
		"HARNESSES AND SANDBOXES", "/Users/me/.local/bin/claude", "2.1.332",
		"SERVICES",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q in:\n%s", want, view)
		}
	}
	if strings.Contains(view, "\x1b[31m") {
		t.Error("a control sequence from a finding was written to the screen")
	}
	if strings.Index(view, "WORTH A LOOK") > strings.Index(view, "SERVICES") {
		t.Error("the findings are not first")
	}
	if strings.Contains(view, "Press Esc to return") || strings.Contains(view, "System Health") {
		t.Errorf("the Health screen's own title or footer is on the System screen")
	}
	// Nothing found is said in a line; a read that failed says why.
	snap.Findings = controller.FindingsReport{Findings: []controller.UsageFinding{}}
	v.SetSnapshot(snap)
	if !strings.Contains(everyPage(v), "Nothing worth a look in the last 7 days.") {
		t.Errorf("no findings:\n%s", everyPage(v))
	}
	snap.FindingsErr = "the ledger is locked"
	v.SetSnapshot(snap)
	if !strings.Contains(everyPage(v), "Could not be read: the ledger is locked") {
		t.Errorf("findings unread:\n%s", everyPage(v))
	}
}

// everyPage is what the six pages show, one after another: the whole machine, as the screen was before it
// opened on an overview.
func everyPage(v *SystemView) string {
	var b strings.Builder
	for _, key := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		v.OpenPage(key)
		b.WriteString(v.View() + "\n")
	}
	v.Back()
	return b.String()
}

// The screen opens on an overview that fits a terminal: the verdict, what needs the owner, and a line per page
// with its key and window. No table is drawn until a page is opened.
func TestSystemView_OpensOnTheOverview(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetSize(140, 24)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(systemSnapshot(now))
	out := v.View()
	for _, want := range []string{
		"1 of 2 services down", "Claude allowance: 53% of the week used",
		"NEEDS YOU", "collector: it does not answer", "2 calls hit anthropic's rate limit",
		"1 Worth a look", "2 Services", "3 Model proxy", "4 Engines", "5 Model calls", "6 Machine", "last 24h",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in the overview:\n%s", want, out)
		}
	}
	for _, page := range []string{"SUBAGENT", "ROLE  ", "SERVICE  "} {
		if strings.Contains(out, page) {
			t.Errorf("the overview draws a page's table (%q):\n%s", page, out)
		}
	}
	if lines := strings.Split(strings.TrimRight(out, "\n"), "\n"); len(lines) > 24 {
		t.Errorf("the overview needs %d lines on a 24-line screen", len(lines))
	}
}

// A key opens one page; Esc goes back to the overview, and from the overview leaves the screen.
func TestSystemView_PagesAndBack(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetSize(140, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(systemSnapshot(now))
	if !v.OpenPage("4") {
		t.Fatal("key 4 opened nothing")
	}
	if out := v.View(); !strings.Contains(out, "ENGINES") || strings.Contains(out, "SERVICES") || !strings.Contains(out, "now") {
		t.Errorf("page 4:\n%s", out)
	}
	if v.OpenPage("9") || v.Page() != controller.PageEngines {
		t.Errorf("an unknown key moved the screen: %q", v.Page())
	}
	if !v.Back() || v.Page() != "" {
		t.Errorf("Esc on a page did not return to the overview: %q", v.Page())
	}
	if v.Back() {
		t.Error("Esc on the overview stayed on the screen")
	}
}

// j and k move between what needs the owner and the pages; Enter opens the page an item lives on, or hands back
// the session it names.
func TestSystemView_SelectAndOpen(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	snap.Findings = controller.FindingsReport{Since: now.Add(-7 * 24 * time.Hour), Findings: []controller.UsageFinding{
		{ID: "failing-tools", Level: controller.FindingWarn, Title: "1 tool fails often", Session: "0fd19e22-3d75-4a7e-9c1f-111111111111"},
	}}
	v := NewSystemView()
	v.SetSize(140, 40)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	v.SetConfirm(&SystemConfirm{Result: "done"})
	if session := v.Open(); session != "" || v.Page() != "" {
		t.Fatal("Enter opened an item behind the action panel")
	}
	v.SetConfirm(nil)
	// First: the service that is down. Enter opens its page.
	if session := v.Open(); session != "" || v.Page() != controller.PageServices {
		t.Fatalf("enter on the first item: session %q, page %q", session, v.Page())
	}
	v.Back()
	// The failing tool names a session: Enter hands it back and stays on the overview.
	v.Move(2)
	if session := v.Open(); session != "0fd19e22-3d75-4a7e-9c1f-111111111111" || v.Page() != "" {
		t.Errorf("enter on a finding with a session: %q, page %q", session, v.Page())
	}
	// Past the items are the pages; moving far stops at the last one.
	v.Move(100)
	if session := v.Open(); session != "" || v.Page() != controller.PageEvals {
		t.Errorf("enter on the last page line: %q, page %q", session, v.Page())
	}
}

// many is a snapshot with n findings that need the owner, each named with characters wider than one byte.
func many(now time.Time, n int) controller.SystemSnapshot {
	s := systemSnapshot(now)
	var found []controller.UsageFinding
	for i := 0; i < n; i++ {
		found = append(found, controller.UsageFinding{ID: fmt.Sprintf("f%d", i), Level: controller.FindingWarn,
			Title: fmt.Sprintf("finding %d 界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界界", i)})
	}
	s.Findings = controller.FindingsReport{Since: now.Add(-7 * 24 * time.Hour), Findings: found}
	return s
}

// However many things need the owner, the overview fits a 24-line screen: a few are listed and the rest
// counted, the six pages always shown, and a long title is cut whole characters at a time.
func TestSystemView_ManyItemsStillFit(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetSize(49, 24)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(many(now, 14))
	out := v.View()
	if lines := strings.Split(strings.TrimRight(out, "\n"), "\n"); len(lines) > 24 {
		t.Errorf("%d lines on a 24-line screen", len(lines))
	}
	if !strings.Contains(out, "6 Machine") || !strings.Contains(out, "more") {
		t.Errorf("the pages or the count of the rest are missing:\n%s", out)
	}
	if !utf8.ValidString(out) {
		t.Error("a title was cut inside a character")
	}
}

// The selected line stays on screen on a short view, and a new reading with fewer items keeps the selection on
// a line that exists.
func TestSystemView_SelectionStaysVisibleAndValid(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	v := NewSystemView()
	v.SetSize(140, 10)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(systemSnapshot(now))
	v.Move(100)
	if out := v.View(); !strings.Contains(out, "❯ 7 Evals") {
		t.Errorf("the selected last page is off a 10-line screen:\n%s", out)
	}
	quiet := systemSnapshot(now)
	quiet.Services.Services = quiet.Services.Services[:1]
	quiet.Doctor.Findings = quiet.Doctor.Findings[:1]
	v.SetSnapshot(quiet)
	if session := v.Open(); session != "" || v.Page() == "" {
		t.Errorf("after a reading with fewer items, Enter opened nothing (page %q)", v.Page())
	}
}

// Making a snapshot plain keeps what names a problem (a service's ID, an attention item's kind, service and
// ID, a finding row's reference), so the TUI's overview folds one problem into one item as the dashboard's does.
func TestPlainSnapshot_KeepsProblemIDs(t *testing.T) {
	s := controller.SystemSnapshot{
		Services: controller.StatusOverview{Services: []controller.ServiceStatus{{ID: "model-proxy", Name: "model proxy",
			Attention: []controller.Attention{{Problem: "old\x07", Fix: "x", Kind: controller.AttentionOlderBuild, Service: "model-proxy", ID: "service:model-proxy:older-build"}}}}},
		Findings: controller.FindingsReport{Findings: []controller.UsageFinding{{ID: "services", Rows: []controller.FindingRow{
			{Name: "model proxy: old", Value: "x", Ref: "service:model-proxy:older-build"}}}}},
	}
	p := plainSnapshot(s)
	svc := p.Services.Services[0]
	a := svc.Attention[0]
	if svc.ID != "model-proxy" || a.Kind != controller.AttentionOlderBuild || a.Service != "model-proxy" || a.ID != "service:model-proxy:older-build" {
		t.Errorf("service %q, attention %+v; want its ID, kind, service and ID kept", svc.ID, a)
	}
	if a.Problem != "old " && a.Problem != "old" {
		t.Errorf("problem %q, want its text made plain", a.Problem)
	}
	if r := p.Findings.Findings[0].Rows[0]; r.Ref != "service:model-proxy:older-build" {
		t.Errorf("finding row %+v, want its reference kept", r)
	}
	if o := controller.SystemOverview(p); len(o.NeedsYou) != 1 {
		t.Errorf("TUI overview items = %d, want the one problem once: %+v", len(o.NeedsYou), o.NeedsYou)
	}
}

func confirmView(c *SystemConfirm, width int) string {
	v := NewSystemView()
	v.SetSize(width, 60)
	v.SetSnapshot(controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{
		{ID: "model-proxy", Name: "model proxy", State: controller.ServiceOK, Attention: []controller.Attention{{Problem: "old", Kind: controller.AttentionOlderBuild}}}}}})
	v.SetConfirm(c)
	return strings.Join(strings.Fields(ansi.Strip(v.View())), " ")
}

// The action panel says each stage in words: the question, the second question naming what stays, that it is
// being done, and how it ended.
func TestSystemView_ConfirmPanelStages(t *testing.T) {
	act := controller.ActionInfo{ID: "x/upgrade", Label: "Upgrade model-proxy to this build", Undo: "the service stays on this build"}
	p := controller.Preview{Text: "model-proxy: 558 -> 599\nnotes here", Digest: "d"}
	for _, c := range []struct {
		name string
		conf SystemConfirm
		want []string
	}{
		{"asked", SystemConfirm{Action: act, Preview: p}, []string{"ACTION Upgrade model-proxy to this build", "model-proxy: 558 -> 599", "notes here", "y apply · n cancel"}},
		{"second", SystemConfirm{Action: act, Preview: p, Second: true}, []string{"This cannot be undone: the service stays on this build.", "y to go ahead · n cancels"}},
		{"busy", SystemConfirm{Action: act, Preview: p, Busy: true}, []string{"Doing it..."}},
		{"done", SystemConfirm{Action: act, Preview: p, Result: "upgraded"}, []string{"Done: upgraded", "Esc closes"}},
		{"failed", SystemConfirm{Action: act, Preview: p, Result: "did not come up", Failed: true}, []string{"Not done: did not come up"}},
	} {
		out := confirmView(&c.conf, 120)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: panel lacks %q:\n%s", c.name, w, out)
			}
		}
		if c.name != "asked" && strings.Contains(out, "y apply") {
			t.Errorf("%s: still asks to apply", c.name)
		}
	}
	// Narrow: wrapped, never cut.
	long := SystemConfirm{Action: controller.ActionInfo{Label: "L", Undo: strings.Repeat("word ", 30) + "end"}, Second: true}
	if out := confirmView(&long, 40); !strings.Contains(out, "word end.") {
		t.Errorf("narrow panel cut its warning:\n%s", out)
	}
	if out := confirmView(nil, 120); strings.Contains(out, "ACTION") {
		t.Errorf("no confirm, but a panel: %s", out)
	}
}

// The selected item is the one under the cursor, on the overview only.
func TestSystemView_SelectedItem(t *testing.T) {
	v := NewSystemView()
	if _, ok := v.SelectedItem(); ok {
		t.Error("an item is selected before any reading")
	}
	v.SetSnapshot(controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{
		{ID: "a", Name: "a", State: controller.ServiceOK, Attention: []controller.Attention{{Problem: "one"}}},
		{ID: "b", Name: "b", State: controller.ServiceOK, Attention: []controller.Attention{{Problem: "two"}}}}}})
	if n, ok := v.SelectedItem(); !ok || n.ID != "service:a:one" {
		t.Errorf("first = %+v %v", n, ok)
	}
	v.Move(1)
	if n, ok := v.SelectedItem(); !ok || n.ID != "service:b:two" {
		t.Errorf("second = %+v %v", n, ok)
	}
	v.Move(1) // onto the pages
	if _, ok := v.SelectedItem(); ok {
		t.Error("a page line is an item")
	}
	v.Move(-1)
	v.OpenPage("2")
	if _, ok := v.SelectedItem(); ok {
		t.Error("an item is selected while a page is open")
	}
}

// The Engines page lists each budget with where it stands; the overview's verdict carries it too.
func TestSystemView_ShowsBudgets(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	snap.Budgets = []controller.BudgetState{{Engine: "vertex", Unit: controller.BudgetMoney, Currency: "USD", Limit: 300, Spent: 191.7,
		Share: 0.639, WarnAt: 0.8, State: controller.BudgetOK, Per: "month", ResetsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}}
	v := NewSystemView()
	v.SetSize(160, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	if overview := v.View(); !strings.Contains(overview, "vertex $191.70 of $300.00 this month (64%)") {
		t.Errorf("the overview's verdict has no budget:\n%s", overview)
	}
	out := everyPage(v)
	for _, want := range []string{"BUDGETS", "vertex: $191.70 of $300.00 this month (64%) · warns at $240.00"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// No budgets and nothing wrong: no BUDGETS block at all.
	snap.Budgets, snap.BudgetsErr = nil, ""
	v.SetSnapshot(snap)
	if out := everyPage(v); strings.Contains(out, "BUDGETS") {
		t.Errorf("a BUDGETS block with no budgets:\n%s", out)
	}
	snap.Budgets, snap.BudgetsErr = nil, "line 9: a budget needs a limit"
	v.SetSnapshot(snap)
	if out := everyPage(v); !strings.Contains(out, "a budget needs a limit") {
		t.Errorf("a broken budget is not said:\n%s", out)
	}
}

// Page 7 lists the corrections detection recorded: when, which project, which type, and what the owner said; with none,
// it says how to find some.
func TestSystemView_ShowsCorrections(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	turn, ft := "3", "invisible_output"
	snap.Corrections = controller.CorrectionList{Items: []evals.Correction{
		{SessionID: "s1", TurnID: &turn, Project: "research", Kind: evals.KindError, FailureType: &ft, CapturedAt: now.Add(-time.Hour),
			Said: evals.Said{Form: evals.FormWritten, Text: "I don't see the ten sessions as short phase timelines"}},
		{SessionID: "s2", TurnID: &turn, Project: "blog", Kind: evals.KindPreference, CapturedAt: now.Add(-2 * time.Hour),
			Said: evals.Said{Form: evals.FormWritten, Text: "use paper diagrams"}},
	}}
	v := NewSystemView()
	v.SetSize(160, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	if !v.OpenPage("7") || v.Page() != controller.PageEvals {
		t.Fatalf("key 7 opened %q", v.Page())
	}
	out := v.View()
	for _, want := range []string{"CORRECTIONS", "aimux evals corrections", "WHEN", "PROJECT", "TYPE", "WHAT YOU SAID",
		"research", "invisible_output", "I don't see the ten sessions", "blog", "(preference)", "use paper diagrams"} {
		if !strings.Contains(out, want) {
			t.Errorf("page 7 lacks %q:\n%s", want, out)
		}
	}
	snap.Corrections = controller.CorrectionList{}
	v.SetSnapshot(snap)
	if out := v.View(); !strings.Contains(out, "aimux evals detect") {
		t.Errorf("no corrections, no hint:\n%s", out)
	}
}

// clipRunes keeps exactly n characters whole and cuts n+1; the Evals page says unreadable lines only when there are.
func TestSystemView_EvalsEdges(t *testing.T) {
	if got := clipRunes("abcde", 5); got != "abcde" {
		t.Errorf("at the limit: %q", got)
	}
	if got := clipRunes("abcdef", 5); got != "abcd…" {
		t.Errorf("one over: %q", got)
	}
	if got := clipRunes("abc", 1); got != "…" {
		t.Errorf("room for one: %q", got)
	}
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	snap := systemSnapshot(now)
	v := NewSystemView()
	v.SetSize(160, 200)
	v.SetNow(func() time.Time { return now })
	v.SetSnapshot(snap)
	v.OpenPage("7")
	if out := v.View(); strings.Contains(out, "could not be read") {
		t.Errorf("no unreadable lines, yet a note:\n%s", out)
	}
	snap.Corrections.Unreadable = 2
	v.SetSnapshot(snap)
	if out := v.View(); !strings.Contains(out, "2 lines of the corrections file could not be read") ||
		strings.Contains(out, "No corrections recorded") || !strings.Contains(out, "No readable corrections") {
		t.Errorf("unreadable lines: the page must not claim none were recorded:\n%s", out)
	}
	snap.CorrectionsErr = "permission denied"
	v.SetSnapshot(snap)
	if out := v.View(); !strings.Contains(out, "The corrections could not be read: permission denied") {
		t.Errorf("a read error not said:\n%s", out)
	}
}
