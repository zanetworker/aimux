package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/mcpproxy"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/toolgateway"
)

func newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the health of aimux background services",
		Long: "Check the model proxy, MCP proxy, tool gateway, collector and remote serve without starting them.\n" +
			"Use --json for machine-readable output. The exit code is 1 if a service needs attention.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory for service status: %w", err)
			}
			cfg, _ := config.Load(config.DefaultPath())
			version := cmd.Root().Version
			probes := defaultStatusProbes(defaultStatusEnv(home, version, cfg))
			o := controller.ServicesOverview(ctx, version, probes, 2*time.Second)
			return runStatus(ctx, o, cmd.OutOrStdout(), time.Now(), jsonOutput)
		},
	}
}

// defaultStatusEnv is where the services are found on this machine.
func defaultStatusEnv(home, version string, cfg config.Config) statusEnv {
	gateway := toolgateway.ControlClient{Path: toolgateway.ControlSocketPath(home)}
	// The model proxy is where its job starts it: the usual port, unless the job says another.
	remoteJob := filepath.Join(home, "Library", "LaunchAgents", parts.MustService("remote-serve").Label+".plist")
	model := parts.MustService("model-proxy")
	modelPort := parts.InstalledProxyPort(filepath.Join(home, "Library", "LaunchAgents", model.Label+".plist"), modelproxy.StablePort)
	return statusEnv{
		modelAddr:       fmt.Sprintf("127.0.0.1:%d", modelPort),
		mcpAddr:         fmt.Sprintf("127.0.0.1:%d", restartPort(home, defaultPort, false)),
		gatewayAddr:     toolgateway.ReadonlyAddr,
		collectorAddr:   fmt.Sprintf("127.0.0.1:%d", cfg.OTELReceiverPort()),
		remoteAddr:      remoteServeAddr(remoteJob, cfg),
		remoteLocalOnly: remoteServeLocalOnly(remoteJob),
		plistDir:        filepath.Join(home, "Library", "LaunchAgents"),
		cliVersion:      version,
		gatewayStatus: gateway.Status,
	}
}

// remoteServeAddr is where remote serve listens, read as its own flags are: the job's --port, else
// remote_access.port, else the registry's port. A last --port of 0 means the default to the serve too; one that is
// no port is passed over, as the serve would refuse to start with it.
func remoteServeAddr(jobFile string, cfg config.Config) string {
	port := parts.MustService("remote-serve").Port
	if cfg.RemoteAccess.Port > 0 {
		port = cfg.RemoteAccess.Port
	}
	// Read, not edited: a job file with comments, which the editor refuses, still gives its port.
	// As the serve's flags are read: the last --port wins, and nothing after -- is a flag.
	args := mcpproxy.ReadPlistArgs(jobFile)
	last := ""
	for i, arg := range args {
		if arg == "--" {
			break
		}
		value, joined := strings.CutPrefix(arg, "--port=")
		if arg == "--port" && i+1 < len(args) {
			value, joined = args[i+1], true
		}
		if joined {
			last = value
		}
	}
	if p, err := strconv.ParseInt(last, 0, 32); err == nil && p >= 1 && p <= 65535 {
		port = int(p)
	}
	return fmt.Sprintf("127.0.0.1:%d", port)
}

// remoteServeLocalOnly reports whether remote serve's job runs it with --local-only, read as its flags are: the last
// one wins and nothing after -- is a flag. No job, or one that cannot be read, is not local-only.
func remoteServeLocalOnly(jobFile string) bool {
	localOnly := false
	for _, arg := range mcpproxy.ReadPlistArgs(jobFile) {
		if arg == "--" {
			break
		}
		if value, ok := strings.CutPrefix(arg, "--local-only="); ok {
			localOnly, _ = strconv.ParseBool(value)
		} else if arg == "--local-only" {
			localOnly = true
		}
	}
	return localOnly
}

func runStatus(_ context.Context, o controller.StatusOverview, out io.Writer, now time.Time, asJSON bool) error {
	items, count := statusAttention(o)
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(statusDocument(o)); err != nil {
			return fmt.Errorf("write status JSON: %w", err)
		}
	} else if err := writeStatusTable(o, out, now, items, count); err != nil {
		return fmt.Errorf("write status table: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%s", plural(count, "service needs attention", "services need attention"))
	}
	return nil
}

// statusWire is the status as JSON: what `aimux status --json` prints and the dashboard reads.
type statusWire struct {
	controller.StatusOverview
	Attention []controller.Attention `json:"attention"`
}

// statusDocument carries what the table shows: the same problems with their fixes, and times in UTC.
func statusDocument(o controller.StatusOverview) statusWire {
	items, _ := statusAttention(o)
	wire := statusWire{StatusOverview: controller.StatusOverview{CLIBuild: o.CLIBuild, Services: slices.Clone(o.Services)}, Attention: items}
	if wire.Attention == nil {
		wire.Attention = []controller.Attention{}
	}
	for i := range wire.Services {
		wire.Services[i].StartedAt = utcTime(wire.Services[i].StartedAt)
		wire.Services[i].LastActivity = utcTime(wire.Services[i].LastActivity)
	}
	return wire
}

