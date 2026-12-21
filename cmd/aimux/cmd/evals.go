package cmd

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/harness"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/keyring"
	"github.com/zanetworker/aimux/internal/provider"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/llm"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
)

func newEvalsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "evals",
		Short: "Find where you corrected your agents, and turn it into fixes that stay fixed",
		Long: "The eval engine (docs/superpowers/specs/2026-12-19-evals-reconcile.md). detect reads your finished\n" +
			"sessions and records where you corrected the agent; corrections lists them. Files are kept in\n" +
			"~/.aimux/evaluations (yours alone).",
	}
	cmd.AddCommand(newEvalsDetectCmd(), newEvalsCorrectionsCmd(), newEvalsReviewCmd(), newEvalsTypesCmd(), newEvalsPatternsCmd(), newEvalsSortCmd(), newEvalsNoteCmd(), newEvalsFixesCmd(), newEvalsFixCmd(), newEvalsProposeCmd())
	return cmd
}

func newEvalsDetectCmd() *cobra.Command {
	var since, idle, model string
	var limit int
	cmd := &cobra.Command{
		Use:   "detect",
		Short: "Read finished sessions and record where you corrected the agent",
		Long: "Read Claude Code sessions that finished (idle for --idle) and changed within --since, newest first and\n" +
			"at most --limit of them, and record where you corrected the agent in ~/.aimux/evaluations/corrections.jsonl.\n" +
			"A session is read once until it changes; one with no message you typed costs no model call. The model\n" +
			"is asked through the installed model proxy as aimux's own call (role aimux, caller detect), so\n" +
			"aimux cost --by role shows what detection costs. Failure types come from continuous learning's list\n" +
			"(~/.aimux/evaluations/failure-types.json). Exits 1 when the model proxy does not answer.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			window, idleFor, err := detectFlags(since, idle, limit)
			if err != nil {
				return err
			}
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			key := keyring.Stored(modelproxy.KeyService).Lookup
			types, err := (evals.Store{Dir: evals.DefaultStoreDir(home)}).FailureTypes()
			if err != nil {
				return err
			}
			proxy, err := proveDetectProxy(cmd.Context(), home, key)
			if err != nil {
				return err
			}
			// Proved again before each session's call: a listener that took the port mid-run is sent nothing more.
			reprove := func(ctx context.Context) error {
				again, err := proveDetectProxy(ctx, home, key)
				if err == nil && again != proxy {
					err = fmt.Errorf("the model proxy moved from %s to %s during the run", proxy, again)
				}
				return err
			}
			client := &llm.Client{Primary: &llm.CLI{Bin: "claude", Timeout: 5 * time.Minute, BaseURL: proxy}, Label: "detect"}
			report, err := controller.DetectCorrections(cmd.Context(), controller.DetectOptions{
				ProjectsDir: claudeProjectsDir(), Store: evals.Store{Dir: evals.DefaultStoreDir(home)},
				Model: client, ModelName: model, Types: types,
				IdleFor: idleFor, Since: window, Limit: limit, Now: time.Now, BeforeCall: reprove,
			})
			if err != nil {
				return err
			}
			return writeDetectReport(cmd.OutOrStdout(), report, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "Read sessions changed within this window: a duration such as 24h or 7d, or all")
	cmd.Flags().StringVar(&idle, "idle", "30m", "A session untouched this long counts as finished")
	cmd.Flags().StringVar(&model, "model", "sonnet", "The model that reads the sessions")
	cmd.Flags().IntVar(&limit, "limit", 20, "Read at most this many sessions in one run (1 or more); the rest wait for the next")
	return cmd
}

func newEvalsCorrectionsCmd() *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "corrections",
		Short: "List the corrections detection recorded, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			window, err := parseWindow(since)
			if err != nil {
				return err
			}
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			list, err := controller.Corrections(evals.Store{Dir: evals.DefaultStoreDir(home)}, window, time.Now())
			if err != nil {
				return err
			}
			return writeCorrections(cmd.OutOrStdout(), list, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "Show corrections recorded within this window: a duration such as 24h or 7d, or all")
	return cmd
}

