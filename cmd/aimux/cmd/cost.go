package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/controller"
)

func newCostCmd() *cobra.Command {
	var since, by, session string
	cmd := &cobra.Command{
		Use:   "cost",
		Short: "Show what your sessions spent: model calls and tokens from the ledger",
		Long: "Read the ledger (~/.aimux/ledger) and sum its model calls per session, per model, per day or per\n" +
			"role (--by role: main for a session's main conversation, subagent, background).\n" +
			"It counts the calls that passed the model proxy. A session that talks to its provider directly is not\n" +
			"in it. COST prices each call at public list prices in USD (cache reads and writes at their own rates);\n" +
			"a call paid by a plan is not billed per token, so for it COST is what it would cost at list prices.\n" +
			"SERVED is the model that answered. ASKED AS lists the names the client used when they differ from it,\n" +
			"which is how a Claude model name answered by another engine shows.\n" +
			"--by tool counts tool calls instead: per tool, MCP tools under their server, how many failed, and the time\n" +
			"they took where the harness reported one. It keeps an index (index-v<N>.db) beside the ledger's files.\n" +
			"--by subagent lists subagent runs by their kind and by what their tools show they did: asked to change\n" +
			"files, gathers (the web or an MCP server), runs commands, or reads. It says what a run used, not what\n" +
			"it achieved.\n" +
			"Calls with no session are counted too, in the total and, by session, in a (no session) row.\n" +
			"What the ledger could not show (unreadable or missing lines) is listed under the table.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := costOptions(since, by, session, time.Now())
			if err != nil {
				return err
			}
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory for the ledger: %w", err)
			}
			if opts.By == controller.MeterBySubagent {
				work, err := controller.SubagentWork(filepath.Join(home, ".aimux", "ledger"), opts)
				if errors.Is(err, controller.ErrAmbiguousSession) || errors.Is(err, controller.ErrNoSession) {
					return err
				}
				if err != nil {
					return fmt.Errorf("read the ledger: %w", err)
				}
				return writeSubagentCost(cmd.OutOrStdout(), work, since, jsonOutput)
			}
			if opts.By == controller.MeterByTool {
				tools, err := controller.ToolMeter(filepath.Join(home, ".aimux", "ledger"), opts)
				if errors.Is(err, controller.ErrAmbiguousSession) {
					return err
				}
				if err != nil {
					return fmt.Errorf("read the ledger: %w", err)
				}
				return writeToolCost(cmd.OutOrStdout(), tools, since, jsonOutput)
			}
			report, err := controller.Meter(filepath.Join(home, ".aimux", "ledger"), opts)
			if errors.Is(err, controller.ErrAmbiguousSession) {
				return err
			}
			if err != nil {
				return fmt.Errorf("read the ledger: %w", err)
			}
			if !jsonOutput {
				// Where each budget stands this period, whatever --since says: a budget is a calendar period.
				budgets, err := readBudgets(home, time.Now())
				if err != nil {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Budgets could not be read: %v\n\n", err)
				} else if len(budgets) > 0 {
					writeBudgets(cmd.OutOrStdout(), budgets)
					_, _ = fmt.Fprintln(cmd.OutOrStdout())
				}
			}
			return writeCost(cmd.OutOrStdout(), report, opts.By, since, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&since, "since", "24h", "How far back: a duration such as 90m, 24h or 7d, or all")
	cmd.Flags().StringVar(&by, "by", "session", "Group model calls by session, model, day or role (main, subagent, background); tool: tool calls per tool; subagent: subagent runs by kind and what they did")
	_ = cmd.RegisterFlagCompletionFunc("by", cobra.FixedCompletions(
		[]string{string(controller.MeterBySession), string(controller.MeterByModel), string(controller.MeterByDay), string(controller.MeterByRole), string(controller.MeterByTool), string(controller.MeterBySubagent)}, cobra.ShellCompDirectiveNoFileComp))
	cmd.Flags().StringVar(&session, "session", "", "Only this session: its id, or the start of it")
	return cmd
}

// costOptions turns the flags into meter options. now is when "since" counts back from.
func costOptions(since, by, session string, now time.Time) (controller.MeterOptions, error) {
	opts, err := controller.ParseMeterOptions(since, by, session, now)
	switch {
	case errors.Is(err, controller.ErrMeterBy):
		return opts, fmt.Errorf("unknown --by %q: choose session, model, day, role, tool or subagent", by)
	case errors.Is(err, controller.ErrMeterSince):
		return opts, fmt.Errorf("unknown --since %q: use a duration such as 90m, 24h or 7d, or all", since)
	}
	return opts, err
}

