package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/environment"
)

// findingNameWidth is the room a finding's row gives its name: enough for what a service needs, said in full.
const findingNameWidth = 72

// findingsReadLimit bounds the reads outside the ledger: the services and the sandbox list.
const findingsReadLimit = 6 * time.Second

func newFindingsCmd() *cobra.Command {
	var since, fix string
	var yes bool
	cmd := &cobra.Command{
		Use:   "findings",
		Short: "Show what is worth a look on this machine, each with what to do about it",
		Long: "Read the ledger and this machine's state and list what is worth a look: services that need\n" +
			"attention, sandboxes in Error, tools that fail often, tool calls a model asked for that never came\n" +
			"back, MCP servers nothing called, where tool time goes, and what subagents spent by what they did.\n" +
			"Each finding says what to do about it. What can break or cost now comes first.\n" +
			"It says only what the record shows: an MCP server is called unused against the days the ledger\n" +
			"covers, and not at all before it covers a week. Exits 0 whether or not there are findings.\n\n" +
			"--fix <id> acts on an item of the System overview's \"needs you\" list: it shows what the action\n" +
			"would do, asks (twice, naming what cannot be undone, when it cannot be undone), does it and writes it\n" +
			"to the ledger. The id is an action's (service:model-proxy:older-build/upgrade) or, when it has one\n" +
			"action, its item's (service:model-proxy:older-build); an unknown id lists the actions there are.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, err := costOptions(since, "", "", time.Now())
			if err != nil {
				return err
			}
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory for the ledger: %w", err)
			}
			if fix != "" {
				if jsonOutput {
					return errors.New("--fix shows what it would do and asks before doing it: it has no --json; leave --json out")
				}
				// An interrupt cancels a running upgrade's wait; the controller then puts the previous program back.
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				cwd, _ := os.Getwd()
				o := controller.SystemOverview(SystemReader(home, rootCmd.Version, cwd)(ctx))
				return runFix(ctx, o, fix, ActionRunners(home, rootCmd.Version), yes,
					bufio.NewReader(cmd.InOrStdin()), cmd.OutOrStdout(), filepath.Join(home, ".aimux", "ledger"), time.Now)
			}
			report, err := FindingsReader(home, rootCmd.Version)(cmd.Context(), opts.Since)
			if err != nil {
				return fmt.Errorf("read the ledger: %w", err)
			}
			return writeFindings(cmd.OutOrStdout(), report, since, jsonOutput)
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "How far back to look at what happened: a duration such as 24h or 7d, or all")
	cmd.Flags().StringVar(&fix, "fix", "", "Act on a \"needs you\" item: its action's id, or the item's when it has one action")
	cmd.Flags().BoolVar(&yes, "yes", false, "With --fix: do it without asking")
	return cmd
}

// FindingsReader reads what is worth a look on this machine: the function `aimux findings` prints from, handed
// to the dashboard and the TUI so the three say the same. It gathers what lives outside the ledger (what the
// services need, the sandboxes, the MCP servers the owner configured) and leaves the working out to the
// controller. A part that cannot be read is left out; the findings from the rest stand.
func FindingsReader(home, version string) func(context.Context, time.Time) (controller.FindingsReport, error) {
	return func(ctx context.Context, since time.Time) (controller.FindingsReport, error) {
		ctx, cancel := context.WithTimeout(ctx, findingsReadLimit)
		defer cancel()
		in := controller.FindingsInputs{LedgerDir: filepath.Join(home, ".aimux", "ledger"), Now: time.Now(), Since: since}
		cfg, _ := config.Load(config.DefaultPath())
		overview := controller.ServicesOverview(ctx, version, defaultStatusProbes(defaultStatusEnv(home, version, cfg)), 2*time.Second)
		in.Attention, _ = statusAttention(overview)
		in.MCPServers = claudeMCPServers(filepath.Join(home, ".claude.json"))
		if cfg.Remote.Backend == "openshell" {
			in.Sandboxes = openShellSandboxes()
		}
		return controller.UsageFindings(in)
	}
}

// claudeMCPServers is the names of the MCP servers in Claude Code's own config file: the keys of its top-level
// mcpServers. Only the names are taken; an entry's command, arguments and environment are never decoded. A file
// that is missing or cannot be read gives none.
func claudeMCPServers(path string) []string {
	raw, err := os.ReadFile(path) // #nosec G304 -- Claude Code's config file in the owner's home
	if err != nil {
		return nil
	}
	var doc struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	names := make([]string, 0, len(doc.Servers))
	for name := range doc.Servers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func writeFindings(out io.Writer, report controller.FindingsReport, since string, asJSON bool) error {
	if asJSON {
		return writeJSON(out, report)
	}
	window := "the last " + since
	if since == "all" {
		window = "everything recorded"
	}
	var text strings.Builder
	if len(report.Findings) == 0 {
		_, _ = fmt.Fprintf(&text, "Nothing worth a look in %s.\n", window)
		if report.Files == 0 {
			text.WriteString("No ledger has been written on this machine yet, so this covers the services and sandboxes only.\n")
		}
	} else {
		_, _ = fmt.Fprintf(&text, "Worth a look, from %s\n", window)
		for _, f := range report.Findings {
			mark := " "
			if f.Level == controller.FindingWarn {
				mark = "!"
			}
			_, _ = fmt.Fprintf(&text, "\n%s %s\n", mark, printable(f.Title))
			width := 0
			for _, row := range f.Rows {
				width = max(width, len([]rune(printable(row.Name))))
			}
			width = min(width, findingNameWidth)
			for _, row := range f.Rows {
				_, _ = fmt.Fprintf(&text, "    %-*s  %s\n", width, cut(printable(row.Name), findingNameWidth), printable(row.Value))
			}
			if f.Fix != "" {
				_, _ = fmt.Fprintf(&text, "    do: %s\n", printable(f.Fix))
			}
		}
	}
	if report.Incomplete {
		text.WriteString("\nThe ledger has lines that could not be read, so this may be short.\n")
	}
	_, err := io.WriteString(out, text.String())
	return err
}

// openShellSandboxes lists the sandboxes of the default gateway with their phase: what the findings and the
// sandbox delete action both read. Discover and not ListSandboxes: it keeps a sandbox that is being deleted apart
// from one in Error. None when openshell cannot be asked.
func openShellSandboxes() []controller.SandboxState {
	var out []controller.SandboxState
	sandboxes, _ := environment.NewOpenShellEnvironment("openshell", environment.OpenShellConfig{}).Discover()
	for _, s := range sandboxes {
		phase := s.Status.String()
		if s.LastAction != "" {
			phase = s.LastAction // "Deleting": on its way out, nothing to do
		}
		out = append(out, controller.SandboxState{Name: s.SandboxName, Phase: phase})
	}
	return out
}
