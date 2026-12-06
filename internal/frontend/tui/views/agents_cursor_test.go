package views

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/subagent"
)

// virtualSub is an in-process subagent as the correlator makes it: no PID of
// its own, nested under its parent's PID.
func virtualSub(parentPID int, id, typ string) agent.Agent {
	return agent.Agent{Name: typ, ParentPID: parentPID, Status: agent.StatusActive,
		Subagent: subagent.Info{ID: id, Type: typ}}
}

func TestSetAgents_CursorStaysOnVirtualSubagent(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", Status: agent.StatusActive}
	beta := agent.Agent{PID: 200, Name: "beta", Status: agent.StatusActive}

	v.SetAgents([]agent.Agent{alpha, virtualSub(100, "sub-1", "Explore"), virtualSub(100, "sub-2", "Plan"), beta})
	v.SetCursor(2) // rows: alpha, Explore, Plan, beta
	if got := v.Selected().Subagent.ID; got != "sub-2" {
		t.Fatalf("setup: selected %q, want sub-2", got)
	}

	// A new subagent appears above the selected one.
	v.SetAgents([]agent.Agent{alpha, virtualSub(100, "sub-0", "Review"),
		virtualSub(100, "sub-1", "Explore"), virtualSub(100, "sub-2", "Plan"), beta})

	if got := v.Selected().Subagent.ID; got != "sub-2" {
		t.Errorf("after refresh selected %q (cursor %d), want sub-2", got, v.Cursor())
	}
	if v.Cursor() != 3 {
		t.Errorf("cursor = %d, want 3", v.Cursor())
	}
}

func TestSetAgents_CursorStaysOnParentWhenSubagentInsertedAbove(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", Status: agent.StatusActive}
	beta := agent.Agent{PID: 200, Name: "beta", Status: agent.StatusActive}

	v.SetAgents([]agent.Agent{alpha, beta})
	v.SetCursor(1)
	v.SetAgents([]agent.Agent{alpha, virtualSub(100, "sub-1", "Explore"), beta})

	if got := v.Selected(); got.PID != 200 || got.IsSubagent() {
		t.Errorf("selected PID %d subagent=%v, want beta (200)", got.PID, got.IsSubagent())
	}
}

func TestSetAgents_SelectedSubagentGoneClampsCursor(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", Status: agent.StatusActive}

	v.SetAgents([]agent.Agent{alpha, virtualSub(100, "sub-1", "Explore")})
	v.SetCursor(1)
	v.SetAgents([]agent.Agent{alpha})

	if v.Cursor() != 0 || v.Selected().PID != 100 {
		t.Errorf("cursor %d selected PID %d, want 0 and alpha", v.Cursor(), v.Selected().PID)
	}
}

func TestSetAgents_CursorStaysOnSecondPIDlessSession(t *testing.T) {
	// Kubernetes agents and OpenShell sandboxes have no local PID.
	v := NewAgentsView()
	v.SetSize(160, 30)
	k8s := agent.Agent{Name: "k8s-a", SessionID: "sess-a", Status: agent.StatusIdle}
	box := agent.Agent{Name: "sandbox-b", SandboxName: "box-b", Status: agent.StatusIdle}

	v.SetAgents([]agent.Agent{k8s, box})
	v.SetCursor(1)
	v.SetAgents([]agent.Agent{k8s, box})

	if got := v.Selected().SandboxName; got != "box-b" || v.Cursor() != 1 {
		t.Errorf("selected sandbox %q at cursor %d, want box-b at 1", got, v.Cursor())
	}
}

func TestSetAgents_PIDlessSessionWithoutIdentityKeepsIndex(t *testing.T) {
	// No PID, session or sandbox: nothing names the row, so the cursor keeps
	// its index rather than jumping to the first nameless row.
	v := NewAgentsView()
	v.SetSize(160, 30)
	a := agent.Agent{Name: "a", Status: agent.StatusIdle}
	b := agent.Agent{Name: "b", Status: agent.StatusIdle}

	v.SetAgents([]agent.Agent{a, b})
	v.SetCursor(1)
	v.SetAgents([]agent.Agent{a, b})

	if v.Cursor() != 1 {
		t.Errorf("cursor = %d, want 1", v.Cursor())
	}
}

func TestSetAgents_PIDlessSessionsFollowedWhenRowsMove(t *testing.T) {
	// A new row above the selection moves it, so only a working key keeps
	// the cursor on it: holding the index would land on another row.
	byKey := map[string]agent.Agent{
		"session": {Name: "k8s-a", SessionID: "sess-a", Status: agent.StatusIdle},
		"sandbox": {Name: "sandbox-b", SandboxName: "box-b", Status: agent.StatusIdle},
	}
	for kind, sel := range byKey {
		t.Run(kind, func(t *testing.T) {
			v := NewAgentsView()
			v.SetSize(160, 30)
			v.SetAgents([]agent.Agent{sel})
			v.SetCursor(0)
			// sess-0 sorts before sess-a and before any sandbox row (rows tied on
			// everything else are ordered by sandbox name, then session id).
			newcomer := agent.Agent{Name: "new", SessionID: "sess-0", Status: agent.StatusIdle}
			v.SetAgents([]agent.Agent{newcomer, sel})

			got := v.Selected()
			if got.SessionID != sel.SessionID || got.SandboxName != sel.SandboxName || v.Cursor() != 1 {
				t.Errorf("selected %q/%q at %d, want %q/%q at 1", got.SessionID, got.SandboxName, v.Cursor(), sel.SessionID, sel.SandboxName)
			}
		})
	}
}