func writeCost(out io.Writer, report controller.MeterReport, by controller.MeterBy, since string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if report.Rows == nil {
			report.Rows = []controller.MeterRow{}
		}
		return enc.Encode(report)
	}
	window := "in the last " + since
	if since == "all" {
		window = "all recorded"
	}
	var text strings.Builder
	if len(report.Rows) == 0 {
		_, _ = fmt.Fprintf(&text, "No model calls recorded %s.\n", window)
		// Only when there is no ledger at all: on a quiet day the proxy is doing its job.
		if report.Files == 0 {
			text.WriteString("The model proxy writes the ledger once it runs a build that has it: aimux upgrade model-proxy\n")
		}
	} else {
		if since == "all" {
			text.WriteString("Model calls, all recorded\n\n")
		} else {
			_, _ = fmt.Fprintf(&text, "Model calls %s\n\n", window)
		}
		header := map[controller.MeterBy]string{controller.MeterBySession: "SESSION", controller.MeterByModel: "MODEL", controller.MeterByDay: "DAY", controller.MeterByRole: "ROLE"}[by]
		served := by != controller.MeterByModel
		table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
		row := func(key, asked, models string, r controller.MeterRow) {
			cells := []string{key, asked}
			if served {
				cells = append(cells, models)
			} else {
				cells = append(cells, costNames(r.Engines))
			}
			cells = append(cells, costNumbers(r)...)
			_, _ = fmt.Fprintln(table, strings.Join(cells, "\t"))
		}
		// By model the row is the served model, so the column beside it names the engine that served it.
		columns := []string{header, "ASKED AS"}
		if served {
			columns = append(columns, "SERVED")
		} else {
			columns = append(columns, "ENGINE")
		}
		_, _ = fmt.Fprintln(table, strings.Join(append(columns, "CALLS", "FAILED", "IN", "CACHED", "OUT", "COST"), "\t"))
		for _, r := range report.Rows {
			key := r.Key
			// The first eight characters of a session id, which --session accepts back.
			if by == controller.MeterBySession && len(key) > 8 {
				key = key[:8]
			}
			if by == controller.MeterBySession && key == "" {
				key = "(no session)"
			}
			models := r.Models
			if !served {
				models = []string{r.Key}
			}
			row(printable(key), costAskedAs(r.Asked, models), costNames(r.Models), r)
		}
		_, _ = fmt.Fprintln(table, strings.Join(totalCells(report.Total), "\t"))
		_ = table.Flush()
	}
	var notes []string
	if report.Total.Requests > report.Total.Unpriced {
		notes = append(notes, "COST: list prices in USD; calls on a plan (ChatGPT, a Claude subscription) are not billed per token")
	}
	if report.Total.Unpriced > 0 {
		notes = append(notes, fmt.Sprintf("≥ %s no price (%s): COST counts the priced calls only",
			plural(report.Total.Unpriced, "call has", "calls have"), printable(strings.Join(report.UnpricedModels, ", "))))
	}
	if n := report.Total.PriceFloor; n > 0 {
		notes = append(notes, "≥ "+plural(n, "call", "calls")+" wrote cache entries of unknown lifetime: priced at the five-minute rate")
	}
	if n := report.Total.Partial; n > 0 {
		whose := "their"
		if n == 1 {
			whose = "its"
		}
		notes = append(notes, "≥ "+plural(n, "call", "calls")+" ended before "+whose+" final usage: priced on what arrived")
	}
	if report.Total.Estimated {
		notes = append(notes, "~ usage was estimated for some of these calls")
	}
	if report.NoUsage > 0 {
		notes = append(notes, plural(report.NoUsage, "call", "calls")+" carried no token figures (counted as requests; their tokens are in no sum)")
	}
	if report.Unmatched > 0 {
		notes = append(notes, plural(report.Unmatched, "call", "calls")+" with no session: the (no session) row, counted in the total")
	}
	if report.Skipped > 0 {
		notes = append(notes, plural(report.Skipped, "line", "lines")+" skipped: written by another version of aimux")
	}
	if report.Torn > 0 {
		notes = append(notes, plural(report.Torn, "line", "lines")+" not whole")
	}
	writers := make([]string, 0, len(report.Gaps))
	for writer := range report.Gaps {
		writers = append(writers, writer)
	}
	slices.Sort(writers)
	for _, writer := range writers {
		missing, ranges := uint64(0), []string{}
		for _, gap := range report.Gaps[writer] {
			missing += gap.To - gap.From + 1
			if gap.From == gap.To {
				ranges = append(ranges, fmt.Sprintf("line %d", gap.From))
			} else {
				ranges = append(ranges, fmt.Sprintf("line %d to %d", gap.From, gap.To))
			}
		}
		notes = append(notes, fmt.Sprintf("%s missing from %s (%s)", plural(int(missing), "line", "lines"), printable(writer), // #nosec G115 -- a line count
			strings.Join(ranges, ", ")))
	}
	if report.Incomplete {
		notes = append(notes, "totals are incomplete")
	}
	if len(notes) > 0 {
		text.WriteString("\n" + strings.Join(notes, "\n") + "\n")
	}
	_, err := io.WriteString(out, text.String())
	return err
}

