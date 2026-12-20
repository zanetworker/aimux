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
	h := newHarness(t, width, 50)
	app := h.app
	app.SetSystemReader(func(context.Context) controller.SystemSnapshot {
		return controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{Services: []controller.ServiceStatus{
			{ID: "model-proxy", Name: "model proxy", State: controller.ServiceOK,
				Attention: []controller.Attention{{Problem: "old", Kind: controller.AttentionOlderBuild}}}}}}
	})
	app.SetActions(deps, t.TempDir())
	m, cmd := app.executeCommand("system")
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

// While an action panel is open on the overview, the footer names the keys that answer it, not the overview's
// (#348): y and n while it asks, then Esc once it is done, and the overview's keys again once it is closed.
func TestSystemView_FooterFollowsTheActionPanel(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	if got := a.viewKeysHint(); got != systemOverviewKeysHint {
		t.Fatalf("overview footer = %q", got)
	}
	a = press(t, a, "a")
	if a.systemView.Confirm() == nil {
		t.Fatal("a opened no panel")
	}
	if got := a.viewKeysHint(); got != "y:apply  n/Esc:cancel  j/k:scroll" {
		t.Errorf("footer with the panel open = %q, want %q", got, "y:apply  n/Esc:cancel  j/k:scroll")
	}
	if bar := ansi.Strip(a.renderStatusBar()); !strings.Contains(bar, "y:apply") || strings.Contains(bar, "Esc:back") {
		t.Errorf("status bar with the panel open = %q", bar)
	}
	a = press(t, a, "y") // the upgrade cannot be undone: asked a second time
	if got := a.viewKeysHint(); got != "y:confirm  n/Esc:cancel  j/k:scroll" {
		t.Errorf("footer on the second ask = %q, want %q", got, "y:confirm  n/Esc:cancel  j/k:scroll")
	}
	if screen := ansi.Strip(a.View()); !strings.Contains(screen, "y confirm  n/Esc cancel") || !strings.Contains(screen, "y:confirm  n/Esc:cancel  j/k:scroll") {
		t.Errorf("second confirmation missing from header or footer:\n%s", screen)
	}
	a = press(t, a, ":")
	if !a.commandMode || strings.Contains(ansi.Strip(a.View()), "y confirm") {
		t.Fatal("command input should own the header shortcuts")
	}
	a = press(t, a, "esc")
	if a.commandMode || !strings.Contains(ansi.Strip(a.View()), "y confirm") {
		t.Fatal("leaving command input did not restore the confirmation hints")
	}
	// The second y starts applying; before its command is run the panel is busy, and y/n no longer answer it.
	m, cmd := a.Update(key("y"))
	a = m.(App)
	if c := a.systemView.Confirm(); c == nil || !c.Busy || ran != 0 {
		t.Fatalf("after the second y, before applying: ran %d, panel %+v", ran, c)
	}
	if got := a.viewKeysHint(); got != "Esc:close  j/k:scroll" {
		t.Errorf("footer while applying = %q, want %q", got, "Esc:close  j/k:scroll")
	}
	if bar := ansi.Strip(a.renderStatusBar()); strings.Contains(bar, "y:") || strings.Contains(bar, "cancel") {
		t.Errorf("status bar while applying = %q", bar)
	}
	a = run(t, a, cmd)
	if ran != 1 || a.systemView.Confirm() == nil || a.systemView.Confirm().Result == "" {
		t.Fatalf("after the second y: ran %d, panel %+v", ran, a.systemView.Confirm())
	}
	if got := a.viewKeysHint(); got != "Esc:close  j/k:scroll" {
		t.Errorf("footer once done = %q, want %q", got, "Esc:close  j/k:scroll")
	}
	a = press(t, a, "esc")
	if got := a.viewKeysHint(); got != systemOverviewKeysHint {
		t.Errorf("footer after Esc closed the panel = %q", got)
	}
	a = press(t, a, "a")
	a = press(t, a, "n")
	if got := a.viewKeysHint(); got != systemOverviewKeysHint {
		t.Errorf("footer after n cancelled = %q", got)
	}
}

// The footer says n/Esc:cancel, so Esc cancels the panel even while an agents filter, not shown on the System
// view, is set: it is not spent clearing that filter while the second confirmation stays armed for another y.
func TestSystemView_EscCancelsThePanelWithAnAgentFilterSet(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	a.filterInput.SetValue("foo")
	a.agentsView.SetFilter("foo")
	a = press(t, a, "a")
	a = press(t, a, "y") // the upgrade cannot be undone: asked a second time
	if got := a.viewKeysHint(); got != "y:confirm  n/Esc:cancel  j/k:scroll" {
		t.Fatalf("footer on the second ask = %q", got)
	}
	a = press(t, a, "esc")
	if a.systemView.Confirm() != nil {
		t.Fatalf("Esc left the panel open: %+v", a.systemView.Confirm())
	}
	if a.currentView != viewSystem {
		t.Errorf("Esc left the System view")
	}
	a = press(t, a, "y")
	if ran != 0 {
		t.Errorf("the upgrade ran %d times after Esc cancelled it", ran)
	}
	if got := a.filterInput.Value(); got != "foo" {
		t.Errorf("Esc on the panel changed the agents filter to %q", got)
	}
}

