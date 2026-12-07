package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
)

// TestParentRow_TagDropBoundary: the tag stays when the name column holds the
// marks, 4 letters and the tag exactly; one column less and it goes.
func TestParentRow_TagDropBoundary(t *testing.T) {
	session := agent.Agent{PID: 1, Name: "a-rather-long-session-name", Profile: "research", Status: agent.StatusIdle}
	need := 4 + 4 + lipgloss.Width(" ‹research›") // " ▸■ " + 4 letters + tag = 19
	for _, tc := range []struct {
		nameW   int
		withTag bool
	}{{need, true}, {need - 1, false}} {
		v := NewAgentsView()
		v.SetSize(tc.nameW+1, 10) // name column only: the table is the name column plus a leading space
		v.SetAgents([]agent.Agent{session})
		cell := nameCell(strings.Split(v.View(), "\n")[1], tc.nameW)
		if got := strings.Contains(cell, "‹research›"); got != tc.withTag {
			t.Errorf("name column %d: tag shown %v, want %v: %q", tc.nameW, got, tc.withTag, cell)
		}
		if strings.Contains(cell, "‹") && !strings.Contains(cell, "‹research›") {
			t.Errorf("name column %d: tag cut: %q", tc.nameW, cell)
		}
	}
}

// TestParentRow_UngroupedOneProcessKeepsTag: GroupCount 1 is not a group; its
// profile tag is kept whole like any session's.
func TestParentRow_UngroupedOneProcessKeepsTag(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(200, 10)
	v.SetAgents([]agent.Agent{{PID: 1, Name: "a-rather-long-session-name", Profile: "research", GroupCount: 1, Status: agent.StatusIdle}})
	cell := strings.TrimRight(nameCell(strings.Split(v.View(), "\n")[1], colName), " ")
	if !strings.HasSuffix(cell, "‹research›") || lipgloss.Width(cell) != colName {
		t.Errorf("name cell %q: want the tag whole and the column filled", cell)
	}
}

// TestHeader_BoxesUpToTheirWidth: the boxes are drawn when the width holds
// them exactly; one column less gives the summary line.
func TestHeader_BoxesUpToTheirWidth(t *testing.T) {
	h := NewHeaderView()
	h.SetAgents(layoutFixture())
	boxes := lipgloss.Width(h.renderInfoBoxes())
	h.SetWidth(boxes)
	if !strings.Contains(h.View(), "╭") {
		t.Errorf("width %d (the boxes' own): no boxes", boxes)
	}
	h.SetWidth(boxes - 1)
	if strings.Contains(h.View(), "╭") {
		t.Errorf("width %d: boxes drawn, want the summary line", boxes-1)
	}
}

// TestHeader_SummaryLineFigures: every figure of the boxes is on the summary
// line, including the hint bar under it when a hint is set.
func TestHeader_SummaryLineFigures(t *testing.T) {
	h := NewHeaderView()
	h.SetWidth(140)
	h.SetAgents([]agent.Agent{
		{Status: agent.StatusActive}, {Status: agent.StatusIdle}, {Status: agent.StatusIdle},
		{Status: agent.StatusWaitingPermission}, {Status: agent.StatusError},
	})
	h.SetAttentionCount(2)
	h.width = 60 // narrower than the boxes
	h.SetHint("q:quit")
	view := ansi.Strip(h.View())
	first := strings.Split(view, "\n")[0]
	for _, want := range []string{"Agents 5", "⚠ 2", "●1 working", "◐1 needs you", "○2 idle", "✕1 err"} {
		if !strings.Contains(first, want) {
			t.Errorf("summary line %q lacks %q", first, want)
		}
	}
	h.width = lipgloss.Width(h.renderInfoBoxes()) - 1 // still the summary, with room for all of it
	if line := strings.Split(ansi.Strip(h.View()), "\n")[0]; !strings.HasSuffix(strings.TrimRight(line, " "), "$0.00  -") {
		t.Errorf("summary line %q: want the cost, then - for no providers, at its end", line)
	}
	h.width = 60
	if !strings.Contains(view, "q quit") {
		t.Errorf("the hint bar is missing under the summary line:\n%s", view)
	}
	h.SetHint("")
	if lipgloss.Height(h.View()) != 2 {
		t.Errorf("no hint: header is %d lines, want 2 (summary, breadcrumbs)", lipgloss.Height(h.View()))
	}
	h.SetAttentionCount(0)
	if strings.Contains(ansi.Strip(h.View()), "⚠") {
		t.Error("attention shown with nothing needing it")
	}
}

// TestHelpView_WrapBoundary: descriptions wrap when more than 10 columns are
// left after the key column, not at 10; a description's first line stays on
// its key's line.
func TestHelpView_WrapBoundary(t *testing.T) {
	keyLine := func(width int) string {
		v := NewHelpView()
		v.SetSize(width, 200)
		for _, l := range strings.Split(ansi.Strip(v.View()), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "w ") {
				return l
			}
		}
		return ""
	}
	if l := keyLine(30); !strings.Contains(l, "Open the timeline: every model and tool call") {
		t.Errorf("room 10: wrapped, want the line whole: %q", l)
	}
	if l := keyLine(31); strings.Contains(l, "every") || !strings.Contains(l, "Open the") {
		t.Errorf("room 11: want a wrap with the first words on the key's line: %q", l)
	}
}

