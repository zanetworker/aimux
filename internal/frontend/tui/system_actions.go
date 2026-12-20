package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
)

// SetActions gives the app what the System overview's actions are carried out by (cmd.ActionRunners) and where
// an applied action is recorded. Without them the overview offers no action.
func (a *App) SetActions(deps controller.ActionDeps, ledgerDir string) {
	a.actionDeps, a.ledgerDir = deps, ledgerDir
}

// systemActionPreviewMsg is an action's preview, made off the UI thread.
type systemActionPreviewMsg struct {
	seq     int
	action  controller.Action
	preview controller.Preview
	err     error
}

// systemActionDoneMsg is what applying an action did.
type systemActionDoneMsg struct {
	seq int
	out string
	err error
}

// actionLimit bounds a preview or an apply: an upgrade waits for the service to answer on its new build.
const actionLimit = 2 * time.Minute

// previewSystemAction asks for the preview of the selected item's action (a on the overview). An item with no
// action aimux can take says what the owner can do instead.
func (a App) previewSystemAction() (tea.Model, tea.Cmd) {
	item, ok := a.systemView.SelectedItem()
	if !ok {
		a.statusHint = "Select an item that needs you, then press a"
		return a, nil
	}
	acts := controller.ItemActions(item, a.actionDeps)
	if len(acts) == 0 {
		fix := item.Fix
		if fix == "" {
			fix = "see its page (Enter)"
		}
		a.statusHint = "No action aimux can take here; " + fix
		return a, nil
	}
	act := acts[0]
	a.statusHint = "Working out what it would do..."
	// The panel shown before is closed at once: y must never apply an action other than the one on screen.
	a.systemView.SetConfirm(nil)
	a.pendingAction = nil
	a.actionSeq++
	seq := a.actionSeq
	return a, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), actionLimit)
		defer cancel()
		p, err := act.Preview(ctx)
		return systemActionPreviewMsg{seq: seq, action: act, preview: p, err: err}
	}
}

func (a App) showSystemActionPreview(msg systemActionPreviewMsg) (tea.Model, tea.Cmd) {
	if msg.seq != a.actionSeq {
		return a, nil // for a panel that was closed, or replaced by another
	}
	a.statusHint = ""
	c := &views.SystemConfirm{Action: msg.action.Info(), Preview: msg.preview}
	if msg.err != nil {
		c.Result, c.Failed = msg.err.Error(), true
	} else {
		act := msg.action
		a.pendingAction = &act
	}
	a.systemView.SetConfirm(c)
	return a, nil
}

// answerSystemAction is y on an open action: an action that cannot be undone is asked a second time; then it is
// applied off the UI thread, against the preview shown.
func (a App) answerSystemAction() (tea.Model, tea.Cmd) {
	c := a.systemView.Confirm()
	// Only the panel on screen is answered: on a page the overview, and the panel with it, is hidden.
	if c == nil || c.Busy || c.Result != "" || a.pendingAction == nil || a.systemView.Page() != "" {
		return a, nil
	}
	if !c.Action.Reversible && !c.Second {
		c.Second = true
		a.systemView.SetConfirm(c)
		return a, nil
	}
	c.Busy = true
	a.systemView.SetConfirm(c)
	a.actionBusy++
	act, digest, dir, seq := *a.pendingAction, c.Preview.Digest, a.ledgerDir, a.actionSeq
	return a, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), actionLimit)
		defer cancel()
		out, err := controller.ApplyAction(ctx, act, digest, true, dir, time.Now())
		return systemActionDoneMsg{seq: seq, out: out, err: err}
	}
}

// showSystemActionDone shows what was done and reads the machine again, so the item it fixed leaves the list.
func (a App) showSystemActionDone(msg systemActionDoneMsg) (tea.Model, tea.Cmd) {
	a.actionBusy = max(0, a.actionBusy-1)
	result := msg.out
	if msg.err != nil {
		result = msg.err.Error()
		if msg.out != "" {
			result += " (" + msg.out + ")" // what the command said is often why
		}
	}
	if c := a.systemView.Confirm(); c != nil && msg.seq == a.actionSeq {
		a.pendingAction = nil
		c.Busy = false
		c.Result, c.Failed = result, msg.err != nil
		a.systemView.SetConfirm(c)
	} else {
		a.statusHint = "The action finished: " + result // its panel was closed meanwhile
	}
	if a.systemReader == nil {
		return a, nil
	}
	return a, a.readSystem
}