func TestSetAgents_SandboxFollowedWhenLaunchSessionIDDrops(t *testing.T) {
	// A sandbox just launched carries its launch session ID; later discovery
	// reports only the sandbox name. The selection must still follow it.
	v := NewAgentsView()
	v.SetSize(160, 30)
	v.SetAgents([]agent.Agent{{Name: "box", SandboxName: "box-b", SessionID: "launch-1", Status: agent.StatusIdle}})
	v.SetCursor(0)
	newcomer := agent.Agent{Name: "new", SessionID: "sess-new", Status: agent.StatusIdle}
	v.SetAgents([]agent.Agent{newcomer, {Name: "box", SandboxName: "box-b", Status: agent.StatusIdle}})

	if got := v.Selected().SandboxName; got != "box-b" || v.Cursor() != 1 {
		t.Errorf("selected %q at %d, want box-b at 1", got, v.Cursor())
	}
}

func TestSetFilter_SelectionFollowsTheResetCursor(t *testing.T) {
	// SetFilter puts the cursor on the first row; the next refresh must keep
	// it there, not jump back to the row selected before filtering.
	v := NewAgentsView()
	v.SetSize(160, 30)
	agents := []agent.Agent{
		{PID: 100, Name: "alpha", Status: agent.StatusActive},
		virtualSub(100, "sub-1", "Explore"),
	}
	v.SetAgents(agents)
	v.SetCursor(1)
	v.SetFilter("") // matches every row
	v.SetAgents(agents)

	if v.Cursor() != 0 || v.Selected().IsSubagent() {
		t.Errorf("cursor %d on subagent=%v, want 0 on alpha", v.Cursor(), v.Selected().IsSubagent())
	}
}

func TestSetFilter_NoMatchThenMatchArrives_SelectsIt(t *testing.T) {
	// While the filter matches nothing the cursor must stay usable, so the
	// first matching agent to appear is selected.
	v := NewAgentsView()
	v.SetSize(160, 30)
	v.SetAgents([]agent.Agent{{PID: 100, Name: "alpha", Status: agent.StatusActive}})
	v.SetFilter("gamma")
	v.SetAgents([]agent.Agent{{PID: 100, Name: "alpha", Status: agent.StatusActive},
		{PID: 300, Name: "gamma", Status: agent.StatusIdle}})

	if v.Cursor() != 0 || v.Selected() == nil || v.Selected().PID != 300 {
		t.Errorf("cursor %d selected %v, want 0 on gamma", v.Cursor(), v.Selected())
	}
}

func TestSetFilter_SelectedFirstRowFollowedWhenRowsMove(t *testing.T) {
	// After filtering, the highlighted first row is the selection: a new
	// agent sorted above it must not take the highlight on the next refresh.
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", WorkingDir: "/x/alpha", Status: agent.StatusActive}
	beta := agent.Agent{PID: 200, Name: "beta", WorkingDir: "/x/beta", Status: agent.StatusActive}
	v.SetAgents([]agent.Agent{alpha, beta})
	v.SetCursor(1)
	v.SetFilter("") // cursor to alpha, the first row

	early := agent.Agent{PID: 300, Name: "aaa", WorkingDir: "/x/aaa", Status: agent.StatusActive}
	v.SetAgents([]agent.Agent{alpha, beta, early}) // sorts aaa, alpha, beta

	if got := v.Selected().PID; got != 100 || v.Cursor() != 1 {
		t.Errorf("selected PID %d at %d, want alpha (100) at 1", got, v.Cursor())
	}
}

func TestSetAgents_FallbackRowFollowedWhenRowsMove(t *testing.T) {
	// The selected subagent goes; the cursor falls back to the row now under
	// it. That row is the selection from then on: a new agent sorted above
	// it must not take the highlight on the next refresh.
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", WorkingDir: "/x/alpha", Status: agent.StatusActive}
	beta := agent.Agent{PID: 200, Name: "beta", WorkingDir: "/x/beta", Status: agent.StatusActive}
	v.SetAgents([]agent.Agent{alpha, virtualSub(100, "sub-1", "Explore"), beta})
	v.SetCursor(1)                          // the subagent
	v.SetAgents([]agent.Agent{alpha, beta}) // it ends; cursor 1 is now beta

	early := agent.Agent{PID: 300, Name: "aaa", WorkingDir: "/x/aaa", Status: agent.StatusActive}
	v.SetAgents([]agent.Agent{alpha, beta, early}) // sorts aaa, alpha, beta

	if got := v.Selected().PID; got != 200 || v.Cursor() != 2 {
		t.Errorf("selected PID %d at %d, want beta (200) at 2", got, v.Cursor())
	}
}

