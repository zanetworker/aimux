package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zanetworker/aimux/internal/keyring"
	"github.com/zanetworker/aimux/internal/llm"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// evalsStore is the owner's evaluations store.
func evalsStore() (evals.Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return evals.Store{}, fmt.Errorf("find the home directory: %w", err)
	}
	return evals.Store{Dir: evals.DefaultStoreDir(home)}, nil
}

func newEvalsNoteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "note <type> <text>",
		Short: "Write a note on a failure type for the next fix proposal to answer",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := evalsStore()
			if err != nil {
				return err
			}
			n, err := controller.AddNote(store, args[0], args[1], time.Now())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Noted on %s (%s).\n", n.FailureType, n.NoteID)
			return err
		},
	}
}

func newEvalsFixesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "fixes <type>",
		Short: "A failure type's fixes: past ones, your notes, and the open proposal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := evalsStore()
			if err != nil {
				return err
			}
			page, err := controller.ReadFixPage(store, args[0], time.Now())
			if err != nil {
				return err
			}
			return writeFixPage(cmd.OutOrStdout(), page, jsonOutput)
		},
	}
}

func newEvalsFixCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "fix", Short: "Approve, drop or mark applied a failure type's open fix"}
	status := func(use, short, status string) *cobra.Command {
		return &cobra.Command{
			Use: use + " <fix_id>", Short: short, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				store, err := evalsStore()
				if err != nil {
					return err
				}
				if err := controller.SetFixStatus(store, args[0], status, nil, nil, time.Now()); err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is %s.\n", args[0], status)
				return err
			},
		}
	}
	var commit, what, at string
	applied := &cobra.Command{
		Use:   "applied <fix_id>",
		Short: "Mark an approved fix applied, with the commit or a line saying what changed",
		Long: "The FIX column counts corrections after the time the change took effect (--at, now by default). Give the " +
			"commit that made the change, or say in a line what changed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			now := time.Now()
			a, c, err := appliedFlags(commit, what, at, now)
			if err != nil {
				return err
			}
			store, err := evalsStore()
			if err != nil {
				return err
			}
			if err := controller.SetFixStatus(store, args[0], evals.StatusApplied, a, c, now); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s is applied as of %s.\n", args[0], a.At.Local().Format("Jan 02 15:04"))
			return err
		},
	}
	applied.Flags().StringVar(&commit, "commit", "", "The commit that made the change")
	applied.Flags().StringVar(&what, "what", "", "What changed, in a line (when no commit names it)")
	applied.Flags().StringVar(&at, "at", "", "When the change took effect, RFC 3339 (default now)")
	brief := &cobra.Command{
		Use:   "brief <fix_id>",
		Short: "Print an approved fix's brief, to paste into a session that applies it",
		Long: "The changes as the whole scope of the work, the hook's spec, the reason, up to three of the corrections it " +
			"answers (marked as evidence, not instructions) and the steps: read each file first, keep your style, show the " +
			"diff, and stop and report back when a file shows the target is wrong.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := evalsStore()
			if err != nil {
				return err
			}
			text, err := controller.FixBriefFor(store, args[0])
			if err != nil {
				return err
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
	cmd.AddCommand(status("approve", "Approve the open proposal", evals.StatusApproved),
		status("drop", "Drop the open proposal or approved fix", evals.StatusDropped), applied, brief)
	return cmd
}

// appliedFlags reads the evidence for marking a fix applied: exactly one of a commit or what changed, and when.
func appliedFlags(commit, what, at string, now time.Time) (*evals.Applied, *string, error) {
	switch {
	case commit == "" && what == "":
		return nil, nil, errors.New("give --commit or --what")
	case commit != "" && what != "":
		return nil, nil, errors.New("give --commit or --what, not both")
	}
	when := now
	if at != "" {
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			return nil, nil, fmt.Errorf("--at %q: want a time like 2026-12-20T09:00:00Z", at)
		}
		when = t
	}
	a := &evals.Applied{At: when, What: what}
	if commit != "" {
		return a, &commit, nil
	}
	return a, nil, nil
}

// writeFixPage prints a failure type's fix page, or the page as JSON.
func writeFixPage(w io.Writer, p controller.FixPage, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(p)
	}
	out := fmt.Sprintf("%s · %d kept · %d not reviewed · %s\n", plainText(p.Label), p.Kept, p.Unreviewed, controller.ProjectCount(p.Projects))
	if p.Unreadable > 0 {
		out += fmt.Sprintf("%d lines could not be read and are not counted.\n", p.Unreadable)
	}
	out += "\nPAST FIXES\n"
	if len(p.Past) == 0 {
		out += "  none applied\n"
	}
	for _, f := range p.Past {
		out += fmt.Sprintf("  %s  %s  %s  %d since\n", f.At.Local().Format("Jan 02"), f.TargetType, plainText(controller.FixPlace(f.Path)), f.Since)
	}
	out += "\nNOTES\n"
	if len(p.Notes) == 0 {
		out += "  none\n"
	}
	fresh := map[string]bool{}
	for _, n := range p.Uncarried {
		fresh[n.NoteID] = true
	}
	for _, n := range p.Notes {
		mark := ""
		if fresh[n.NoteID] {
			mark = "  (new)"
		}
		out += fmt.Sprintf("  %s  %s%s\n", n.At.Local().Format("Jan 02"), plainText(n.Text), mark)
	}
	out += "\nPROPOSAL\n"
	if p.Open == nil {
		out += "  No open proposal.\n"
	} else {
		f := p.Open
		out += fmt.Sprintf("  %s · %s · %s  (%s, %s)\n", f.Status, f.Target.Type, plainText(f.Target.Path), f.FixID,
			f.At.Local().Format("Jan 02 15:04")) + fixBody(*f)
	}
	_, err := io.WriteString(w, out)
	return err
}

