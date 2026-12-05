package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger"
)

func key(s string) tea.KeyMsg {
	if s == "esc" {
		return tea.KeyMsg{Type: tea.KeyEsc}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// run feeds a command's message (and any it leads to) back into the app, as Bubble Tea would.
func run(t *testing.T, a App, cmd tea.Cmd) App {
	t.Helper()
	for i := 0; cmd != nil && i < 5; i++ {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				if c != nil {
					a = run(t, a, c)
				}
			}
			return a
		}
		var m tea.Model
		m, cmd = a.Update(msg)
		a = m.(App)
	}
	return a
}

func press(t *testing.T, a App, k string) App {
	t.Helper()
	m, cmd := a.Update(key(k))
	return run(t, m.(App), cmd)
}

// On the System overview, a previews the selected item's action, y applies it (an action that cannot be undone
// asks y a second time, naming what stays), and what was done shows and is in the ledger.
func TestSystemView_ActOnAnItem(t *testing.T) {
	build := "450"
	snap := func(context.Context) controller.SystemSnapshot {
		svc := controller.ServiceStatus{ID: "model-proxy", Name: "model proxy", State: controller.ServiceOK}
		if build != "457" {
			svc.Attention = []controller.Attention{{Problem: "build " + build + " is older than the CLI (457)", Kind: controller.AttentionOlderBuild}}
		}
		return controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{svc}}}
	}
	ledgerDir := t.TempDir()
	app := NewApp()
	app.width, app.height = 140, 50
	app.SetSystemReader(snap)
	app.SetActions(controller.ActionDeps{Upgrade: func(_ context.Context, svc string, dry bool) (string, error) {
		if dry {
			return svc + ": " + build + " -> 457", nil
		}
		build = "457"
		return svc + ": upgraded to 457", nil
	}}, ledgerDir)
	sized, _ := app.Update(tea.WindowSizeMsg{Width: 140, Height: 50}) // as the program does at start
	m, cmd := sized.(App).executeCommand("system")
	a := run(t, m.(App), cmd)

	a = press(t, a, "a")
	out := a.View()
	for _, want := range []string{"Upgrade model-proxy to this build", "model-proxy: 450 -> 457", "y apply"} {
		if !strings.Contains(out, want) {
			t.Fatalf("after a, the screen lacks %q:\n%s", want, out)
		}
	}
	a = press(t, a, "y")
	if out := a.View(); !strings.Contains(out, "cannot be undone") || build != "450" {
		t.Fatalf("after the first y: build %s, screen:\n%s", build, out)
	}
	a = press(t, a, "y")
	if out := a.View(); build != "457" || !strings.Contains(out, "model-proxy: upgraded to 457") {
		t.Fatalf("after the second y: build %s, screen:\n%s", build, out)
	}
	lines, _, _ := ledger.ReadDir(ledgerDir)
	if len(lines) != 1 || lines[0].Kind != ledger.KindAction {
		t.Errorf("ledger = %+v", lines)
	}
	a = press(t, a, "esc")
	if strings.Contains(a.View(), "model-proxy: upgraded to 457") {
		t.Errorf("Esc did not close the action panel")
	}
}

// n cancels before anything is done; an item with no action says what to do instead.
func TestSystemView_CancelAndNoAction(t *testing.T) {
	ran := false
	app := NewApp()
	app.width, app.height = 140, 50
	app.SetSystemReader(func(context.Context) controller.SystemSnapshot {
		return controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{
			{ID: "model-proxy", Name: "model proxy", State: controller.ServiceOK,
				Attention: []controller.Attention{{Problem: "old", Kind: controller.AttentionOlderBuild}}},
			{ID: "collector", Name: "collector", State: controller.ServiceDown, Attention: []controller.Attention{{Problem: "not running", Fix: "aimux collect restart"}}},
		}}}
	})
	app.SetActions(controller.ActionDeps{Upgrade: func(_ context.Context, _ string, dry bool) (string, error) {
		if !dry {
			ran = true
		}
		return "would upgrade", nil
	}}, t.TempDir())
	sized, _ := app.Update(tea.WindowSizeMsg{Width: 140, Height: 50}) // as the program does at start
	m, cmd := sized.(App).executeCommand("system")
	a := run(t, m.(App), cmd)

	// The down collector is listed first (failures first) and has no action.
	a = press(t, a, "a")
	if !strings.Contains(a.statusHint, "aimux collect restart") {
		t.Errorf("no-action hint = %q", a.statusHint)
	}
	a = press(t, a, "j")
	a = press(t, a, "a")
	a = press(t, a, "n")
	a = press(t, a, "y")
	if ran || strings.Contains(a.View(), "would upgrade") {
		t.Errorf("after n: ran %v; the panel should be gone", ran)
	}
}