// TestWaterfallView_WrapBoundary: the message wraps from width 13; at 12 and
// below it is left whole.
func TestWaterfallView_WrapBoundary(t *testing.T) {
	for _, tc := range []struct {
		width int
		lines int
	}{{12, 1}, {13, 4}} {
		v := NewWaterfallView()
		v.SetSize(tc.width, 20)
		v.SetError("no record of this session at all")
		if got := lipgloss.Height(v.View()); got != tc.lines {
			t.Errorf("width %d: %d lines, want %d:\n%s", tc.width, got, tc.lines, v.View())
		}
	}
}

// TestParentRow_GroupedWithProfile: a grouped session started from a profile
// shows its badge and its whole tag; the name gives up the room for both.
func TestParentRow_GroupedWithProfile(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(200, 10)
	v.SetAgents([]agent.Agent{{PID: 2, Name: "a-rather-long-session-name", Profile: "research", GroupCount: 3, GroupPIDs: []int{2, 3, 4}, Status: agent.StatusIdle}})
	cell := ansi.Strip(nameCell(strings.Split(v.View(), "\n")[1], colName))
	if !strings.Contains(cell, "x3") || !strings.Contains(cell, "‹research›") {
		t.Errorf("name cell %q: want the x3 badge and the whole tag", cell)
	}
}

// TestLayoutColumns_NameNarrowsBeforeLastGoes: once only NAME and LAST are
// left, NAME narrows (to 6) before LAST, where "needs you" shows, is dropped.
func TestLayoutColumns_NameNarrowsBeforeLastGoes(t *testing.T) {
	ids := func(cols []tableColumn) string {
		var s []string
		for _, c := range cols {
			s = append(s, c.id)
		}
		return strings.Join(s, ",")
	}
	if got := layoutColumns(30); ids(got) != "name,last" || got[0].width != 14 {
		t.Errorf("at 30: %v, want name (14) and last", got)
	}
	if got := layoutColumns(22); ids(got) != "name,last" || got[0].width != 6 {
		t.Errorf("at 22: %v, want name at its floor (6) and last", got)
	}
	if got := layoutColumns(21); ids(got) != "name" || got[0].width != 20 {
		t.Errorf("at 21: %v, want name alone (20)", got)
	}
}

// TestHeader_SummaryLineKeepsStatuses: the summary line carries the boxes the
// wide header has beyond the counts: OpenShell, Kubernetes and tasks, each
// after the counts (a narrow line cuts them first).
func TestHeader_SummaryLineKeepsStatuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(h *HeaderView)
		want string
	}{
		{"openshell", func(h *HeaderView) { h.SetOpenShellStatus("connected") }, "OpenShell ● connected"},
		{"k8s", func(h *HeaderView) { h.SetK8sStatus("connecting") }, "K8s ◐ connecting"},
		{"tasks", func(h *HeaderView) { h.SetTaskSummary(0, 1, 2, 0) }, "Tasks ● 1 running  ✓ 2 done"},
	} {
		h := NewHeaderView()
		h.SetAgents(layoutFixture())
		tc.set(h)
		h.SetWidth(lipgloss.Width(h.renderInfoBoxes()) - 1) // the summary, with room for all of it
		line := ansi.Strip(strings.Split(h.View(), "\n")[0])
		if !strings.Contains(line, tc.want) {
			t.Errorf("%s: summary line %q lacks %q", tc.name, line, tc.want)
		}
	}
}

// TestHeader_SummaryCostIsTheBoxesCost: the summary line shows the cost the
// Cost box shows (controller.TotalCost: a ledger session counted once, ≥ when
// part of it is a floor).
func TestHeader_SummaryCostIsTheBoxesCost(t *testing.T) {
	h := NewHeaderView()
	h.SetAgents([]agent.Agent{
		{PID: 1, SessionID: "s1", EstCostUSD: 1.25, CostFromLedger: true, Status: agent.StatusIdle},
		{SessionID: "s1", ParentPID: 1, EstCostUSD: 1.25, CostFromLedger: true, Status: agent.StatusActive}, // same session
		{PID: 2, SessionID: "s2", EstCostUSD: 0.5, CostFloor: true, Status: agent.StatusIdle},
	})
	h.SetWidth(lipgloss.Width(h.renderInfoBoxes()) + 10)
	if !strings.Contains(ansi.Strip(h.View()), "≥$1.75") {
		t.Fatalf("Cost box does not show ≥$1.75:\n%s", ansi.Strip(h.View()))
	}
	h.SetWidth(lipgloss.Width(h.renderInfoBoxes()) - 1)
	if line := ansi.Strip(strings.Split(h.View(), "\n")[0]); !strings.Contains(line, "≥$1.75") {
		t.Errorf("summary line %q, want the box's ≥$1.75", line)
	}
}