// Only the action panel's Esc comes ahead of clearing the agents filter; Esc on a page with no panel open keeps its
// order, clearing the filter first and going back to the overview on the next Esc. This pins that the panel fix
// above did not also move going back from a page.
func TestSystemView_EscOnAPageWithAnAgentFilterSet(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	a.filterInput.SetValue("foo")
	a.agentsView.SetFilter("foo")
	a = press(t, a, "2")
	if a.systemView.Page() == "" {
		t.Fatal("2 opened no page")
	}
	a = press(t, a, "esc")
	if got := a.filterInput.Value(); got != "" {
		t.Errorf("first Esc on a page left the agents filter %q", got)
	}
	if a.currentView != viewSystem || a.systemView.Page() == "" {
		t.Fatalf("first Esc on a page: view %d, page %q; want the page kept while the filter is cleared", a.currentView, a.systemView.Page())
	}
	a = press(t, a, "esc")
	if a.currentView != viewSystem || a.systemView.Page() != "" {
		t.Fatalf("second Esc on a page: view %d, page %q; want the overview", a.currentView, a.systemView.Page())
	}
}

func TestScreen_SystemConfirmation(t *testing.T) {
	h := newHarness(t, 120, 18)
	ran := 0
	h.app = actionApp(t, upgradeDeps(&ran), 120)
	h.send(tea.WindowSizeMsg{Width: 120, Height: 18})
	h.settle(h.press("a"))
	h.app.systemView.Confirm().Preview.Text = "aimux upgrade to build 782 (dry run, nothing was changed)\n\nSERVICE      RESULT    BUILD\nmodel proxy  upgrade   780 -> 782\n\nNOTES\nremote serve: not moved by upgrade yet\nremote serve: Wingman fallback may delay restart\ntool gateway: not moved by upgrade yet"
	h.app.systemView.SetSize(120, 6)
	if !strings.Contains(h.app.systemView.View(), "780 -> 782") {
		t.Error("the initial prompt pushed the build row off a short screen")
	}
	h.settle(h.press("y"))
	h.press("j", "j", "j", "k", "k", "k")
	screen := h.screen()
	for _, text := range []string{"Upgrade model-proxy", "This cannot be undone", "in flight on it.", "y:confirm"} {
		if !strings.Contains(screen, text) {
			t.Fatalf("missing %q after scrolling back:\n%s", text, screen)
		}
	}
	h.golden("system-confirm-120x18")
	// The panel gets the full content area on a short terminal.
	h.app.systemView.SetSize(120, 7)
	if !strings.Contains(h.app.systemView.View(), "Upgrade model-proxy") {
		t.Error("the preview scrolled off a short screen")
	}
	c := h.app.systemView.Confirm()
	c.Result = "service restarted"
	if !strings.Contains(h.screen(), "Done: service restarted") {
		t.Error("long preview hid success")
	}
	c.Failed, c.Result = true, "service unavailable"
	if !strings.Contains(h.screen(), "Not done: service unavailable") {
		t.Error("long preview hid failure")
	}
	h.press("esc")
	h.settle(h.press("a"))
	if screen := h.screen(); !strings.Contains(screen, "Upgrade model-proxy") || !strings.Contains(screen, "y:apply") {
		t.Fatal("moving behind the panel lost the selected upgrade")
	}
}

func TestSystemView_EscDoesNotReviveAnOlderPreview(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 120)
	m, delayed := a.Update(key("a"))
	a = press(t, m.(App), "a")
	a = press(t, a, "esc")
	a = run(t, a, delayed)
	if a.systemView.Confirm() != nil {
		t.Fatal("an earlier preview reopened after Esc")
	}
}

func TestSystemView_ScrollLongActionOnShortScreen(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 120)
	a = press(t, a, "a")
	c := a.systemView.Confirm()
	c.Preview.Text = strings.Repeat("upgrade details\n", 12) + "last note"
	v := a.systemView
	v.SetSize(120, 4)
	for range 15 {
		a = press(t, a, "j")
	}
	if !strings.Contains(v.View(), "last note") {
		t.Error("cannot scroll to the end of the preview")
	}
	a = press(t, a, "y")
	if got := v.View(); !strings.Contains(got, "Upgrade model-proxy") || !strings.Contains(got, "in flight on it.") {
		t.Errorf("the warning must start at the top: %s", got)
	}
	a = press(t, a, "j")
	if strings.Contains(v.View(), "Upgrade model-proxy") {
		t.Error("confirmation did not scroll")
	}
	a = press(t, a, "k")
	if !strings.Contains(v.View(), "Upgrade model-proxy") || !strings.Contains(a.viewKeysHint(), "j/k:scroll") {
		t.Error("missing action or scroll hint")
	}
}

func TestSystemView_KillOwnsConfirmationDuringRefresh(t *testing.T) {
	ran := 0
	a := actionApp(t, upgradeDeps(&ran), 140)
	a.agentsView.SetAgents(fixtureSessions(time.Now()))
	a = press(t, a, "a")
	a = press(t, a, "y")
	m, _ := a.executeCommand("kill")
	a = m.(App)
	if !a.killConfirm || a.killTarget == nil {
		t.Fatal("missing kill target")
	}
	prompt := a.statusHint
	a = run(t, a, a.readSystem)
	screen := ansi.Strip(a.View())
	if a.viewKeysHint() != "n:cancel" || !strings.Contains(screen, prompt) || strings.Contains(screen, "y confirm  n/Esc cancel") || strings.Contains(screen, "y to go ahead") {
		t.Errorf("expected only kill prompt %q after refresh:\n%s", prompt, screen)
	}
}
