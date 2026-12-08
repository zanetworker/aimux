package tui

import (
	"strings"
	"testing"
	"time"
)

// Golden screens of the agents view (the list, the preview, the header) and
// its overlays, plus the checks that hold for every refresh: the screen fits
// the terminal, and the same refresh draws the same screen. Names follow
// <view>-<state>-<W>x<H> (screens_coverage_test.go).

func TestScreen_AgentsEmpty(t *testing.T) {
	for _, size := range []struct {
		golden string
		w, h   int
	}{{"agents-empty-120x30", 120, 30}, {"agents-empty-80x24", 80, 24}} {
		t.Run(size.golden, func(t *testing.T) {
			h := newHarness(t, size.w, size.h)
			h.refresh()
			h.golden(size.golden)
		})
	}
}

func TestScreen_AgentsThreeSessions(t *testing.T) {
	for _, size := range []struct {
		golden string
		w, h   int
	}{
		{"agents-three-sessions-160x40", 160, 40}, {"agents-three-sessions-120x30", 120, 30},
		{"agents-three-sessions-100x30", 100, 30}, {"agents-three-sessions-80x24", 80, 24},
	} {
		t.Run(size.golden, func(t *testing.T) {
			h := newHarness(t, size.w, size.h)
			h.refresh(fixtureSessions(time.Now())...)
			h.golden(size.golden)
		})
	}
}

func TestScreen_AgentsWithSubagents(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 120, 30)
	h.addSubagents(fixtureAPISession, now.Add(-2*time.Hour), "Explore", "Plan", "code-reviewer")
	h.refresh(fixtureSessions(now)...)
	h.golden("agents-with-subagents-120x30")
}

// TestScreen_FitsTheTerminal: every view's View fits the terminal it is
// given. Bubble Tea drops lines past the height from the top (the header goes
// first) and cuts lines past the width, so anything outside is never seen.
func TestScreen_FitsTheTerminal(t *testing.T) {
	for _, size := range []struct{ w, h int }{{160, 40}, {120, 30}, {100, 30}, {80, 24}} {
		for _, key := range []string{"", "c", "T", "S", "B", "R", "?", "w"} {
			h := newHarness(t, size.w, size.h)
			agents := fixtureSessions(time.Now())
			h.addSubagents(fixtureAPISession, time.Now().Add(-2*time.Hour), "Explore", "Plan")
			h.refresh(agents...)
			if key != "" {
				h.settle(h.press(key))
			}
			if extra, widest := h.overflow(); extra > 0 || widest > size.w {
				t.Errorf("%dx%d after %q: View is %d lines too tall and %d columns wide", size.w, size.h, key, extra, widest)
			}
		}
	}
}

// TestScreen_SameRefreshSameScreen: twenty identical refreshes must draw the
// identical screen, header included. Anything that changes between them moves
// on the owner's screen every 2 s with nothing new to show.
func TestScreen_SameRefreshSameScreen(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 240, 40) // wide enough that nothing is cut
	h.addSubagents(fixtureAPISession, now.Add(-2*time.Hour), "Explore", "Plan")
	h.refresh(fixtureSessions(now)...)
	first := h.screen()
	for i := 1; i < 20; i++ {
		h.refresh(fixtureSessions(now)...)
		if got := h.screen(); got != first {
			t.Fatalf("refresh %d drew a different screen:\n%s", i, lineDiff(first, got))
		}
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

// Overlays of the agents view: each is the agents screen with something on top
// or in the hint line. None is confirmed, so nothing acts.
func TestScreen_AgentsOverlays(t *testing.T) {
	for _, tc := range []struct {
		golden string
		keys   []string
	}{
		{"agents-command-typing-120x30", []string{":", "s", "y", "s"}},
		{"agents-filter-typing-120x30", []string{"/", "w", "e"}},
		{"agents-kill-confirm-120x30", []string{"x"}},
		{"agents-sorted-by-name-120x30", []string{"s"}},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			h.refresh(fixtureSessions(time.Now())...)
			h.press(tc.keys...)
			h.golden(tc.golden)
		})
	}
}

func TestScreen_AgentsLauncher(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.command("new"))
	h.golden("agents-launcher-120x30")
}

// TestScreen_SortedThenRefreshedSameScreen: after s, a refresh with the same
// agents draws the same screen. Sorting by cost here ties every fixture row
// ($0), so the order comes from the tie-breaker alone.
func TestScreen_SortedThenRefreshedSameScreen(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 240, 40)
	h.refresh(fixtureSessions(now)...)
	h.press("s", "s") // name, then cost
	sorted := h.screen()
	h.refresh(fixtureSessions(now)...)
	if got := h.screen(); got != sorted {
		t.Fatalf("a refresh after sorting moved the rows:\n%s", lineDiff(sorted, got))
	}
}

func TestScreen_AgentsPopulatedPreview(t *testing.T) {
	h := newHarness(t, 100, 30)
	agents := fixtureSessions(time.Now())
	a := &agents[0]
	a.PermissionMode = "default"
	a.GitBranch = "feature/long-branch-name-with-a-distinct-ending"
	a.TokensIn = 120000
	a.TokensOut = 3000
	h.refresh(agents...)
	screen := h.screen()
	for _, want := range []string{"Mode: default", "ending", "120.0K", "3.0K"} {
		if !strings.Contains(screen, want) {
			t.Errorf("missing %q in populated preview:\n%s", want, screen)
		}
	}
	if t.Failed() {
		return
	}
	h.golden("agents-populated-preview-100x30")
}

// TestScreen_PreviewFollowsNewestTurnUnderAWrappedHeader: at 100 columns a long
// branch, the permission mode and the token counts wrap the preview's header
// over more rows; the trace below it is sized to what is left, so the newest
// turn the preview follows stays on screen.
func TestScreen_PreviewFollowsNewestTurnUnderAWrappedHeader(t *testing.T) {
	h := newHarness(t, 100, 30)
	agents := fixtureSessions(time.Now())
	a := &agents[0]
	a.PermissionMode = "default"
	// A branch long enough to wrap over four rows at the preview's 40 columns: the header is then
	// taller than the 11 rows the trace used to assume.
	a.GitBranch = "feature/a-very-long-branch-name-that-wraps-over-several-rows-of-the-preview-pane-end"
	a.TokensIn, a.TokensOut = 120000, 3000
	a.SessionFile = writeClaudeTranscript(t, t.TempDir(), "long.jsonl", 30, 10)
	h.settle(h.refresh(agents...))
	screen := h.screen()
	// Turns are numbered from 1; the 30th is the newest.
	if !strings.Contains(screen, "Turn 30") {
		t.Fatalf("the newest turn (Turn 30) is not on screen:\n%s", screen)
	}
	if extra, widest := h.overflow(); extra > 0 || widest > 100 {
		t.Errorf("View is %d lines too tall, %d wide", extra, widest)
	}
}