func actionApp(t *testing.T, deps controller.ActionDeps, width int) App {
	t.Helper()
	app := NewApp()
	app.SetSystemReader(func(context.Context) controller.SystemSnapshot {
		return controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{
			{ID: "model-proxy", Name: "model proxy", State: controller.ServiceOK,
				Attention: []controller.Attention{{Problem: "old", Kind: controller.AttentionOlderBuild}}}}}}
	})
	app.SetActions(deps, t.TempDir())
	sized, _ := app.Update(tea.WindowSizeMsg{Width: width, Height: 50})
	m, cmd := sized.(App).executeCommand("system")
	return run(t, m.(App), cmd)
}

func upgradeDeps(ran *int) controller.ActionDeps {
	return controller.ActionDeps{Upgrade: func(_ context.Context, _ string, dry bool) (string, error) {
		if !dry {
			*ran++
		}
		return "would upgrade", nil
	}}
}

// A preview that comes back after the owner cancelled, or after another was asked for, does not open a panel.
func TestSystemView_StalePreviewIsDropped(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	m, first := a.Update(key("a"))
	a = m.(App)
	a = press(t, a, "n")     // cancelled before the preview came back
	m, _ = a.Update(first()) // the late preview
	if m.(App).systemView.Confirm() != nil {
		t.Error("a late preview opened a panel after the owner cancelled")
	}
}

// y does nothing while a page hides the panel.
func TestSystemView_YNeedsTheVisiblePanel(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	a = press(t, a, "a")
	a = press(t, a, "2") // open a page: the panel is not on screen
	a = press(t, a, "y")
	_ = press(t, a, "y")
	if ran != 0 {
		t.Errorf("applied %d times with the panel hidden", ran)
	}
}

// Quitting while an action is being applied is refused: the upgrade would be cut off before it can roll back.
func TestSystemView_NoQuitWhileApplying(t *testing.T) {
	block := make(chan struct{})
	deps := controller.ActionDeps{Upgrade: func(_ context.Context, _ string, dry bool) (string, error) {
		if !dry {
			<-block
		}
		return "would", nil
	}}
	defer close(block)
	a := actionApp(t, deps, 140)
	a = press(t, a, "a")
	a = press(t, a, "y")
	m, _ := a.Update(key("y")) // second y: applying starts (its command is not run here)
	a = m.(App)
	m, cmd := a.Update(key("q"))
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("q quit while an action was being applied")
		}
	}
	if !strings.Contains(m.(App).statusHint, "being applied") {
		t.Errorf("hint = %q", m.(App).statusHint)
	}
}

// On a narrow terminal the warning of an action that cannot be undone is wrapped, not cut.
func TestSystemView_NarrowWarningIsWhole(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 50)
	a = press(t, a, "a")
	a = press(t, a, "y")
	flat := strings.Join(strings.Fields(ansiStrip(a.View())), " ")
	if !strings.Contains(flat, "restarting the model proxy ends the turns in flight on it") {
		t.Errorf("the warning is cut on a 50-column screen:\n%s", a.View())
	}
}

func ansiStrip(s string) string { return ansi.Strip(s) }

// a again closes the open panel at once: the action shown before is no longer the one y would apply.
func TestSystemView_NewPreviewDisarmsTheOld(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	a = press(t, a, "a")
	m, _ := a.Update(key("a")) // a second preview asked for; it has not come back
	a = m.(App)
	if a.systemView.Confirm() != nil || a.pendingAction != nil {
		t.Fatal("the old panel stays armed while a new preview is on its way")
	}
	m, cmd := a.Update(key("y"))
	_ = run(t, m.(App), cmd)
	if ran != 0 {
		t.Errorf("y applied %d times with no panel", ran)
	}
}

// Two applies in flight: quitting stays refused until both have finished.
func TestSystemView_QuitGuardCountsApplies(t *testing.T) {
	a := NewApp()
	a.actionBusy = 2
	m, _ := a.showSystemActionDone(systemActionDoneMsg{out: "one done"})
	a = m.(App)
	m, cmd := a.Update(key("q"))
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("quit with an apply still running")
		}
	}
	if !strings.Contains(m.(App).statusHint, "being applied") {
		t.Errorf("hint = %q", m.(App).statusHint)
	}
}

// Once every apply has finished, quitting is allowed again; a result for a panel that was closed is said in the
// status line.
func TestSystemView_QuitAllowedAfterApplies(t *testing.T) {
	a := NewApp()
	a.actionBusy = 1
	m, _ := a.showSystemActionDone(systemActionDoneMsg{seq: 99, out: "one done"})
	a = m.(App)
	if a.actionBusy != 0 || !strings.Contains(a.statusHint, "The action finished: one done") {
		t.Fatalf("busy %d, hint %q", a.actionBusy, a.statusHint)
	}
	if _, cmd := a.Update(key("q")); cmd == nil {
		t.Fatal("q did not quit once nothing was being applied")
	} else if _, quit := cmd().(tea.QuitMsg); !quit {
		t.Error("q did not quit once nothing was being applied")
	}
}
