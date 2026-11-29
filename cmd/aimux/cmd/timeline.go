package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/controller"
)

// ledgerDir is the owner's ledger folder.
func ledgerDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home directory for the ledger: %w", err)
	}
	return filepath.Join(home, ".aimux", "ledger"), nil
}

// sessionReadError says a controller error in the command's words: the two that are the caller's to fix pass
// as they are, anything else is a failure to read.
func sessionReadError(err error) error {
	if errors.Is(err, controller.ErrNoSession) || errors.Is(err, controller.ErrAmbiguousSession) {
		return err
	}
	return fmt.Errorf("read the ledger: %w", err)
}

func newTimelineCmd() *cobra.Command {
	var by string
	cmd := &cobra.Command{
		Use:   "timeline <session>",
		Short: "Show what happened in a session: each model call and the tool calls it asked for, or the session per agent",
		Long: "Read the ledger (~/.aimux/ledger) and list one session in order: each model call, and under it the\n" +
			"tool calls its answer asked for, with the agent that made them, how they went and how long they took.\n" +
			"<session> is the session's id or the start of it. LEARNED says how a line was learned: seen (the\n" +
			"model proxy carried it) or reported (the harness said so).\n\n" +
			"--by agent sums the session per agent instead, as a tree: the main conversation (root), each subagent\n" +
			"under the agent that started it, and the harness's own side work (background). For each: its model\n" +
			"calls and the models that answered, how many answers reasoned, its tokens, its tool calls and\n" +
			"failures, its MCP servers, and the time its tools took where the harness reported one.\n\n" +
			"Both show names, counts and timings, never a prompt, an answer, a command or a path: the ledger holds\n" +
			"none. The calls are what the model proxy recorded, so a session that talked to its provider directly\n" +
			"has none; durations and a subagent's kind are what the collector recorded from its telemetry.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if by != "call" && by != "agent" && by != "span" {
				return fmt.Errorf("unknown --by %q: choose call, agent or span", by)
			}
			if by == "span" && !jsonOutput {
				return errors.New("--by span is the data the Timeline screens draw: add --json, or press w on a session in aimux")
			}
			cmd.SilenceUsage = true
			dir, err := ledgerDir()
			if err != nil {
				return err
			}
			if by == "span" {
				spans, err := controller.SessionWaterfall(dir, args[0])
				if err != nil {
					return sessionReadError(err)
				}
				return writeJSON(cmd.OutOrStdout(), spans)
			}
			if by == "agent" {
				profile, err := controller.SessionProfile(dir, args[0])
				if err != nil {
					return sessionReadError(err)
				}
				return writeProfile(cmd.OutOrStdout(), profile, jsonOutput)
			}
			report, err := controller.Timeline(dir, args[0])
			if err != nil {
				return sessionReadError(err)
			}
			return writeTimeline(cmd.OutOrStdout(), report, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&by, "by", "call", "call: every call in order; agent: the session summed per agent, as a tree; span: every call as a stretch of time (with --json)")
	_ = cmd.RegisterFlagCompletionFunc("by", cobra.FixedCompletions([]string{"call", "agent", "span"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// sessionHeading is a session in one line: its id, its harness and where it runs, as far as anything said.
func sessionHeading(s controller.TimelineSession) string {
	parts := []string{"Session " + printable(s.ID)}
	if harness := strings.TrimSpace(printable(s.Harness) + " " + printable(s.HarnessVersion)); harness != "" {
		parts = append(parts, harness)
	}
	if s.Place != "" {
		place := printable(s.Place)
		if s.Sandbox != "" {
			place += " " + printable(s.Sandbox)
		}
		parts = append(parts, place)
	}
	if s.Profile != "" {
		parts = append(parts, "profile "+printable(s.Profile))
	}
	if s.Launcher != "" {
		parts = append(parts, "started by aimux "+printable(s.Launcher))
	}
	if !s.FirstAt.IsZero() {
		first, last := s.FirstAt.Local(), s.LastAt.Local()
		span := first.Format("2006-01-02 15:04") + " to " + last.Format("15:04")
		if first.Format("2006-01-02") != last.Format("2006-01-02") {
			span = first.Format("2006-01-02 15:04") + " to " + last.Format("2006-01-02 15:04")
		}
		parts = append(parts, span)
	}
	return strings.Join(parts, " · ")
}

// took is a duration for a table cell, or "not known" when nothing measured it.
func took(ms int64, known bool) string {
	if !known {
		return "not known"
	}
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", ms)
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.1fm", d.Minutes())
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

// shortAgent is an agent's id as a table shows it: root and background as they are, a subagent's id cut.
func shortAgent(id string) string {
	return cut(printable(id), 12)
}

func writeTimeline(out io.Writer, report controller.TimelineReport, asJSON bool) error {
	if asJSON {
		return writeJSON(out, report)
	}
	var text strings.Builder
	text.WriteString(sessionHeading(report.Session) + "\n")
	for _, a := range report.Agents {
		line := "  " + shortAgent(a.ID)
		if a.Type != "" {
			line += " (" + printable(a.Type) + ")"
		}
		if a.Parent != "" {
			line += ", started by " + shortAgent(a.Parent)
		}
		text.WriteString(line + "\n")
	}
	if len(report.Entries) > 0 {
		text.WriteString("\n")
		table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "TIME\tAGENT\tWHAT\tOUTCOME\tTOOK\tTOKENS\tLEARNED")
		for _, e := range report.Entries {
			what, tokens := printable(e.What), "-"
			if e.Kind == controller.TimelineTool {
				if what == "" {
					what = "(tool not named)"
				}
				if e.Server != "" {
					what = printable(e.Server) + ": " + what
				}
				what = "  " + what
			} else {
				if what == "" {
					what = "(model not named)"
				}
				tokens = fmt.Sprintf("%s in, %s cached, %s out", costCount(e.InputTokens), costCount(e.CachedTokens), costCount(e.OutputTokens))
				if e.UsageUnknown {
					tokens = "not known"
				}
				switch {
				case e.Reasoned != nil && *e.Reasoned:
					what += " · reasoned"
				case e.Effort != "":
					what += " · " + printable(e.Effort)
				}
			}
			outcome := printable(e.Outcome)
			if e.ErrorType != "" {
				outcome += " (" + printable(e.ErrorType) + ")"
			}
			_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.At.Local().Format("15:04:05"), shortAgent(e.Agent), cut(what, 48),
				outcome, took(e.DurationMs, e.DurationKnown), tokens, printable(e.Learned))
		}
		_ = table.Flush()
	}
	var notes []string
	if len(report.NotSeen) > 0 {
		notes = append(notes, "The model proxy has no record of this session's "+strings.Join(report.NotSeen, " or ")+
			": it talked to its provider directly, or ran before the proxy recorded them.")
	}
	if n := len(report.NotReturned); n > 0 {
		notes = append(notes, plural(n, "tool call", "tool calls")+" a model asked for never came back.")
	}
	if report.Reported > 0 {
		notes = append(notes, plural(report.Reported, "tool call", "tool calls")+" reported by the harness with no record of the call (not listed).")
	}
	if report.Incomplete {
		notes = append(notes, "The ledger has lines that could not be read, so this may be short.")
	}
	if len(notes) > 0 {
		text.WriteString("\n" + strings.Join(notes, "\n") + "\n")
	}
	_, err := io.WriteString(out, text.String())
	return err
}

func writeProfile(out io.Writer, profile controller.Profile, asJSON bool) error {
	if asJSON {
		return writeJSON(out, profile)
	}
	var text strings.Builder
	text.WriteString(sessionHeading(profile.Session) + "\n\n")
	table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "AGENT\tKIND\tMODEL CALLS\tREASONED\tIN\tCACHED\tOUT\tTOOLS\tFAILED\tTOOL TIME")
	sums := func(name, kind string, s controller.ProfileSums) {
		// How many answers reasoned, of those that show it; the rest are named apart.
		reasoned := "not known"
		if shown := s.Reasoned + s.NotReasoned; shown > 0 {
			reasoned = fmt.Sprintf("%d of %d", s.Reasoned, shown)
			if s.ReasonedUnknown > 0 {
				reasoned += fmt.Sprintf(" (+%d not known)", s.ReasonedUnknown)
			}
		} else if s.ModelCalls == 0 {
			reasoned = "-"
		}
		toolTime := "-"
		if s.ToolTimed > 0 {
			toolTime = took(s.ToolMs, true)
			if s.ToolTimed < s.ToolCalls {
				toolTime += fmt.Sprintf(" (%d of %d)", s.ToolTimed, s.ToolCalls)
			}
		} else if s.ToolCalls > 0 {
			toolTime = "not known"
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%d\t%d\t%s\n", name, kind, s.ModelCalls, reasoned,
			costCount(s.InputTokens), costCount(s.CachedTokens), costCount(s.OutputTokens), s.ToolCalls, s.ToolFailed, toolTime)
	}
	var flat []*controller.ProfileAgent
	assumed := false
	var walk func(a *controller.ProfileAgent, depth int)
	walk = func(a *controller.ProfileAgent, depth int) {
		kind := printable(a.Type)
		if kind == "" {
			kind = "-"
		}
		name := strings.Repeat("  ", depth) + shortAgent(a.ID)
		if a.ParentAssumed {
			name += " *"
			assumed = true
		}
		sums(name, kind, a.Total)
		flat = append(flat, a)
		for _, child := range a.Agents {
			walk(child, depth+1)
		}
	}
	for _, a := range profile.Agents {
		walk(a, 0)
	}
	sums("session", "", profile.Total)
	_ = table.Flush()
	if len(flat) > 1 {
		text.WriteString("\nA row includes the agents listed under it.\n")
	}
	if assumed {
		text.WriteString("* nothing said which agent started it; placed under root, which is what starts a subagent.\n")
	}

	// What each agent did itself: its models, its tools, its MCP servers.
	for _, a := range flat {
		var lines []string
		list := func(label string, items []string) {
			if len(items) > 0 {
				lines = append(lines, "  "+label+": "+strings.Join(items, ", "))
			}
		}
		counted := func(in []controller.NameCount) []string {
			var names []string
			for _, n := range in {
				names = append(names, printable(n.Name)+" ×"+strconv.Itoa(n.Count))
			}
			return names
		}
		var tools []string
		for _, t := range a.Tools {
			name := printable(t.Tool)
			if name == "" {
				name = "(not named)"
			}
			if t.Server != "" {
				name = printable(t.Server) + ": " + name
			}
			name += " ×" + strconv.Itoa(t.Calls)
			if t.Failed > 0 {
				name += fmt.Sprintf(" (%d failed)", t.Failed)
			}
			tools = append(tools, name)
		}
		list("models", counted(a.Models))
		list("effort", counted(a.Efforts))
		list("tools", tools)
		list("MCP servers", counted(a.Servers))
		if len(lines) > 0 {
			text.WriteString("\n" + shortAgent(a.ID) + "\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	var notes []string
	if len(profile.NotSeen) > 0 {
		notes = append(notes, "The model proxy has no record of this session's "+strings.Join(profile.NotSeen, " or ")+
			": it talked to its provider directly, or ran before the proxy recorded them.")
	}
	if profile.NotReturned > 0 {
		notes = append(notes, plural(profile.NotReturned, "tool call", "tool calls")+" a model asked for never came back.")
	}
	if profile.Reported > 0 {
		notes = append(notes, plural(profile.Reported, "tool call", "tool calls")+" reported by the harness with no record of the call (in no row).")
	}
	if profile.NoUsage > 0 {
		notes = append(notes, plural(profile.NoUsage, "model call", "model calls")+" carried no token figures (their tokens are in no sum).")
	}
	if profile.Incomplete {
		notes = append(notes, "The ledger has lines that could not be read, so this may be short.")
	}
	if len(notes) > 0 {
		text.WriteString("\n" + strings.Join(notes, "\n") + "\n")
	}
	_, err := io.WriteString(out, text.String())
	return err
}
