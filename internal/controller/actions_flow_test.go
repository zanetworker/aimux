package controller

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

func TestOverviewActions_ListsEachItemsActionsInOrder(t *testing.T) {
	up := &runner{build: "450", to: "457"}
	deps := ActionDeps{Upgrade: up.run, Move: up.run}
	o := Overview{NeedsYou: []NeedsYou{
		staleProxy(),
		{ID: "failing-tools"},
		{ID: "service:collector:former-label", Kind: AttentionFormerLabel, Service: "collector"},
	}}
	got := OverviewActions(o, deps)
	if len(got) != 2 || got[0].ID != "service:model-proxy:older-build/upgrade" || got[0].Item != "service:model-proxy:older-build" ||
		got[1].ID != "service:collector:former-label/move" || got[1].Reversible || got[1].Undo == "" {
		t.Errorf("actions = %+v", got)
	}
	if got := OverviewActions(Overview{}, deps); got == nil || len(got) != 0 {
		t.Errorf("no items: %#v, want an empty list (JSON [])", got)
	}
}

func applyFlow(t *testing.T, a Action, digest string, undoOK bool, dir string) (string, []ledger.Line, error) {
	t.Helper()
	out, err := ApplyAction(context.Background(), a, digest, undoOK, dir, time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
	lines, _, rerr := ledger.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	return out, lines, err
}

// ApplyAction is the one apply every front uses: an action that cannot be undone needs its second
// confirmation, a stale or failed preview does nothing and records nothing, and what was done is recorded.
func TestApplyAction(t *testing.T) {
	up := &runner{build: "450", to: "457"}
	a := ItemActions(staleProxy(), ActionDeps{Upgrade: up.run})[0]
	p, _ := a.Preview(context.Background())

	if _, lines, err := applyFlow(t, a, p.Digest, false, t.TempDir()); !errors.Is(err, ErrUndoNotConfirmed) || up.runs != 0 || len(lines) != 0 {
		t.Fatalf("irreversible without the second yes: err %v, runs %d, lines %d", err, up.runs, len(lines))
	}
	if _, lines, err := applyFlow(t, a, strings.Repeat("0", 64), true, t.TempDir()); !errors.Is(err, ErrStalePreview) || len(lines) != 0 {
		t.Fatalf("stale: err %v, lines %d", err, len(lines))
	}
	out, lines, err := applyFlow(t, a, p.Digest, true, t.TempDir())
	if err != nil || out != "model-proxy: upgraded to 457" || len(lines) != 1 || lines[0].Outcome != ledger.OutcomeOK || lines[0].Action != a.ID {
		t.Fatalf("apply = %q, %v, lines %+v", out, err, lines)
	}

	failing := ItemActions(staleProxy(), ActionDeps{Upgrade: func(_ context.Context, _ string, dry bool) (string, error) {
		if dry {
			return "would", nil
		}
		return "half", errors.New("did not come up")
	}})[0]
	fp, _ := failing.Preview(context.Background())
	_, lines, err = applyFlow(t, failing, fp.Digest, true, t.TempDir())
	if err == nil || len(lines) != 1 || lines[0].Outcome != "failed" {
		t.Errorf("failed run: err %v, lines %+v", err, lines)
	}

	notADir := t.TempDir() + "/file"
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	up2 := &runner{build: "1", to: "2"}
	b := ItemActions(staleProxy(), ActionDeps{Upgrade: up2.run})[0]
	bp, _ := b.Preview(context.Background())
	if _, err := ApplyAction(context.Background(), b, bp.Digest, true, notADir, time.Now()); err == nil || !strings.Contains(err.Error(), "not recorded") || up2.runs != 1 {
		t.Errorf("unrecorded apply: err %v, runs %d", err, up2.runs)
	}
}

// A reversible action needs no second confirmation.
func TestApplyAction_ReversibleNeedsOneYes(t *testing.T) {
	a := Action{ID: "x/y", Item: "x", Reversible: true, run: func(_ context.Context, dry bool) (string, error) {
		if dry {
			return "would", nil
		}
		return "done", nil
	}}
	p, _ := a.Preview(context.Background())
	if out, _, err := applyFlow(t, a, p.Digest, false, t.TempDir()); err != nil || out != "done" {
		t.Errorf("reversible apply = %q, %v", out, err)
	}
}