func TestSelectAgent_FindsEveryKindOfRow(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", SessionID: "s1", Status: agent.StatusActive}
	sub := agent.Agent{Name: "Explore", ParentPID: 100, SessionID: "s1", Status: agent.StatusActive,
		Subagent: subagent.Info{ID: "sub-1", Type: "Explore"}} // as the correlator makes it
	box := agent.Agent{Name: "box", SandboxName: "box-b", Status: agent.StatusIdle}
	agents := []agent.Agent{alpha, sub, box}
	v.SetAgents(agents) // rows: alpha, Explore, box

	for _, tc := range []struct {
		name string
		a    agent.Agent
		row  int
	}{{"parent", alpha, 0}, {"subagent", sub, 1}, {"sandbox", box, 2}} {
		if !v.SelectAgent(tc.a) || v.Cursor() != tc.row {
			t.Errorf("SelectAgent(%s): cursor %d, want %d", tc.name, v.Cursor(), tc.row)
		}
		if got := v.IndexOfSelected(v.Agents()); got < 0 || v.Agents()[got].Name != tc.a.Name {
			t.Errorf("IndexOfSelected after selecting %s = %d, want that agent", tc.name, got)
		}
	}
	if v.SelectAgent(agent.Agent{PID: 999}) {
		t.Error("SelectAgent of an agent not shown returned true")
	}
	if v.SelectAgent(agent.Agent{Name: "nameless"}) {
		t.Error("SelectAgent of an agent with no identity returned true")
	}
}

func TestSetAgents_FallbackToFirstRowIsTheSelection(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	alpha := agent.Agent{PID: 100, Name: "alpha", WorkingDir: "/x/alpha", Status: agent.StatusActive}
	v.SetAgents([]agent.Agent{alpha, virtualSub(100, "sub-1", "Explore")})
	v.SetCursor(1)
	v.SetAgents([]agent.Agent{alpha}) // the subagent ends; cursor falls back to row 0

	early := agent.Agent{PID: 300, Name: "aaa", WorkingDir: "/x/aaa", Status: agent.StatusActive}
	v.SetAgents([]agent.Agent{alpha, early}) // sorts aaa, alpha

	if got := v.Selected().PID; got != 100 || v.Cursor() != 1 {
		t.Errorf("selected PID %d at %d, want alpha (100) at 1", got, v.Cursor())
	}
}

func TestSetAgents_EmptyAfterSelection(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	v.SetAgents([]agent.Agent{{PID: 100, Name: "alpha", Status: agent.StatusActive}})
	v.SetCursor(0)
	v.SetAgents(nil)

	if v.Selected() != nil {
		t.Errorf("Selected() = %+v on an empty list, want nil", v.Selected())
	}
	if got := v.IndexOfSelected(nil); got != -1 {
		t.Errorf("IndexOfSelected on an empty list = %d, want -1", got)
	}
}

func TestIndexOfSelected_NoIdentityOrNotInList(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	nameless := agent.Agent{Name: "nameless", Status: agent.StatusIdle}
	alpha := agent.Agent{PID: 100, Name: "alpha", Status: agent.StatusIdle}
	v.SetAgents([]agent.Agent{nameless, alpha})

	v.SetCursor(0) // the nameless row: nothing to match it by
	if got := v.IndexOfSelected(v.Agents()); got != -1 {
		t.Errorf("nameless selection: IndexOfSelected = %d, want -1", got)
	}
	v.SetCursor(1) // alpha, but the list asked about does not hold it
	if got := v.IndexOfSelected([]agent.Agent{{PID: 999, Name: "other"}}); got != -1 {
		t.Errorf("selection not in list: IndexOfSelected = %d, want -1", got)
	}
	if got := v.IndexOfSelected(v.Agents()); got < 0 || v.Agents()[got].PID != 100 {
		t.Errorf("alpha selected: IndexOfSelected = %d, want alpha's index", got)
	}
}

// TestSortKey_ReordersAtOnce: s changes the order on screen when pressed, not
// at the next refresh, and the cursor stays on the session it was on.
func TestSortKey_ReordersAtOnce(t *testing.T) {
	v := NewAgentsView()
	v.SetSize(160, 30)
	v.SetAgents([]agent.Agent{
		{PID: 1, Name: "api", WorkingDir: "/src/api", Status: agent.StatusActive},
		{PID: 2, Name: "web", WorkingDir: "/src/web", Status: agent.StatusIdle},
		{PID: 3, Name: "docs", WorkingDir: "/src/docs", Status: agent.StatusWaitingPermission},
	})
	v.SetCursor(1) // web
	v.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})

	if v.SortField() != "name" {
		t.Fatalf("sort field = %q, want name", v.SortField())
	}
	var order []string
	for _, a := range v.Agents() {
		order = append(order, a.Name)
	}
	if strings.Join(order, ",") != "api,docs,web" {
		t.Errorf("order after s = %v, want api,docs,web", order)
	}
	if got := v.Selected(); got == nil || got.Name != "web" || v.Cursor() != 2 {
		t.Errorf("selected %+v at %d, want web at 2", got, v.Cursor())
	}
}
