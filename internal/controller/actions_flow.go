package controller

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ActionInfo is an action as a front lists it: what it is called, what it acts on, and whether it can be undone.
type ActionInfo struct {
	ID         string `json:"id"`
	Item       string `json:"item"`
	Label      string `json:"label"`
	Reversible bool   `json:"reversible"`
	Undo       string `json:"undo,omitempty"`
}

// Info is the action as a front lists it.
func (a Action) Info() ActionInfo {
	return ActionInfo{ID: a.ID, Item: a.Item, Label: a.Label, Reversible: a.Reversible, Undo: a.Undo}
}

// OverviewActions lists every action the overview's items offer, in the items' order. Never nil.
func OverviewActions(o Overview, deps ActionDeps) []ActionInfo {
	out := []ActionInfo{}
	for _, n := range o.NeedsYou {
		for _, a := range ItemActions(n, deps) {
			out = append(out, a.Info())
		}
	}
	return out
}

// ErrUndoNotConfirmed is an apply of an action that cannot be undone without its second confirmation.
var ErrUndoNotConfirmed = errors.New("this cannot be undone; confirm it a second time")

// ApplyAction is the apply every front uses (aimux findings --fix, the TUI, the dashboard): an action that
// cannot be undone needs undoConfirmed; the action runs only against the preview digest names; what was done
// is written to the ledger in ledgerDir. A stale or failed preview did nothing and records nothing. When the
// ledger line cannot be written the action stands and the error says it was not recorded.
func ApplyAction(ctx context.Context, a Action, digest string, undoConfirmed bool, ledgerDir string, now time.Time) (string, error) {
	if !a.Reversible && !undoConfirmed {
		return "", ErrUndoNotConfirmed
	}
	out, applyErr := a.Apply(ctx, digest)
	if errors.Is(applyErr, ErrStalePreview) || errors.Is(applyErr, ErrPreviewFailed) {
		return out, applyErr
	}
	if err := RecordAction(ledgerDir, a.Item, a.ID, applyErr, now); err != nil {
		if applyErr != nil {
			return out, fmt.Errorf("%w (and it was not recorded in the ledger: %v)", applyErr, err)
		}
		return out, fmt.Errorf("done, but not recorded in the ledger: %w", err)
	}
	return out, applyErr
}