// writeToolCost prints the tool calls of the ledger: a row per tool, then what could not be counted.
func writeToolCost(out io.Writer, report controller.ToolReport, since string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if report.Rows == nil {
			report.Rows = []controller.ToolRow{}
		}
		return enc.Encode(report)
	}
	window := "in the last " + since
	if since == "all" {
		window = "all recorded"
	}
	var text strings.Builder
	if len(report.Rows) == 0 {
		_, _ = fmt.Fprintf(&text, "No tool calls recorded %s.\n", window)
		if report.Files == 0 {
			text.WriteString("The model proxy writes the ledger once it runs a build that has it: aimux upgrade model-proxy\n")
		} else {
			text.WriteString("Tool calls are recorded from the model proxy build that added them: aimux upgrade model-proxy\n")
		}
	} else {
		if since == "all" {
			text.WriteString("Tool calls, all recorded\n\n")
		} else {
			_, _ = fmt.Fprintf(&text, "Tool calls %s\n\n", window)
		}
		table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "TOOL\tSERVER\tCALLS\tFAILED\tTIME\tTIMED")
		cells := func(name, server string, r controller.ToolRow) {
			_, _ = fmt.Fprintf(table, "%s\t%s\t%d\t%d\t%s\t%s\n", name, server, r.Calls, r.Failed, toolTime(r), fmt.Sprintf("%d of %d", r.Timed, r.Calls))
		}
		for _, r := range report.Rows {
			name, server := printable(r.Tool), printable(r.Server)
			if name == "" {
				name = "(not named)"
			}
			if server == "" {
				server = "-"
			}
			cells(cut(name, 40), cut(server, 24), r)
		}
		cells("total", "", report.Total)
		_ = table.Flush()
	}
	var notes []string
	if report.Total.Timed < report.Total.Calls && report.Total.Calls > 0 {
		notes = append(notes, "TIME sums the calls whose duration is known (TIMED); the harness reports it, and not for every call")
	}
	if report.NotReturned > 0 {
		notes = append(notes, plural(report.NotReturned, "call", "calls")+" a model asked for never came back (in no row)")
	}
	if report.Reported > 0 {
		notes = append(notes, plural(report.Reported, "call", "calls")+" reported by a harness with no record of the call (in no row)")
	}
	if report.Unmatched > 0 {
		notes = append(notes, plural(report.Unmatched, "line", "lines")+" that could be tied to no call")
	}
	if report.Skipped > 0 {
		notes = append(notes, plural(report.Skipped, "line", "lines")+" skipped: written by another version of aimux")
	}
	if report.Torn > 0 {
		notes = append(notes, plural(report.Torn, "line", "lines")+" not whole")
	}
	if report.Missing > 0 {
		notes = append(notes, plural(report.Missing, "line", "lines")+" missing from the ledger's numbering")
	}
	if report.Incomplete {
		notes = append(notes, "totals are incomplete")
	}
	if len(notes) > 0 {
		text.WriteString("\n" + strings.Join(notes, "\n") + "\n")
	}
	_, err := io.WriteString(out, text.String())
	return err
}