// statusAttention lists unhealthy services' items first. The controller has already given every down or degraded
// row its reason as an item.
func statusAttention(o controller.StatusOverview) ([]controller.Attention, int) {
	var unhealthy, other controller.StatusOverview
	for _, service := range o.Services {
		switch service.State {
		case controller.ServiceDown, controller.ServiceDegraded:
			unhealthy.Services = append(unhealthy.Services, service)
		case controller.ServiceOK:
			if len(service.Attention) > 0 {
				other.Services = append(other.Services, service)
			}
		}
	}
	return append(unhealthy.Attention(), other.Attention()...), len(unhealthy.Services) + len(other.Services)
}

func writeStatusTable(o controller.StatusOverview, out io.Writer, now time.Time, items []controller.Attention, count int) error {
	var text strings.Builder
	version := o.CLIBuild
	if controller.BuildNumber(version) != version {
		version = version[:strings.LastIndex(version, "-g")]
	}
	summary := "all ok"
	if count > 0 {
		summary = plural(count, "needs attention", "need attention")
	}
	_, _ = fmt.Fprintf(&text, "aimux %s    %s, %s\n\n", statusCell(shortVersion(version), 48),
		plural(len(o.Services), "service", "services"), summary)

	table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "SERVICE\tSTATE\tBUILD\tUP\tADDRESS\tLAST ACTIVITY")
	for _, service := range o.Services {
		build, up, addr, activity := statusColumns(service, now)
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", statusCell(service.Name, 12), service.State,
			statusCell(build, 24), statusCell(up, 7), statusCell(addr, 15), statusCell(activity, 18))
	}
	_ = table.Flush()

	if len(items) > 0 {
		text.WriteByte('\n')
		const maxFixWidth, lineWidth = 70, 99
		// A row whose problem, two spaces and fix would pass 99 columns is not cut: its problem goes on lines of
		// its own, wrapped and whole, and its fix under it, whole, after the other rows. So is a fix wider than its
		// column. The longest such row leaves the table first, until the rest fit.
		var inTable []controller.Attention
		for _, item := range items {
			if runewidth.StringWidth(printable(item.Fix)) <= maxFixWidth {
				inTable = append(inTable, item)
			}
		}
		for {
			widest, problemWidth, fixWidth := -1, 0, len("FIX")
			for i, item := range inTable {
				p, f := runewidth.StringWidth(printable(item.Problem)), runewidth.StringWidth(printable(item.Fix))
				problemWidth, fixWidth = max(problemWidth, p), max(fixWidth, f)
				if widest < 0 || p+f > runewidth.StringWidth(printable(inTable[widest].Problem))+runewidth.StringWidth(printable(inTable[widest].Fix)) {
					widest = i
				}
			}
			if widest < 0 || problemWidth+2+fixWidth <= lineWidth {
				break
			}
			inTable = slices.Delete(inTable, widest, widest+1)
		}
		_, _ = fmt.Fprintln(table, "NEEDS ATTENTION\tFIX")
		for _, item := range inTable {
			_, _ = fmt.Fprintf(table, "%s\t%s\n", statusCell(item.Problem, lineWidth), statusCell(item.Fix, maxFixWidth))
		}
		_ = table.Flush()
		for _, item := range items {
			if slices.Contains(inTable, item) {
				continue
			}
			for _, line := range wrapWords(printable(item.Problem), lineWidth, 2) {
				text.WriteString(line + "\n")
			}
			_, _ = fmt.Fprintf(&text, "  %s\n", printable(item.Fix))
		}
	}
	_, err := io.WriteString(out, text.String())
	return err
}

// wrapWords breaks text between words so no line passes width, later lines starting with hang spaces; a word longer
// than a line keeps a line of its own, whole.
func wrapWords(text string, width, hang int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case runewidth.StringWidth(line)+1+runewidth.StringWidth(word) > width:
			lines = append(lines, line)
			line = strings.Repeat(" ", hang) + word
		default:
			line += " " + word
		}
	}
	return append(lines, line)
}

func statusColumns(service controller.ServiceStatus, now time.Time) (build, up, addr, activity string) {
	if service.State == controller.ServiceNotInstalled {
		return "-", "-", "-", "-"
	}
	build = shortVersion(controller.BuildNumber(service.Build))
	if build == "" {
		build = "-"
	}
	switch {
	case service.BuildNote != "":
		build += " (" + service.BuildNote + ")"
	case service.Build != "" && len(service.Attention) > 0:
		build += " !"
	}
	if service.StartedAt != nil {
		up = strings.TrimSuffix(mcpproxy.Ago(now, *service.StartedAt), " ago")
	}
	activity = service.ActivityNote
	switch {
	// For an unhealthy row the reason matters more than when it last worked.
	case service.State == controller.ServiceDown,
		service.State == controller.ServiceDegraded && service.Reason != "":
		activity = service.Reason
	case service.LastActivity != nil:
		activity = strings.TrimSpace(activity + " " + mcpproxy.Ago(now, *service.LastActivity))
	case activity == "turn" || activity == "call" || activity == "span":
		activity = ""
	}
	return build, up, service.Address, activity
}

func statusCell(value string, width int) string {
	if value == "" {
		return "-"
	}
	return cut(printable(value), width)
}

func utcTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