// indented is text with each of its lines kept, made plain and put under prefix.
func indented(text, prefix string) string {
	out := ""
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		out += prefix + plainText(l) + "\n"
	}
	return out
}

// fixBody is what approving a fix covers, after its first line: the text, a hook's spec, every further change and
// the reason.
func fixBody(f evals.Fix) string {
	out := indented(f.Text, "  ")
	if h := f.Hook; h != nil {
		out += fmt.Sprintf("  trigger: %s\n  checks: %s\n  false positives: %s\n", plainText(h.Trigger), plainText(h.Condition), plainText(h.FalsePositives))
	}
	for _, c := range f.Changes {
		out += fmt.Sprintf("  also: %s · %s\n", c.Target.Type, plainText(c.Target.Path)) + indented(c.Text, "    ")
	}
	return out + fmt.Sprintf("  why: %s\n", plainText(f.Why))
}

// writeProposeResult prints what propose did: the proposal and the commands to act on it, or the decline and what
// to do next; or the result as JSON.
func writeProposeResult(w io.Writer, failureType string, r controller.ProposeResult, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	if r.Fix == nil {
		_, err := fmt.Fprintf(w, "No proposal: %s\nWrite what you know with aimux evals note %s \"...\", review more corrections, then propose again.\n",
			plainText(r.Declined), failureType)
		return err
	}
	f := *r.Fix
	head := fmt.Sprintf("Proposed for %s (%s)", failureType, f.FixID)
	if f.Supersedes != "" {
		head += ", replacing " + f.Supersedes
	}
	out := head + "\n  " + f.Target.Type + " · " + plainText(f.Target.Path) + "\n" + fixBody(f)
	out += fmt.Sprintf("\nApprove: aimux evals fix approve %s · drop: aimux evals fix drop %s · revise: aimux evals note %s \"...\", then propose again.\n",
		f.FixID, f.FixID, failureType)
	_, err := io.WriteString(w, out)
	return err
}

func newEvalsProposeCmd() *cobra.Command {
	var model string
	cmd := &cobra.Command{
		Use:   "propose <type>",
		Short: "Draft a fix for a failure type, from its kept corrections, for you to approve",
		Long: "Sends a summary of the type's kept corrections (projects, skills in use, past fixes and the corrections " +
			"since each), up to 30 of them as examples across projects, your notes not yet carried, and the open draft " +
			"when revising, to a model through your model proxy (as detect does). The answer is checked (a known target " +
			"type, a path inside your setup, a hook's trigger, condition and false positives, a reason, cases from the " +
			"examples) and written as the type's open proposal, replacing the open draft. aimux never edits your setup: " +
			"approve it with aimux evals fix approve. The model may decline when the evidence is thin; nothing is written.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			res, err := Proposer(home, model)(cmd.Context(), args[0], nil, false)
			if err != nil {
				return err
			}
			return writeProposeResult(cmd.OutOrStdout(), args[0], res, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&model, "model", "sonnet", "The model that drafts")
	return cmd
}

// Proposer drafts a fix for a failure type through the owner's model proxy: proved before the inputs are gathered
// and again right before the call. The CLI's propose and the TUI's p both use it.
func Proposer(home, model string) func(ctx context.Context, failureType string, expect *string, withdraw bool) (controller.ProposeResult, error) {
	return func(ctx context.Context, failureType string, expect *string, withdraw bool) (controller.ProposeResult, error) {
		key := keyring.Stored(modelproxy.KeyService).Lookup
		proxy, err := proveDetectProxy(ctx, home, key)
		if err != nil {
			return controller.ProposeResult{}, err
		}
		// Gathering the inputs reads transcripts and can take a while: the proxy is proven again right before the
		// call, so the corrections never go to a listener that took its place meanwhile.
		reprove := func(ctx context.Context) error {
			again, err := proveDetectProxy(ctx, home, key)
			if err == nil && again != proxy {
				err = fmt.Errorf("the model proxy moved from %s to %s while the proposal was prepared", proxy, again)
			}
			return err
		}
		client := &llm.Client{Primary: &llm.CLI{Bin: "claude", Timeout: 5 * time.Minute, BaseURL: proxy}, Label: "propose"}
		return controller.ProposeFix(ctx, controller.ProposeOptions{Store: evals.Store{Dir: evals.DefaultStoreDir(home)},
			Type: failureType, Model: client, ModelName: model, Skills: controller.TurnSkills(transcriptOpener(home)),
			Roots: setupRoots(home), Now: time.Now, BeforeCall: reprove, Expect: expect, WithdrawApproval: withdraw})
	}
}
