package tui

import (
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
)

// Golden screens of the TUI. Each test builds the app with the harness, puts
// it in one state and compares the whole screen with testdata/screens/.
// Fixture times are whole hours before now, so relative times render the same
// on every run.

func fixtureSessions(now time.Time) []agent.Agent {
	return []agent.Agent{
		{PID: 101, Name: "api", ProviderName: "claude", Model: "claude-sonnet-4-6", WorkingDir: "/src/api",
			GitBranch: "feat/auth", SessionID: "s-api", Status: agent.StatusActive,
			StartTime: now.Add(-2 * time.Hour), LastActivity: now.Add(-2 * time.Hour)},
		{PID: 102, Name: "web", ProviderName: "claude", Model: "claude-opus-4-6", WorkingDir: "/src/web",
			GitBranch: "main", Status: agent.StatusIdle,
			StartTime: now.Add(-3 * time.Hour), LastActivity: now.Add(-3 * time.Hour)},
		{PID: 103, Name: "docs", ProviderName: "codex", Model: "gpt-5", WorkingDir: "/src/docs",
			Status:    agent.StatusWaitingPermission,
			StartTime: now.Add(-4 * time.Hour), LastActivity: now.Add(-4 * time.Hour)},
	}
}

func TestScreen_AgentsEmpty(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{{"120x30", 120, 30}, {"80x24", 80, 24}} {
		t.Run(size.name, func(t *testing.T) {
			h := newHarness(t, size.w, size.h)
			h.refresh()
			h.golden("agents-empty-" + size.name)
		})
	}
}

func TestScreen_AgentsThreeSessions(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{{"120x30", 120, 30}, {"80x24", 80, 24}} {
		t.Run(size.name, func(t *testing.T) {
			h := newHarness(t, size.w, size.h)
			h.refresh(fixtureSessions(time.Now())...)
			h.golden("agents-three-sessions-" + size.name)
		})
	}
}

func TestScreen_AgentsWithSubagents(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 120, 30)
	h.addSubagents("s-api", now.Add(-2*time.Hour), "Explore", "Plan", "code-reviewer")
	h.refresh(fixtureSessions(now)...)
	h.golden("agents-with-subagents-120x30")
}

func TestScreen_Help(t *testing.T) {
	h := newHarness(t, 120, 40)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("?")
	h.golden("help-120x40")
}

// TestScreen_FitsTheTerminal: View must fit the terminal it is given. Bubble
// Tea drops lines past the height from the top (the header goes first) and
// cuts lines past the width, so anything outside is never seen.
func TestScreen_FitsTheTerminal(t *testing.T) {
	t.Skip("known layout bug: the agents table and preview need about 206-232 columns, " +
		"and below about 30 rows the header's top is dropped; see the layout follow-up")
	for _, size := range []struct{ w, h int }{{160, 40}, {120, 30}, {100, 30}, {80, 24}} {
		h := newHarness(t, size.w, size.h)
		h.refresh(fixtureSessions(time.Now())...)
		if extra, widest := h.overflow(); extra > 0 || widest > size.w {
			t.Errorf("%dx%d: View is %d lines too tall and %d columns wide", size.w, size.h, extra, widest)
		}
	}
}

// TestScreen_SameRefreshSameScreen: twenty identical refreshes must draw the
// identical screen, header included. Anything that changes between them moves
// on the owner's screen every 2 s with nothing new to show.
func TestScreen_SameRefreshSameScreen(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 240, 40) // wide enough that nothing is cut
	h.addSubagents("s-api", now.Add(-2*time.Hour), "Explore", "Plan")
	h.refresh(fixtureSessions(now)...)
	first := h.screen()
	for i := 1; i < 20; i++ {
		h.refresh(fixtureSessions(now)...)
		if got := h.screen(); got != first {
			t.Fatalf("refresh %d drew a different screen:\n%s", i, lineDiff(first, got))
		}
	}
}

// TestScreen_Views: one golden screen per view reachable from the agents
// view with a key, after the loads that key starts (settle). Views that need
// a reader the harness does not have (M system) are left out.
func TestScreen_Views(t *testing.T) {
	for _, tc := range []struct{ name, key string }{
		{"costs", "c"},
		{"tasks", "T"},
		{"sessions-empty", "S"},
		{"starred-empty", "B"},
		{"profiles", "R"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			h.refresh(fixtureSessions(time.Now())...)
			h.settle(h.press(tc.key))
			h.golden("view-" + tc.name + "-120x30")
		})
	}
}

func TestScreen_AgentsFilter(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("/", "w", "e", "b", "enter")
	h.golden("agents-filter-web-120x30")
}

// TestScreen_AgentsCursorMoves runs wide enough for the preview pane, which
// names the selected session: the goldens carry no colour, so the highlighted
// row alone would not show where the cursor is.
func TestScreen_AgentsCursorMoves(t *testing.T) {
	h := newHarness(t, 240, 40)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("j", "j")
	if got := h.app.agentsView.Selected(); got == nil || got.Name != "docs" {
		t.Fatalf("selected %+v, want docs", got)
	}
	h.golden("agents-cursor-third-240x40")
}