// parseWindow reads --since as aimux cost does: a duration such as 24h or 7d, or all (a window of 0).
func parseWindow(since string) (time.Duration, error) {
	now := time.Now()
	opts, err := costOptions(since, "", "", now)
	if err != nil {
		return 0, err
	}
	if opts.Since.IsZero() {
		return 0, nil
	}
	return now.Sub(opts.Since), nil
}

// detectFlags checks the detect command's flags before anything is read or sent: the window, the idle time and a
// limit of at least 1.
func detectFlags(since, idle string, limit int) (window, idleFor time.Duration, err error) {
	if window, err = parseWindow(since); err != nil {
		return 0, 0, err
	}
	if limit < 1 {
		return 0, 0, fmt.Errorf("--limit %d: read at least one session per run; the limit bounds what a run spends", limit)
	}
	if idleFor, err = time.ParseDuration(idle); err != nil {
		return 0, 0, fmt.Errorf("--idle %q: %w", idle, err)
	}
	return window, idleFor, nil
}

// proveDetectProxy is the installed model proxy's address once the listener there proved it is the proxy (it signs a
// fresh nonce with the proxy key, which is never sent), serves Claude models and writes its ledger. Transcripts go
// nowhere else, and never unmetered.
func proveDetectProxy(ctx context.Context, home string, key func(context.Context) (string, error)) (string, error) {
	service := parts.MustService("model-proxy")
	port := parts.InstalledProxyPort(filepath.Join(home, "Library", "LaunchAgents", service.Label+".plist"), modelproxy.StablePort)
	secret, err := key(ctx)
	if err != nil {
		return "", fmt.Errorf("read the model proxy key (detection sends transcripts only to the proven proxy): %w", err)
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	nonce := rand.Text()
	live, err := challengeModelLiveness(probe, fmt.Sprintf("127.0.0.1:%d", port), nonce)
	if err != nil {
		return "", fmt.Errorf("the model proxy on port %d does not answer, so detection would not be metered: start it (aimux status) and run again", port)
	}
	if err := detectProxyCheck(live, secret, nonce, port); err != nil {
		return "", fmt.Errorf("port %d: %w", port, err)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), nil
}

// detectProxyCheck says whether a listener's answer to the challenge is the model proxy, able to answer Claude
// models, with its ledger on.
func detectProxyCheck(live modelproxy.Liveness, secret, nonce string, port int) error {
	switch err := modelproxy.CheckSessionProxy(live, secret, nonce, port); {
	case errors.Is(err, modelproxy.ErrNoAnthropicEngine):
		return errors.New("the model proxy runs without its Anthropic engine, so the detector's Claude model cannot be answered there")
	case err != nil:
		return errors.New("what answers is not the model proxy (an older build, or another program); transcripts are not sent there")
	}
	if live.LedgerOff {
		return errors.New("the model proxy's ledger is off, so detection would not be metered; see aimux model proxy doctor")
	}
	return nil
}

func writeDetectReport(w io.Writer, r controller.DetectReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Read %d sessions: %d corrections found, %d new.\n", r.Read, r.Found, r.Added)
	if r.Waiting > 0 {
		fmt.Fprintf(&b, "%d sessions are still active; they are read once idle.\n", r.Waiting)
	}
	if r.Left > 0 {
		fmt.Fprintf(&b, "%d finished sessions are left for the next run (--limit).\n", r.Left)
	}
	for _, f := range r.Failures {
		fmt.Fprintf(&b, "failed, read again next time: %s\n", f)
	}
	if len(r.Problems) > 0 {
		fmt.Fprintf(&b, "%d findings were not corrections and were dropped (--json lists them).\n", len(r.Problems))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeCorrections(w io.Writer, list controller.CorrectionList, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	var b strings.Builder
	if len(list.Items) == 0 {
		b.WriteString("No corrections recorded in this window. aimux evals detect reads finished sessions.\n")
	}
	if len(list.Items) > 0 {
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		// The table goes into a buffer: a write can fail only at Flush, whose error is returned.
		_, _ = fmt.Fprintln(tw, "WHEN\tPROJECT\tTYPE\tWHAT YOU SAID")
		for _, c := range list.Items {
			kind := "(preference)"
			if c.Kind == evals.KindError {
				kind = "-"
				if c.FailureType != nil {
					kind = *c.FailureType
				}
			}
			said := []rune(plainText(controller.SaidText(c.Said.Text)))
			if len(said) > 70 {
				said = append(said[:69], '…')
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", c.CapturedAt.Local().Format("Jan 02 15:04"), plainText(c.Project), plainText(kind), string(said))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if list.Unreadable > 0 {
		noun := "lines"
		if list.Unreadable == 1 {
			noun = "line"
		}
		fmt.Fprintf(&b, "%d %s of the file could not be read as a correction.\n", list.Unreadable, noun)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// CorrectionsReader is the dashboard's reader of the corrections detection recorded under home, within a window
// (0 is every one): the list aimux evals corrections prints.
func CorrectionsReader(home string) func(context.Context, time.Duration) (controller.CorrectionList, error) {
	return func(ctx context.Context, window time.Duration) (controller.CorrectionList, error) {
		return readCorrections(ctx, home, window, time.Now())
	}
}

// readCorrections is the owner's corrections within a window; with no known home it reads nothing, never a
// relative .aimux in the working folder.
// readCorrections is the owner's corrections within a window; with no known home it reads nothing, never a
// relative .aimux in the working folder. Read to the side: a stalled store costs this, not the caller's deadline.
func readCorrections(ctx context.Context, home string, window time.Duration, now time.Time) (controller.CorrectionList, error) {
	return evalsAside(ctx, home, "the corrections", func(store evals.Store) (controller.CorrectionList, error) {
		return controller.Corrections(store, window, now)
	})
}

// readEvalsQueue is every correction no review has decided yet, whatever its age (the overview's reminder).
func readEvalsQueue(ctx context.Context, home string, now time.Time) (controller.CorrectionList, error) {
	return evalsAside(ctx, home, "the review queue", func(store evals.Store) (controller.CorrectionList, error) {
		return controller.ReviewQueue(store, 0, now)
	})
}

// evalsAside runs read over the owner's store to the side, as the ledger is read: a store that stalls costs this
// read, not the caller's deadline. With no known home it reads nothing.
func evalsAside[T any](ctx context.Context, home, what string, read func(evals.Store) (T, error)) (T, error) {
	var zero T
	if home == "" {
		return zero, fmt.Errorf("the home folder is not known, so %s cannot be found", what)
	}
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := read(evals.Store{Dir: evals.DefaultStoreDir(home)})
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		return zero, fmt.Errorf("%s took too long to read", what)
	}
}

// plainText drops control characters (escape sequences start with one), so recorded text cannot drive the terminal.
func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func newEvalsReviewCmd() *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "review",
		Short: "Go through new corrections one at a time: keep, drop, or change the type",
		Long: "Shows each correction no review has decided yet, one pattern at a time, oldest first: what you asked, " +
			"what the agent did and what you said. y keeps it (a real mistake), x drops it (not one), t changes its " +
			"failure type, s skips it, q stops. Decisions are kept in ~/.aimux/evaluations/reviews.jsonl; the latest " +
			"decision on a correction wins.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := reviewFlags(jsonOutput); err != nil {
				return err
			}
			window, err := parseWindow(since)
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			store := evals.Store{Dir: evals.DefaultStoreDir(home)}
			queue, err := controller.ReviewQueue(store, window, time.Now())
			if err != nil {
				return err
			}
			types, err := store.FailureTypes()
			if err != nil {
				return err
			}
			return reviewLoopWith(cmd.InOrStdin(), cmd.OutOrStdout(), store, queue, types, time.Now, CorrectionContext(home))
		},
	}
	cmd.Flags().StringVar(&since, "since", "all", "Corrections captured within this window (90m, 24h, 7d), or all (every undecided one)")
	return cmd
}

// reviewLoop asks for a decision on each correction of list in turn and records it through controller.Review. Every
// text it shows is made plain first.
func reviewLoop(in io.Reader, out io.Writer, store evals.Store, list controller.CorrectionList, types evals.FailureTypes, now func() time.Time) error {
	return reviewLoopWith(in, out, store, list, types, now, nil)
}

// reviewLoopWith is reviewLoop with each correction's context read by context (nil: the stored excerpts).
func reviewLoopWith(in io.Reader, out io.Writer, store evals.Store, list controller.CorrectionList, types evals.FailureTypes, now func() time.Time,
	context func(evals.Correction) controller.CorrectionContext) (retErr error) {
	if list.Unreadable > 0 {
		_, _ = fmt.Fprintf(out, "%d lines could not be read and are not shown (aimux evals corrections says which).\n", list.Unreadable)
	}
	if len(list.Items) == 0 {
		_, err := fmt.Fprintln(out, "Nothing to review: every correction in this window has a decision.")
		return err
	}
	answers := bufio.NewScanner(in)
	ask := func(prompt string) (string, bool) {
		_, _ = fmt.Fprint(out, prompt)
		if !answers.Scan() {
			return "", false
		}
		return strings.TrimSpace(answers.Text()), true
	}
	defer func() {
		if err := answers.Err(); err != nil && retErr == nil {
			retErr = fmt.Errorf("read your answer: %w", err)
		}
	}()
	for i := 0; i < len(list.Items); i++ {
		c := list.Items[i]
		ctx := controller.CorrectionContext{Asked: c.Request, Answer: c.WrongResponse.Excerpt, YouSaid: c.Said.Text}
		if context != nil {
			ctx = context(c)
		}
		if err := writeReviewItem(out, i+1, len(list.Items), c, ctx); err != nil {
			return err
		}
		answer, ok := ask("y keep · x drop · t type · s skip · q quit: ")
		if !ok || answer == "q" {
			return nil
		}
		var err error
		switch answer {
		case "y":
			err = controller.Review(store, c.CaseKey, evals.VerdictKeep, nil, nil, now())
		case "x":
			err = controller.Review(store, c.CaseKey, evals.VerdictDrop, nil, nil, now())
		case "t":
			if fresh, err := store.FailureTypes(); err == nil {
				for _, ft := range fresh.Types { // a keep earlier in this review may have added one
					if !types.Has(ft.ID) {
						types.Types = append(types.Types, ft)
					}
				}
			}
			if len(types.Types) == 0 {
				_, _ = fmt.Fprintln(out, "  No failure types yet; n names a new one.")
			}
			for n, t := range types.Types {
				_, _ = fmt.Fprintf(out, "  %d %s\n", n+1, plainText(t.ID))
			}
			_, _ = fmt.Fprintln(out, "  p preference · e error · n new type")
			pick, ok := ask("choice: ")
			if !ok {
				return nil
			}
			switch pick {
			case "p", "e":
				kind := map[string]string{"p": evals.KindPreference, "e": evals.KindError}[pick]
				err = controller.Review(store, c.CaseKey, evals.VerdictRetype, nil, &kind, now())
			case "n":
				name, ok := ask("new type (lowercase letters, digits and _): ")
				if !ok {
					return nil
				}
				err = controller.ReviewNewType(store, c.CaseKey, name, now())
				if err != nil {
					_, _ = fmt.Fprintf(out, "  %v\n", err)
					err = nil
					i-- // the same correction again
					continue
				}
			default:
				n, convErr := strconv.Atoi(pick)
				if convErr != nil || n < 1 || n > len(types.Types) {
					_, _ = fmt.Fprintln(out, "  not a listed type; skipped")
					continue
				}
				id := types.Types[n-1].ID
				err = controller.Review(store, c.CaseKey, evals.VerdictRetype, &id, nil, now())
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func newEvalsTypesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "types",
		Short: "List aimux's failure types",
		Long: "Lists the failure types in ~/.aimux/evaluations/failure-types.json, the list detection sorts " +
			"corrections into. Keeping a correction whose type the detector proposed (new:<name>) adds that type.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			types, err := (evals.Store{Dir: evals.DefaultStoreDir(home)}).FailureTypes()
			if err != nil {
				return err
			}
			return writeTypesAs(cmd.OutOrStdout(), types, jsonOutput)
		},
	}
}

// writeTypesAs prints the failure types, or the list as JSON.
func writeTypesAs(w io.Writer, types evals.FailureTypes, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(types)
	}
	return writeTypes(w, types)
}

// writeTypes prints the failure types, one per line with its description, plain.
func writeTypes(w io.Writer, types evals.FailureTypes) error {
	var b strings.Builder
	if len(types.Types) == 0 {
		b.WriteString("No failure types yet. Detection proposes them (new:<name>); keeping such a correction adds its type.\n")
	}
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, t := range types.Types {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", plainText(t.ID), plainText(t.Description))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// reviewFlags refuses --json: review asks questions, and its answers are not a document.
func reviewFlags(asJSON bool) error {
	if asJSON {
		return errors.New("aimux evals review asks for a decision on each correction and has no --json form; use aimux evals corrections --json to read them")
	}
	return nil
}

func newEvalsPatternsCmd() *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "patterns",
		Short: "Your corrections grouped by failure type, with their trend and fixes",
		Long: "One row per failure type (and one for preferences and one for corrections with no type yet): how many " +
			"corrections in the window, how many await review, a 13-week strip, the newest, and the latest applied fix " +
			"with how many corrections came after it. Dropped corrections are left out.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			window, err := parseWindow(since)
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			now := time.Now()
			report, err := controller.Patterns(evals.Store{Dir: evals.DefaultStoreDir(home)}, window, now)
			if err != nil {
				return err
			}
			return writePatterns(cmd.OutOrStdout(), report, now, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&since, "since", "30d", "Count corrections captured within this window (90m, 24h, 7d), or all")
	return cmd
}

// writePatterns prints the patterns table, or the report as JSON.
func writePatterns(w io.Writer, r controller.PatternReport, now time.Time, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	var b strings.Builder
	if len(r.Patterns) == 0 {
		b.WriteString("No corrections in this window. aimux evals detect reads finished sessions.\n")
	} else {
		fmt.Fprintf(&b, "%d corrections · %d to review\n\n", r.Total, r.New)
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PATTERN\tCORRECTIONS\tREVIEWED\t13 WEEKS\tLAST\tFIX")
		for _, p := range r.Patterns {
			_, _ = fmt.Fprintf(tw, "%s\t%d\t%d/%d\t%s\t%s\t%s\n", plainText(p.Label), p.All, p.All-p.New, p.All, controller.WeekStrip(p.Weeks[:]),
				controller.Ago(p.Newest, now), controller.FixLine(p))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if r.Unreadable > 0 {
		fmt.Fprintf(&b, "%d lines could not be read and are not counted.\n", r.Unreadable)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// PatternsReader is the dashboard's reader of the Evals tab's front page.
func PatternsReader(home string) func(context.Context, time.Duration) (controller.PatternReport, error) {
	return func(ctx context.Context, window time.Duration) (controller.PatternReport, error) {
		return evalsAside(ctx, home, "the patterns", func(store evals.Store) (controller.PatternReport, error) {
			return controller.Patterns(store, window, time.Now())
		})
	}
}

// PatternCorrectionsReader is the dashboard's reader of one pattern's corrections with the standing reviews.
func PatternCorrectionsReader(home string) func(context.Context, string, time.Duration) (controller.CorrectionList, map[string]evals.Review, error) {
	type read struct {
		list    controller.CorrectionList
		reviews map[string]evals.Review
	}
	return func(ctx context.Context, id string, window time.Duration) (controller.CorrectionList, map[string]evals.Review, error) {
		r, err := evalsAside(ctx, home, "the corrections", func(store evals.Store) (read, error) {
			list, reviews, err := controller.PatternCorrections(store, id, window, time.Now())
			return read{list, reviews}, err
		})
		return r.list, r.reviews, err
	}
}

// FixPageReader reads a failure type's fix page for the dashboard, as aimux evals fixes does.
func FixPageReader(home string) func(context.Context, string) (controller.FixPage, error) {
	return func(ctx context.Context, typ string) (controller.FixPage, error) {
		return evalsAside(ctx, home, "the fixes", func(store evals.Store) (controller.FixPage, error) {
			return controller.ReadFixPage(store, typ, time.Now())
		})
	}
}

func newEvalsSortCmd() *cobra.Command {
	var model string
	var limit, batch int
	cmd := &cobra.Command{
		Use:   "sort",
		Short: "Propose a failure type for the corrections that have none",
		Long: "Sends the errors that have no type and no decision yet, newest first, to a model through your model proxy " +
			"(as detect does), with aimux's failure types, and records the type it proposes for each as a retype by sort. " +
			"The corrections stay new: aimux evals review (or E in the TUI) confirms each with y or corrects it with t. " +
			"Preferences, typed and decided corrections are left alone.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := sortFlags(limit, batch); err != nil {
				return err
			}
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			key := keyring.Stored(modelproxy.KeyService).Lookup
			proxy, err := proveDetectProxy(cmd.Context(), home, key)
			if err != nil {
				return err
			}
			reprove := func(ctx context.Context) error {
				again, err := proveDetectProxy(ctx, home, key)
				if err == nil && again != proxy {
					err = fmt.Errorf("the model proxy moved from %s to %s during the run", proxy, again)
				}
				return err
			}
			client := &llm.Client{Primary: &llm.CLI{Bin: "claude", Timeout: 5 * time.Minute, BaseURL: proxy}, Label: "sort"}
			report, err := controller.SortUntyped(cmd.Context(), controller.SortOptions{Store: evals.Store{Dir: evals.DefaultStoreDir(home)},
				Model: client, ModelName: model, Batch: batch, Limit: limit, Now: time.Now, BeforeCall: reprove})
			if werr := writeSortReport(cmd.OutOrStdout(), report, jsonOutput); werr != nil && err == nil {
				err = werr
			}
			return err
		},
	}
	cmd.Flags().StringVar(&model, "model", "sonnet", "The model that sorts")
	cmd.Flags().IntVar(&limit, "limit", 200, "Sort at most this many corrections in one run (1 or more)")
	cmd.Flags().IntVar(&batch, "batch", 25, "Corrections per model call (1 to 50)")
	return cmd
}

// sortFlags checks sort's flags before anything is read or sent.
func sortFlags(limit, batch int) error {
	if limit < 1 {
		return fmt.Errorf("--limit %d: sort at least one correction per run; the limit bounds what a run spends", limit)
	}
	if batch < 1 || batch > 50 {
		return fmt.Errorf("--batch %d: between 1 and 50 corrections per call", batch)
	}
	return nil
}

// writeSortReport prints what a sorting run did, or the report as JSON.
func writeSortReport(w io.Writer, r controller.SortReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "read %d, typed %d", r.Read, r.Sorted)
	if r.Left > 0 {
		fmt.Fprintf(&b, ", %d left for the next run", r.Left)
	}
	b.WriteString("\n")
	for _, p := range r.Problems {
		fmt.Fprintf(&b, "  %s\n", plainText(p))
	}
	if r.Sorted > 0 {
		b.WriteString("The types are proposals: aimux evals review (or E in the TUI) confirms each with y or corrects it with t.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// reviewAnswerLines is how many lines of the agent's answer the review prints before cutting it.
const reviewAnswerLines = 60

// writeReviewItem prints one correction for review: its header, then its context in sections (what was asked, the
// agent's answer with the tools that turn used, what the owner said, how the agent answered), the answer's lines kept
// and cut after reviewAnswerLines with a count.
func writeReviewItem(w io.Writer, i, n int, c evals.Correction, ctx controller.CorrectionContext) error {
	ft := "-"
	if c.FailureType != nil {
		ft = *c.FailureType
	}
	if c.Kind == evals.KindPreference {
		ft = "(preference)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%d of %d · %s · %s · %s\n", i, n, c.CapturedAt.Local().Format("Jan 02 15:04"), plainText(c.Project), plainText(ft))
	if ctx.Missing != "" {
		fmt.Fprintf(&b, "  (%s)\n", plainText(ctx.Missing))
	}
	lines := func(text string, limit int) {
		all := strings.Split(strings.TrimRight(text, "\n"), "\n")
		for j, l := range all {
			if limit > 0 && j == limit {
				fmt.Fprintf(&b, "  (%d more lines)\n", len(all)-limit)
				return
			}
			if strings.TrimSpace(l) == "" {
				b.WriteString("\n")
				continue
			}
			b.WriteString("  " + plainText(l) + "\n")
		}
	}
	answered := "── THE AGENT ANSWERED"
	if ctx.Turn > 0 {
		answered += fmt.Sprintf(" · turn %d", ctx.Turn)
	}
	if len(ctx.Tools) > 0 {
		answered += " · " + plainText(strings.Join(ctx.Tools, ", "))
	}
	b.WriteString("── YOU ASKED\n")
	lines(controller.SaidText(ctx.Asked), 0)
	b.WriteString(answered + "\n")
	lines(ctx.Answer, reviewAnswerLines)
	if ctx.Excerpt != "" {
		b.WriteString("── THE PART THE DETECTOR PICKED\n")
		lines(ctx.Excerpt, 0)
	}
	b.WriteString("── YOU SAID\n")
	lines(controller.SaidText(ctx.YouSaid), 0)
	if ctx.Then != "" {
		b.WriteString("── THEN THE AGENT\n")
		lines(ctx.Then, 0)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// CorrectionContext reads a correction's context from the transcripts of every harness whose provider keeps them,
// then from aimux's archive; the TUI and the CLI review share it.
func CorrectionContext(home string) func(evals.Correction) controller.CorrectionContext {
	open := transcriptOpener(home)
	return func(c evals.Correction) controller.CorrectionContext {
		return controller.ReadCorrectionContext(c, open)
	}
}

// transcriptOpener opens a session's transcript from every harness whose provider keeps them, then aimux's archive.
func transcriptOpener(home string) func(session string) (io.ReadCloser, error) {
	var stores []harness.SessionStore
	for _, p := range provider.NewRegistry(home, config.Config{}).Local() {
		if s, ok := p.(harness.SessionStore); ok {
			stores = append(stores, s)
		}
	}
	return controller.TranscriptOpener(stores, filepath.Join(home, ".aimux", "archive"))
}

// setupRoots is every folder a registered harness keeps its owner's setup in: where a proposed fix may land.
func setupRoots(home string) []string {
	var roots []string
	for _, h := range harnessconfig.Hosts() {
		if r, ok := h.(harnessconfig.SetupRooter); ok {
			roots = append(roots, r.SetupRoots(home)...)
		}
	}
	return roots
}
