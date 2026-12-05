package cmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/parts"
)

// ActionRunners are what the System overview's actions are carried out by: the same functions the commands
// use, so an action is the command it names. Upgrade is `aimux upgrade <service>` (its --dry-run as the
// preview); Move is `aimux setup --apply` for the service's part (its --check as the preview).
func ActionRunners(home, version string) controller.ActionDeps {
	return controller.ActionDeps{
		Upgrade: func(ctx context.Context, service string, dryRun bool) (string, error) {
			var notes bytes.Buffer
			results, off, err := runUpgrade(ctx, home, version, []string{service}, []string{service}, dryRun, &notes)
			if err != nil {
				return "", err
			}
			var out bytes.Buffer
			if err := writeUpgrade(&out, version, filepath.Join(home, ".aimux", "services"), results, []string{service}, dryRun, false); err != nil {
				return out.String(), err
			}
			text := strings.TrimSpace(notes.String() + out.String())
			if len(off) > 0 {
				return text, fmt.Errorf("%s is turned off; turn it on first", strings.Join(off, ", "))
			}
			for _, r := range results {
				if !dryRun && r.Problem != "" {
					return text, errors.New(r.Problem)
				}
			}
			return text, nil
		},
		Move: func(ctx context.Context, service string, dryRun bool) (string, error) {
			part := partOfService(service)
			if part == "" {
				return "", fmt.Errorf("%s belongs to no part aimux sets up", service)
			}
			cfg, _ := config.Load(config.DefaultPath())
			var out bytes.Buffer
			err := runSetupParts(ctx, filepath.Join(home, ".aimux", "config.yaml"), partServices(home, version, cfg),
				setupPartsOpts{apply: !dryRun, yes: true, onlyPart: part}, &out)
			if dryRun && errors.Is(err, errPartsWouldChange) {
				err = nil // --check says there is something to do: that is the preview
			}
			return strings.TrimSpace(out.String()), err
		},
		DeleteSandbox: sandboxDeleter(openShellSandboxes, func(ctx context.Context, gateway, name string) error {
			out, err := exec.CommandContext(ctx, "openshell", "-g", gateway, "sandbox", "delete", name).CombinedOutput() // #nosec G204 -- names openshell listed
			if err != nil {
				return fmt.Errorf("openshell -g %s sandbox delete %s: %s", gateway, name, strings.TrimSpace(string(out)))
			}
			return nil
		}),
	}
}

// sandboxDeleter is the sandbox delete action's runner over list (the sandboxes as they are now) and del. Its
// dry run names the sandbox, its id and its gateway, so a sandbox that changed state, went or was recreated
// under its name, or a switch of gateway, makes the preview differ and the delete is refused. Only a sandbox
// still in Error is deleted, on the gateway it was listed on.
func sandboxDeleter(list func() ([]controller.SandboxState, error), del func(ctx context.Context, gateway, name string) error) controller.ServiceRunner {
	return func(ctx context.Context, name string, dryRun bool) (string, error) {
		sandboxes, err := list() // read once: a second read could list them in another order, or differently
		if err != nil {
			return "", err
		}
		i := slices.IndexFunc(sandboxes, func(s controller.SandboxState) bool { return s.Name == name })
		if i < 0 {
			return "", fmt.Errorf("no sandbox named %s on the active gateway", name)
		}
		sb := sandboxes[i]
		switch sb.Phase {
		case "Error":
		case "Deleting":
			return "", fmt.Errorf("sandbox %s is already being deleted", name)
		default:
			return "", fmt.Errorf("sandbox %s is no longer in Error (%s); nothing to do", name, sb.Phase)
		}
		if sb.ID == "" {
			return "", fmt.Errorf("this openshell does not say sandbox ids, so aimux cannot be sure it deletes the sandbox you saw; "+
				"delete it yourself with: openshell -g %s sandbox delete %s", sb.Gateway, name)
		}
		if dryRun {
			gw := sb.Gateway
			if sb.Endpoint != "" {
				gw += " (" + sb.Endpoint + ")"
			}
			return fmt.Sprintf("sandbox %s (%s) on gateway %s is in Error\nopenshell -g %s sandbox delete %s", name, sb.ID, gw, sb.Gateway, name), nil
		}
		if err := del(ctx, sb.Gateway, name); err != nil {
			return "", err
		}
		return "deleted sandbox " + name + " on gateway " + sb.Gateway, nil
	}
}

// partOfService is the part a service belongs to, "" for none.
func partOfService(service string) string {
	for _, p := range parts.Parts() {
		if slices.Contains(p.Services, service) {
			return p.ID
		}
	}
	return ""
}

// errFixDeclined is the owner answering no: nothing was changed.
var errFixDeclined = errors.New("nothing was changed")

// runFix finds the action id names on the overview, shows its preview, asks before applying it (twice, naming
// what cannot be undone, for an action that is not reversible; not at all with yes), applies it against the
// preview it showed, and writes the ledger line of what was done. Nothing is done unless the owner agreed.
func runFix(ctx context.Context, o controller.Overview, id string, deps controller.ActionDeps, yes bool,
	in *bufio.Reader, out io.Writer, ledgerDir string, now func() time.Time) error {
	a, err := controller.FindAction(o, id, deps)
	if err != nil {
		return err
	}
	p, err := a.Preview(ctx)
	if err != nil {
		if p.Text != "" {
			_, _ = fmt.Fprintf(out, "%s\n\n%s\n\n", a.Label, p.Text) // what the command said is often why
		}
		return err
	}
	_, _ = fmt.Fprintf(out, "%s\n\n%s\n\n", a.Label, p.Text)
	if !yes {
		if !ask(in, out, "Apply? [y/N] ", false) {
			return errFixDeclined
		}
		if !a.Reversible && !ask(in, out, "This cannot be undone: "+a.Undo+". Go ahead? [y/N] ", false) {
			return errFixDeclined
		}
	}
	result, applyErr := a.Apply(ctx, p.Digest)
	if errors.Is(applyErr, controller.ErrStalePreview) || errors.Is(applyErr, controller.ErrPreviewFailed) {
		return applyErr // nothing was done, so there is nothing to record
	}
	if result != "" {
		_, _ = fmt.Fprintln(out, result)
	}
	if err := controller.RecordAction(ledgerDir, a.Item, a.ID, applyErr, now()); err != nil {
		if applyErr != nil {
			return fmt.Errorf("%w (and it was not recorded in the ledger: %v)", applyErr, err)
		}
		return fmt.Errorf("done, but not recorded in the ledger: %w", err)
	}
	return applyErr
}
