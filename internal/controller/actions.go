package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
	"github.com/zanetworker/aimux/internal/parts"
)

// ServiceRunner carries out what a command does for one service: with dryRun it says what would change and
// changes nothing (the command's --dry-run or --check), without it it does it. The text is what it printed.
type ServiceRunner func(ctx context.Context, service string, dryRun bool) (string, error)

// ActionDeps are the runners actions are carried out by, handed in by the front (cmd builds them over the
// same functions `aimux upgrade` and `aimux setup --apply` use). A nil runner offers no action.
type ActionDeps struct {
	Upgrade ServiceRunner // bring a service to this build (aimux upgrade <service>)
	Move    ServiceRunner // move a service's job to its current name (aimux setup --apply, for its part)
	// DeleteSandbox deletes a sandbox by name (openshell sandbox delete); its dry run says the sandbox's state.
	DeleteSandbox ServiceRunner
}

// Action is what aimux can do about one item on the System overview: previewed first, then applied.
type Action struct {
	ID         string `json:"id"`   // <item ID>/<verb>
	Item       string `json:"item"` // the NeedsYou.ID it acts on
	Label      string `json:"label"`
	Reversible bool   `json:"reversible"`
	// Undo says, for an action that is not reversible, what cannot be undone; the second confirmation names it.
	Undo string `json:"undo,omitempty"`
	run  func(ctx context.Context, dryRun bool) (string, error)
}

// Preview is what an action would do, and the digest Apply checks it against.
type Preview struct {
	Text   string `json:"text"`
	Digest string `json:"digest"`
}

// ErrStalePreview is an Apply whose preview no longer says what the action would do: nothing was done.
var ErrStalePreview = errors.New("what this would do has changed since the preview; preview it again")

// ErrPreviewFailed is a preview (or Apply's check of it) that could not be made: nothing was done.
var ErrPreviewFailed = errors.New("could not say what it would do")

// Preview says what the action would do, changing nothing.
func (a Action) Preview(ctx context.Context) (Preview, error) {
	text, err := a.run(ctx, true)
	if err != nil {
		// What the command said is kept: it is often why.
		return Preview{Text: text}, fmt.Errorf("%w (%s): %w", ErrPreviewFailed, a.ID, err)
	}
	sum := sha256.Sum256([]byte(text))
	return Preview{Text: text, Digest: hex.EncodeToString(sum[:])}, nil
}

// Apply carries out the action if its preview still says what the owner saw (digest), and returns what was
// done. A preview that changed is refused with ErrStalePreview and nothing is done.
func (a Action) Apply(ctx context.Context, digest string) (string, error) {
	p, err := a.Preview(ctx)
	if err != nil {
		return "", err
	}
	if p.Digest != digest {
		return "", ErrStalePreview
	}
	out, err := a.run(ctx, false)
	if err != nil {
		return out, fmt.Errorf("%s: %w", a.ID, err)
	}
	return out, nil
}

// ItemActions are the actions aimux can take on an item, by the kind of problem it is: a service on an older
// build is upgraded (the previous build is put back if the new one does not answer, but one that answers is not
// undone); a job under a former name is moved (not undone once it succeeded). An item with no action aimux can take gets
// none: its Fix says what the owner can do.
func ItemActions(n NeedsYou, deps ActionDeps) []Action {
	if n.Kind == AttentionSandboxError && n.Row != "" && deps.DeleteSandbox != nil {
		name := n.Row
		// OpenShell has no gateway restart, so a sandbox's other remedy stays in the item's Fix.
		return []Action{{ID: n.ID + "/delete", Item: n.ID, Label: "Delete sandbox " + name,
			Undo: "sandbox " + name + " and everything in it are gone",
			run:  func(ctx context.Context, dry bool) (string, error) { return deps.DeleteSandbox(ctx, name, dry) }}}
	}
	if n.Service == "" {
		return nil
	}
	svc := n.Service
	switch {
	case n.Kind == AttentionOlderBuild && deps.Upgrade != nil && !notUpgraded(svc):
		// A failed upgrade puts the previous build back; one that worked is not undone by aimux.
		undo := "the service stays on this build; aimux does not put the previous one back"
		if svc == "model-proxy" {
			undo += ", and restarting the model proxy ends the turns in flight on it"
		}
		return []Action{{ID: n.ID + "/upgrade", Item: n.ID, Label: "Upgrade " + svc + " to this build", Undo: undo,
			run: func(ctx context.Context, dry bool) (string, error) { return deps.Upgrade(ctx, svc, dry) }}}
	case n.Kind == AttentionFormerLabel && deps.Move != nil:
		return []Action{{ID: n.ID + "/move", Item: n.ID, Label: "Move " + svc + "'s job to its current name",
			Undo: "the job is not moved back to its old name",
			run:  func(ctx context.Context, dry bool) (string, error) { return deps.Move(ctx, svc, dry) }}}
	}
	return nil
}

// notUpgraded reports a service aimux upgrade does not move: one the registry does not manage (the tool gateway,
// remote serve) or does not know. An upgrade action would only fail, so its item keeps the Fix that names its own
// command.
func notUpgraded(id string) bool {
	s, ok := parts.ServiceByID(id)
	return !ok || !s.Managed
}

// FindAction finds an action on the overview by its own ID, or by its item's ID when that item has exactly
// one. An unknown ID is answered with the IDs there are.
func FindAction(o Overview, id string, deps ActionDeps) (Action, error) {
	var all []string
	for _, n := range o.NeedsYou {
		acts := ItemActions(n, deps)
		for _, a := range acts {
			if a.ID == id {
				return a, nil
			}
			all = append(all, a.ID)
		}
		if n.ID == id {
			switch len(acts) {
			case 0:
				return Action{}, fmt.Errorf("%s: no action aimux can take; %s", id, orWords(n.Fix, "see its page"))
			case 1:
				return acts[0], nil
			}
			return Action{}, fmt.Errorf("%s has %d actions; name one: %s", id, len(acts), strings.Join(actionIDs(acts), ", "))
		}
	}
	slices.Sort(all)
	if len(all) == 0 {
		return Action{}, fmt.Errorf("%s: no such item; nothing on the System overview has an action now", id)
	}
	return Action{}, fmt.Errorf("%s: no such item or action; the actions now are: %s", id, strings.Join(all, ", "))
}

func actionIDs(acts []Action) []string {
	ids := make([]string, len(acts))
	for i, a := range acts {
		ids[i] = a.ID
	}
	return ids
}

func orWords(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

// ActionWriter is the ledger writer of action lines.
const ActionWriter = "actions"

// RecordAction writes the ledger line of an applied action: its item, its ID and how it ended (err nil: ok).
func RecordAction(dir, item, action string, applyErr error, at time.Time) error {
	var w *ledger.Writer
	var err error
	for deadline := time.Now().Add(launchWriteWait); ; time.Sleep(50 * time.Millisecond) {
		if w, err = ledger.OpenWriter(dir, ActionWriter); err == nil || !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			break
		}
	}
	if err != nil {
		return err
	}
	outcome := ledger.OutcomeOK
	if applyErr != nil {
		outcome = "failed"
	}
	w.Write(ledger.Line{At: at, Kind: ledger.KindAction, Item: item, Action: action, Outcome: outcome, Learned: ledger.LearnedSeen})
	failed := w.Stats().Failed
	if err := w.Close(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("the action line could not be written to %s", dir)
	}
	return nil
}
