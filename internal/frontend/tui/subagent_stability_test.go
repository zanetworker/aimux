package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/cache"
	"github.com/zanetworker/aimux/internal/debuglog"
	aimuxotel "github.com/zanetworker/aimux/internal/otel"
	"github.com/zanetworker/aimux/internal/spawn"
	"github.com/zanetworker/aimux/internal/subagent"
)

// TestRefresh_SubagentRowsStayPut feeds the same agents through ten discovery
// refreshes with no new telemetry in between. The agents table must render
// identically every time: subagent rows neither blink out nor reshuffle.
func TestRefresh_SubagentRowsStayPut(t *testing.T) {
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)

	base := time.Now().Add(-time.Hour)
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	types := []string{"Explore", "Plan", "general-purpose", "code-reviewer"}
	for i, typ := range types {
		app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "span-" + typ,
			Start:    base.Add(time.Duration(i+1) * time.Second),
			Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
			Subagent: subagent.Info{ID: "id-" + typ, Type: typ}})
	}

	discovered := func() instancesMsg {
		return instancesMsg{
			{PID: 100, Name: "alpha", SessionID: "s1", Status: agent.StatusActive, LastActivity: base},
			{PID: 200, Name: "beta", Status: agent.StatusIdle, LastActivity: base},
		}
	}

	var first string
	for tick := 0; tick < 10; tick++ {
		m, _ := app.Update(discovered())
		app = m.(App)
		screen := app.agentsView.View()
		if tick == 0 {
			first = screen
			for _, typ := range types {
				if !strings.Contains(screen, typ) {
					t.Fatalf("first refresh does not show subagent %q:\n%s", typ, screen)
				}
			}
			continue
		}
		if screen != first {
			t.Fatalf("refresh %d changed the screen with nothing new.\nfirst:\n%s\nnow:\n%s", tick, first, screen)
		}
	}
}

// TestRefresh_VirtualSubagentNoFalseFinish: a PID-less remote agent and an
// in-process subagent both have PID 0. The subagent's Active status must not
// be taken for the remote agent's previous status, or the idle remote agent
// looks newly finished on every refresh.
func TestRefresh_VirtualSubagentNoFalseFinish(t *testing.T) {
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	base := time.Now().Add(-time.Hour)
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "sub", Start: base.Add(time.Second),
		Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
		Subagent: subagent.Info{ID: "id-explore", Type: "Explore"}})

	for tick := 0; tick < 3; tick++ {
		m, _ := app.Update(instancesMsg{
			{PID: 100, Name: "local", SessionID: "s1", Status: agent.StatusActive, LastActivity: base},
			{Name: "remote", SandboxName: "box", Status: agent.StatusIdle, LastActivity: base},
		})
		app = m.(App)
	}
	if len(app.doneTimestamps) != 0 {
		t.Errorf("doneTimestamps = %v, want none: nothing finished", app.doneTimestamps)
	}
}

// privateTmux points tmux at a server of the test's own (TMUX_TMPDIR, TMUX
// unset) holding the given sessions, so nothing reaches the owner's server.
// The server starts with no config (-f /dev/null: none of the owner's hooks or
// plugins) and each session runs a plain sleep. The socket directory is short:
// macOS limits socket paths to 104 bytes.
func privateTmux(t *testing.T, sessions ...string) (alive func(name string) bool) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir, err := os.MkdirTemp("/tmp", "atmx")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	t.Cleanup(func() {
		_ = exec.Command("tmux", "kill-server").Run()
		_ = os.RemoveAll(dir)
	})
	for _, name := range sessions {
		if out, err := exec.Command("tmux", "-f", "/dev/null", "new-session", "-d", "-s", name, "sleep", "600").CombinedOutput(); err != nil { // #nosec G204 -- fixed tmux argv; names are the test's own constants
			t.Fatalf("start tmux session %s: %v: %s", name, err, out)
		}
	}
	return func(name string) bool {
		return exec.Command("tmux", "has-session", "-t", "="+name).Run() == nil // #nosec G204 -- fixed tmux argv; names are the test's own constants
	}
}

// refreshWithTmux is one discovery refresh in which only aimux-live has an agent.
func refreshWithTmux() instancesMsg {
	return instancesMsg{
		{PID: 100, Name: "a", TMuxSession: "aimux-live", Status: agent.StatusIdle},
		{PID: 200, Name: "b", Status: agent.StatusIdle},
	}
}

// TestRefresh_TestAppLeavesTmuxAlone: an App built as tests build it must not
// kill aimux tmux sessions, even ones no agent owns.
func TestRefresh_TestAppLeavesTmuxAlone(t *testing.T) {
	alive := privateTmux(t, "aimux-live", "aimux-orphan")
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	app.Update(refreshWithTmux())

	for _, name := range []string{"aimux-live", "aimux-orphan"} {
		if !alive(name) {
			t.Errorf("%s was killed by a test App's refresh", name)
		}
	}
}

// TestRefresh_GivenCleanupKillsOnlyOrphans: with NewApp's cleanup, a refresh
// kills the aimux session no agent owns and keeps the one that is live.
func TestRefresh_GivenCleanupKillsOnlyOrphans(t *testing.T) {
	alive := privateTmux(t, "aimux-live", "aimux-orphan", "other")
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	app.tmuxCleanup = spawn.CleanupOrphanedSessions
	app.Update(refreshWithTmux())

	if alive("aimux-orphan") {
		t.Error("aimux-orphan survived; the cleanup should have killed it")
	}
	if !alive("aimux-live") {
		t.Error("aimux-live was killed though an agent owns it")
	}
	if !alive("other") {
		t.Error("a session not named aimux-* was killed")
	}
}

