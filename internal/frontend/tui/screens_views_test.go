package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/plugin"
)

// Golden screens of the views other than agents, one test per view or a row
// in TestScreen_Views. Names follow <view>-<state>-<W>x<H>
// (screens_coverage_test.go).

// TestScreen_Views: golden screens of the views reachable from the agents
// view with a key, after the loads that key starts (settle).
func TestScreen_Views(t *testing.T) {
	for _, tc := range []struct{ golden, key string }{
		{"costs-three-sessions-120x30", "c"},
		{"tasks-empty-120x30", "T"},
		{"sessions-empty-120x30", "S"},
		{"starred-empty-120x30", "B"},
		{"profiles-builtins-120x30", "R"},
		{"help-keys-120x30", "?"},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			h.refresh(fixtureSessions(time.Now())...)
			h.settle(h.press(tc.key))
			h.golden(tc.golden)
		})
	}
}

func TestScreen_HelpTall(t *testing.T) {
	h := newHarness(t, 120, 40)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("?")
	h.golden("help-keys-120x40")
}

// TestScreen_Logs: the trace of the selected session, from its transcript.
func TestScreen_Logs(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 120, 30)
	agents := fixtureSessions(now)
	agents[0].SessionFile = writeTranscript(t, h.home, "api", fixtureAPISession, fixtureTranscriptStart)
	h.refresh(agents...)
	h.settle(h.press("t"))
	h.golden("logs-one-session-120x30")
}

func TestScreen_Teams(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.command("teams"))
	h.golden("teams-empty-120x30")
}

// TestScreen_Health: with nothing on PATH, every harness reads as not installed.
func TestScreen_Health(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.command("health"))
	h.golden("health-nothing-installed-120x30")
}

// TestScreen_System: the System view over an empty reading (the reader is what
// cmd gives the TUI; the harness gives one that reads nothing).
func TestScreen_System(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.app.SetSystemReader(func(context.Context) controller.SystemSnapshot { return controller.SystemSnapshot{} })
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.command("system"))
	h.golden("system-empty-reading-120x30")
}

// TestScreen_Waterfall: the timeline of a session the ledger has no record of.
func TestScreen_Waterfall(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("w"))
	h.golden("waterfall-no-record-120x30")
}

// TestScreen_Plugin: a plugin whose command prints a metric row and a table.
// Its command runs through sh, the one tool put on PATH.
func TestScreen_Plugin(t *testing.T) {
	h := newHarness(t, 120, 30)
	bin := t.TempDir()
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	out := `{"m":{"items":[{"label":"Runs","value":12},{"label":"Failed","value":1}]},` +
		`"t":{"columns":["Skill","Runs"],"rows":[{"cells":["review",8]},{"cells":["deploy",4]}]}}`
	h.app.SetPluginExecutor(plugin.NewExecutor([]plugin.Plugin{{
		Name: "skills", Tab: "Skills", Command: "printf '%s' '" + out + "'",
		Panels: []plugin.Panel{
			{ID: "m", Type: plugin.PanelMetricRow, Title: "Today"},
			{ID: "t", Type: plugin.PanelTable, Title: "By skill"},
		},
	}}))
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("P"))
	h.golden("plugin-metrics-and-table-120x30")
}
