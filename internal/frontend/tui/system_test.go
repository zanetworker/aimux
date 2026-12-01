package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zanetworker/aimux/internal/controller"
)

// deliver runs a command, or every command of a batch, and gives the app each message: opening the System view
// starts two reads side by side, the machine and the harnesses.
func deliver(a App, cmd tea.Cmd) App {
	if cmd == nil {
		return a
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, each := range batch {
			a = deliver(a, each)
		}
		return a
	}
	model, _ := a.Update(msg)
	return model.(App)
}

// :system (and M from the agents list) opens the System view and reads the machine off the UI thread; the
// reading arrives as a message and is shown; r reads again; j and k scroll.
func TestSystemView_OpensReadsAndRefreshes(t *testing.T) {
	if resolveCommand("system") != "system" {
		t.Fatal(":system is not a command")
	}
	reads := 0
	app := NewApp()
	app.width, app.height = 140, 60
	app.SetSystemReader(func(context.Context) controller.SystemSnapshot {
		reads++
		return controller.SystemSnapshot{At: time.Now(), Services: controller.StatusOverview{CLIBuild: "v0.14.0-332-gabc",
			Services: []controller.ServiceStatus{{Name: "model proxy", State: controller.ServiceOK}}}}
	})

	model, cmd := app.executeCommand("system")
	a := model.(App)
	if a.currentView != viewSystem || cmd == nil {
		t.Fatalf("view %d, a read started: %v", a.currentView, cmd != nil)
	}
	if out := a.systemView.View(); !strings.Contains(out, "Reading this machine") || reads != 0 {
		t.Fatalf("before the reading arrives (reads %d):\n%s", reads, out)
	}
	a = deliver(a, cmd)
	key := func(k string) {
		t.Helper()
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if k == "esc" {
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		}
		model, _ := a.Update(msg)
		a = model.(App)
	}
	// The reading has arrived: the screen opens on the overview, not on a page.
	if out := a.systemView.View(); reads != 1 || !strings.Contains(out, "1 service ok") || !strings.Contains(out, "2 Services") || strings.Contains(out, "SERVICE  ") {
		t.Fatalf("after the reading (reads %d):\n%s", reads, out)
	}
	// 2 opens the services page; 6 the harnesses the Health screen showed.
	key("2")
	if out := a.systemView.View(); !strings.Contains(out, "SERVICES") || !strings.Contains(out, "model proxy") {
		t.Fatalf("page 2:\n%s", out)
	}
	key("6")
	if out := a.systemView.View(); !strings.Contains(out, "HARNESSES AND SANDBOXES") {
		t.Fatalf("page 6:\n%s", out)
	}
	// Esc goes back to the overview first, and only then leaves the screen.
	key("esc")
	if a.currentView != viewSystem || a.systemView.Page() != "" {
		t.Fatalf("Esc on a page: view %d, page %q", a.currentView, a.systemView.Page())
	}
	key("esc")
	if a.currentView == viewSystem {
		t.Fatal("Esc on the overview stayed on the System view")
	}
	model, _ = a.executeCommand("system")
	a = model.(App)

	// r reads again; the screen keeps the last reading until the new one arrives.
	model, cmd = a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	a = model.(App)
	if cmd == nil || !strings.Contains(a.systemView.View(), "1 service ok") {
		t.Fatal("r did not start a read, or cleared the screen")
	}
	if deliver(a, cmd); reads != 2 {
		t.Fatalf("reads after r: %d", reads)
	}

	// M opens it from the agents list.
	fresh := NewApp()
	fresh.SetSystemReader(func(context.Context) controller.SystemSnapshot { return controller.SystemSnapshot{} })
	model, cmd = fresh.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("M")})
	if model.(App).currentView != viewSystem || cmd == nil {
		t.Fatal("M did not open the System view")
	}
}

// Without a reader (a build that wires none), the command says so and stays where it is.
func TestSystemView_NoReader(t *testing.T) {
	model, cmd := NewApp().executeCommand("system")
	if a := model.(App); a.currentView == viewSystem || cmd != nil || a.statusHint == "" {
		t.Fatalf("view %d, hint %q", a.currentView, a.statusHint)
	}
}

// A reading that arrives after a newer one is dropped: two reads can be in flight after r is pressed twice, and
// the slower one must not put older figures back on the screen.
func TestSystemView_AnOlderReadingDoesNotReplaceANewerOne(t *testing.T) {
	app := NewApp()
	app.width, app.height = 140, 60
	app.SetSystemReader(func(context.Context) controller.SystemSnapshot { return controller.SystemSnapshot{} })
	reading := func(at time.Time, name string) systemMsg {
		return systemMsg(controller.SystemSnapshot{At: at, Services: controller.StatusOverview{Services: []controller.ServiceStatus{{Name: name, State: controller.ServiceOK}}}})
	}
	now := time.Now()
	model, _ := app.Update(reading(now, "the newer reading"))
	model, _ = model.(App).Update(reading(now.Add(-time.Minute), "the older reading"))
	model.(App).systemView.OpenPage("2") // the services page names them
	if out := model.(App).systemView.View(); !strings.Contains(out, "the newer reading") || strings.Contains(out, "the older reading") {
		t.Fatalf("an older reading replaced a newer one:\n%s", out)
	}
}