// writeSubagentCost prints the subagent runs of the ledger by kind and by what their tools show they did.
func writeSubagentCost(out io.Writer, report controller.SubagentReport, since string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	window := "in the last " + since
	if since == "all" {
		window = "all recorded"
	}
	var text strings.Builder
	if len(report.Rows) == 0 {
		_, _ = fmt.Fprintf(&text, "No subagent runs recorded %s.\n", window)
		if report.Files == 0 {
			text.WriteString("The model proxy writes the ledger once it runs a build that has it: aimux upgrade model-proxy\n")
		}
	} else {
		if since == "all" {
			text.WriteString("Subagent runs, all recorded\n\n")
		} else {
			_, _ = fmt.Fprintf(&text, "Subagent runs %s\n\n", window)
		}
		table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "KIND\tDID\tRUNS\tMODEL CALLS\tTOOL CALLS\tTOKENS")
		for _, r := range report.Rows {
			_, _ = fmt.Fprintf(table, "%s\t%s\t%d\t%d\t%d\t%s\n", cut(printable(r.Type), 32), r.Did, r.Runs, r.ModelCalls, r.ToolCalls, costCount(r.Tokens))
		}
		_, _ = fmt.Fprintf(table, "total\t\t%d\t%d\t%d\t%s\n", report.Total.Runs, report.Total.ModelCalls, report.Total.ToolCalls, costCount(report.Total.Tokens))
		_ = table.Flush()
		text.WriteString("\nDID is read from the tools a run used: what it used, not what it achieved. TOKENS is input, cached included, and output.\n")
		for _, r := range report.Rows {
			if r.Type == "unknown" {
				text.WriteString("unknown: nothing recorded the run's kind; the harness reports it, through the collector.\n")
				break
			}
		}
	}
	if report.Incomplete {
		text.WriteString("The ledger has lines that could not be read, so this may be short.\n")
	}
	_, err := io.WriteString(out, text.String())
	return err
}

// toolTime is the time a row's timed calls took, or "-" when none of them has a duration.
func toolTime(r controller.ToolRow) string {
	if r.Timed == 0 {
		return "-"
	}
	d := time.Duration(r.DurationMs) * time.Millisecond
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", r.DurationMs)
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.1fm", d.Minutes())
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

// totalCells is the last row: the sums, with nothing under the name columns.
func totalCells(r controller.MeterRow) []string {
	// Under the key, ASKED AS, and SERVED or ENGINE.
	return append([]string{"total", "", ""}, costNumbers(r)...)
}

// costNumbers is a row's counts. Every token count of a row with estimated usage is marked, the cached one too.
func costNumbers(r controller.MeterRow) []string {
	mark := func(n int64) string {
		if r.Estimated && n > 0 {
			return "~" + costCount(n)
		}
		return costCount(n)
	}
	return []string{strconv.Itoa(r.Requests), strconv.Itoa(r.Failed), mark(r.InputTokens), mark(r.CachedTokens), mark(r.OutputTokens), costMoney(r)}
}

// costMoney is a row's cost: "unpriced" when none of its calls has a price, "≥$x" when some have none or an
// answered call's usage never arrived (the figure counts what is known), "~$x" when usage was estimated.
func costMoney(r controller.MeterRow) string {
	switch {
	case r.Requests > 0 && r.Unpriced == r.Requests:
		return "unpriced"
	case r.Unpriced > 0 || r.UsageUnknown > 0 || r.Partial > 0 || r.PriceFloor > 0:
		return fmt.Sprintf("≥$%.2f", r.CostUSD)
	case r.Estimated:
		return fmt.Sprintf("~$%.2f", r.CostUSD)
	}
	return fmt.Sprintf("$%.2f", r.CostUSD)
}

// costAskedAs is the names the client asked for that are not the model that answered, or "-" when it asked for
// what it got.
func costAskedAs(asked, served []string) string {
	var other []string
	for _, name := range asked {
		if !slices.Contains(served, name) {
			other = append(other, name)
		}
	}
	if len(other) == 0 {
		return "-"
	}
	return costNames(other)
}

// costNames joins model names for a cell, cut so one long list cannot widen the table past a terminal.
func costNames(names []string) string {
	clean := make([]string, len(names))
	for i, name := range names {
		clean[i] = printable(name)
	}
	return cut(strings.Join(clean, ", "), 40)
}

// costCount is a token count as a table shows it: whole below a thousand, then with one decimal.
func costCount(n int64) string {
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 999950:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
}