// TestRefresh_CacheWrittenOnlyWhenGiven: a test App saves no startup cache; one
// given a path writes the refresh there.
func TestRefresh_CacheWrittenOnlyWhenGiven(t *testing.T) {
	if app := newTestAppForPending(nil); app.cachePath != "" {
		t.Fatalf("test App has cachePath %q, want none", app.cachePath)
	}
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	app.cachePath = filepath.Join(t.TempDir(), "last-seen.json")
	app.Update(refreshWithTmux())

	waitFor(t, "cache written to "+app.cachePath, func() bool {
		saved, _ := cache.Load(app.cachePath)
		return len(saved) == 2
	})
}

// TestRefresh_CacheSaveFailureLogged: a save that fails says so in the debug log.
func TestRefresh_CacheSaveFailureLogged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	debuglog.Close()
	debuglog.Init()
	t.Cleanup(debuglog.Close)

	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	app.cachePath = filepath.Join(notADir, "last-seen.json") // parent is a file: save fails
	app.Update(refreshWithTmux())

	waitFor(t, "cache failure in the debug log", func() bool {
		b, _ := os.ReadFile(filepath.Join(home, ".aimux", "debug.log")) // #nosec G304 -- path under the test's own temp HOME
		return strings.Contains(string(b), "cache save failed")
	})
}

// TestRefresh_HeaderCountsSessionsNotSubagentRows: subagent rows made from
// telemetry carry no live status of their own, so an idle session whose
// subagents have finished must not read as working.
func TestRefresh_HeaderCountsSessionsNotSubagentRows(t *testing.T) {
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	app.headerView.SetWidth(160)
	base := time.Now().Add(-time.Hour)
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	for i, typ := range []string{"Explore", "Plan", "Review", "Build"} {
		app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "span-" + typ,
			Start:    base.Add(time.Duration(i+1) * time.Second),
			Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
			Subagent: subagent.Info{ID: "id-" + typ, Type: typ}})
	}
	m, _ := app.Update(instancesMsg{{PID: 100, Name: "alpha", SessionID: "s1", Status: agent.StatusIdle, LastActivity: base}})
	app = m.(App)

	header := app.headerView.View()
	if !strings.Contains(header, "0 working") {
		t.Errorf("header should show 0 working for one idle session, got:\n%s", header)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestAttendKey_SelectsTheAgentItNames: the list a sorts (active subagent
// first) and the rows on screen (parent above its subagents) differ, so a
// must select the agent by identity, not by its index in the list.
func TestAttendKey_SelectsTheAgentItNames(t *testing.T) {
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	base := time.Now().Add(-time.Hour)
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "sub", Start: base.Add(time.Second),
		Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
		Subagent: subagent.Info{ID: "id-explore", Type: "Explore"}})
	m, _ := app.Update(instancesMsg{{PID: 100, Name: "alpha", WorkingDir: "/x/alpha", SessionID: "s1", Status: agent.StatusIdle, LastActivity: base}})
	app = m.(App)
	app.agentsView.SetCursor(1) // the subagent row, so a must move

	m, _ = app.Update(keyMsg("a"))
	app = m.(App)

	got := app.agentsView.Selected()
	if got == nil || got.PID != 100 || got.IsSubagent() {
		t.Errorf("a selected %+v, want the idle session alpha (PID 100)", got)
	}
}

// TestAttendKey_CyclesFromTheSelection: with two idle sessions, a moves from
// the selected one to the other, counting from the selection's place in the
// agent list rather than its row on screen.
func TestAttendKey_CyclesFromTheSelection(t *testing.T) {
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	base := time.Now().Add(-time.Hour)
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "root", Start: base,
		Attrs: map[string]any{"gen_ai.conversation.id": "s1"}})
	app.otelStore.Add(&aimuxotel.Span{TraceID: "t", SpanID: "sub", Start: base.Add(time.Second),
		Attrs:    map[string]any{"gen_ai.conversation.id": "s1"},
		Subagent: subagent.Info{ID: "id-explore", Type: "Explore"}})
	m, _ := app.Update(instancesMsg{
		{PID: 100, Name: "alpha", WorkingDir: "/x/alpha", SessionID: "s1", Status: agent.StatusIdle, LastActivity: base},
		{PID: 200, Name: "beta", WorkingDir: "/x/beta", Status: agent.StatusIdle, LastActivity: base},
	})
	app = m.(App)
	app.agentsView.SetCursor(0) // alpha; rows: alpha, its subagent, beta

	for i, want := range []int{200, 100, 200} {
		m, _ = app.Update(keyMsg("a"))
		app = m.(App)
		if got := app.agentsView.Selected(); got == nil || got.PID != want {
			t.Fatalf("press %d selected %+v, want PID %d", i+1, got, want)
		}
	}
}

// TestAttendKey_TargetFirstInList: the agent a picks may be the first in the
// agent list.
func TestAttendKey_TargetFirstInList(t *testing.T) {
	app := newTestAppForPending(nil)
	app.agentsView.SetSize(160, 30)
	m, _ := app.Update(instancesMsg{
		{PID: 100, Name: "alpha", WorkingDir: "/x/alpha", Status: agent.StatusIdle},
		{PID: 200, Name: "beta", WorkingDir: "/x/beta", Status: agent.StatusIdle},
	})
	app = m.(App)
	app.agentsView.SetCursor(1) // beta; the next idle one wraps to alpha, index 0

	m, _ = app.Update(keyMsg("a"))
	app = m.(App)
	if got := app.agentsView.Selected(); got == nil || got.PID != 100 {
		t.Errorf("a selected %+v, want alpha (PID 100)", got)
	}
}
