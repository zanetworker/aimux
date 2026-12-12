package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-runewidth"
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
			in.Sandboxes, _ = openShellSandboxes() // a gateway that cannot be asked leaves the sandboxes out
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
			// A name too long for its column (a service's problem with what can keep its restart from taking
			// effect) is not cut: it goes on lines of its own, wrapped at 95 columns, with its value under it.
			// Widths are terminal cells: a full-width character takes two.
			width := 0
			for _, row := range f.Rows {
				if w := runewidth.StringWidth(printable(row.Name)); w <= findingNameWidth {
					width = max(width, w)
				}
			}
			for _, row := range f.Rows {
				name := printable(row.Name)
				if w := runewidth.StringWidth(name); w <= findingNameWidth {
					_, _ = fmt.Fprintf(&text, "    %s%s  %s\n", name, strings.Repeat(" ", width-w), printable(row.Value))
					continue
				}
				for _, line := range wrapWords(name, 91, 2) {
					text.WriteString("    " + line + "\n")
				}
				_, _ = fmt.Fprintf(&text, "      %s\n", printable(row.Value))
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

// openShellSandboxes lists the sandboxes of the active OpenShell gateway, with their phase, id and that
// gateway: what the findings and the sandbox delete action both read. A gateway that cannot be asked is an
// error, not an empty list.
func openShellSandboxes() ([]controller.SandboxState, error) {
	if _, err := exec.LookPath("openshell"); err != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := exec.CommandContext(ctx, "openshell", "gateway", "list").Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return nil, fmt.Errorf("openshell gateway list: %w", err)
	}
	gateway, endpoint := activeGateway(string(list))
	if gateway == "" {
		return nil, errors.New("openshell has no active gateway")
	}
	out, err := exec.CommandContext(ctx, "openshell", "-g", gateway, "sandbox", "list", "-o", "json").Output() // #nosec G204 -- the gateway is a name openshell listed
	if err != nil {
		// An openshell without JSON output: its table gives names and phases but no ids, which the
		// findings can use and the delete action refuses to act on.
		var states []controller.SandboxState
		sandboxes, derr := environment.NewOpenShellEnvironment("openshell", environment.OpenShellConfig{Gateway: gateway}).Discover()
		if derr != nil {
			return nil, fmt.Errorf("openshell -g %s sandbox list: %w", gateway, err)
		}
		for _, s := range sandboxes {
			phase := s.Status.String()
			if s.LastAction != "" {
				phase = s.LastAction
			}
			states = append(states, controller.SandboxState{Name: s.SandboxName, Phase: phase, Gateway: gateway, Endpoint: endpoint})
		}
		return states, nil
	}
	states, err := parseSandboxesJSON(out, gateway)
	for i := range states {
		states[i].Endpoint = endpoint
	}
	return states, err
}

// parseSandboxesJSON reads `openshell sandbox list -o json`: each sandbox's name, phase and id, on gateway.
func parseSandboxesJSON(data []byte, gateway string) ([]controller.SandboxState, error) {
	var doc struct {
		Sandboxes []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Phase string `json:"phase"`
		} `json:"sandboxes"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("read the sandbox list: %w", err)
	}
	out := make([]controller.SandboxState, 0, len(doc.Sandboxes))
	for _, s := range doc.Sandboxes {
		out = append(out, controller.SandboxState{Name: s.Name, Phase: s.Phase, ID: s.ID, Gateway: gateway})
	}
	return out, nil
}

// activeGateway is the gateway `openshell gateway list` marks active (a leading *) and its endpoint, empty when
// none is.
func activeGateway(list string) (name, endpoint string) {
	for _, line := range strings.Split(list, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "*" {
			continue
		}
		if len(f) >= 3 {
			endpoint = f[2]
		}
		return f[1], endpoint
	}
	return "", ""
}
