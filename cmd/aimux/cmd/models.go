package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
)

// modelsUsageSpan is how far back the list counts what each model answered.
const modelsUsageSpan = 7 * 24 * time.Hour

func newModelsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "models",
		Short: "List the models aimux knows of: engine, context window, price, your names for them, and how much each answered",
		Long: "One list of the models aimux knows of, put together from where each fact already lives:\n" +
			"Codex's own list of its models (and their context windows), the engines the running model proxy answers\n" +
			"with, the models and roles you named in ~/.aimux/config.yaml, aimux's price table, and the ledger (how\n" +
			"many calls each model answered in the last 7 days), and what status lines reported of sessions' context\n" +
			"windows. WINDOW is the tokens of conversation a model takes. A\n" +
			"model with something missing says what under the table. A model is listed when Codex lists it, you named\n" +
			"it, it answered a call in the last 7 days, or a session's status line reported its window; a Claude model\n" +
			"nothing here has used yet is not listed. A Claude model's WINDOW is a number once a status line reported\n" +
			"one (aimux model proxy route --window, kept in ~/.aimux/windows.json) and reads not known until then.\n" +
			"A model on a Vertex engine (vertex:claude-opus-5-5) takes the window reported for its own route, else the\n" +
			"one reported for the same Claude model; it counts as on only while the running proxy serves that engine as\n" +
			"Vertex, in the project and location the config file says.\n" +
			"Under the table come the sessions seen in the last hour, by how full their window is.\n" +
			"It reads only; the one file it may write is\n" +
			"the index beside the ledger.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			report, err := readModels(cmd.Context(), home, os.Getenv, proxyLiveness, time.Now())
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), report)
			}
			return writeModels(cmd.OutOrStdout(), report)
		},
	}
}

// ModelsReader reads the models list under home: the document `aimux models --json` prints.
func ModelsReader(home string) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		if home == "" {
			return nil, errors.New("the home folder is not known, so the models cannot be listed")
		}
		return readModels(ctx, home, os.Getenv, proxyLiveness, time.Now())
	}
}

// readModels reads each source the list is joined from. A source that cannot be read leaves its column empty and
// is said in the report; only the ledger failing to open is an error.
// proxyLiveness is the model proxy's keyless answer on a port: the engines it answers with, their kinds and
// targets. Empty when nothing there answers as the model proxy.
func proxyLiveness(ctx context.Context, port int) modelproxy.Liveness {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	live, err := readModelLiveness(probe, fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil || live.Service != modelproxy.LivenessService {
		return modelproxy.Liveness{}
	}
	return live
}

func readModels(ctx context.Context, home string, getenv func(string) string, liveness func(context.Context, int) modelproxy.Liveness, now time.Time) (controller.ModelsReport, error) {
	src := controller.ModelSources{DefaultCodex: modelproxy.DefaultCodexModel, Priced: func(model string) bool {
		// The price table names a model without the engine a session reaches it through.
		if prefix, bare, ok := strings.Cut(model, ":"); ok && prefix != "" && !strings.ContainsAny(prefix, "/ ") {
			model = bare
		}
		return cost.Priced(model)
	}}
	if listed, ok := modelproxy.CodexModelList(modelproxy.CodexModelsCache(home, getenv)); ok {
		src.CodexListed = true
		for _, m := range listed {
			src.Codex = append(src.Codex, controller.CodexModelInfo{Name: m.Slug, Window: m.Window})
		}
	}
	// What you named. A settings file with a problem names nothing here, and the report says so.
	configPath := filepath.Join(home, ".aimux", "config.yaml")
	var want func(string) (string, string) // what the file says each engine is; nil without a file to go by
	if _, statErr := os.Stat(configPath); statErr == nil {
		settings, err := parts.Load(configPath)
		if err == nil && len(settings.Validate()) == 0 {
			proxy := settings.Parts["inference-proxy"]
			src.Named, src.Roles = proxy.Models, proxy.Roles
			for name, engine := range proxy.Engines {
				if engine.Type == parts.TypeVertex {
					src.ClaudeEngines = append(src.ClaudeEngines, name)
				}
			}
			want = engineWant(proxy)
		} else {
			src.SettingsProblem = "~/.aimux/config.yaml has a problem, so your names for models and the work that uses them are not shown; aimux setup --check says what is wrong"
		}
	}
	label := parts.MustService("model-proxy").Label
	live := liveness(ctx, parts.InstalledProxyPort(filepath.Join(home, "Library", "LaunchAgents", label+".plist"), modelproxy.StablePort))
	// An engine counts as on only when the running proxy serves it as what the file says it is, kind and target
	// alike: a name the file changed since the proxy started would send its calls where the file no longer says.
	switch {
	case len(live.Engines) == 0:
	case want != nil:
		src.EnginesOn = sameKindEngines(live, want)
	default:
		src.EnginesOn = live.Engines
	}
	used, err := controller.ModelsUsed(filepath.Join(home, ".aimux", "ledger"), now.Add(-modelsUsageSpan))
	if err != nil {
		return controller.ModelsReport{}, fmt.Errorf("read the ledger: %w", err)
	}
	src.Used = used
	// What status lines reported. A file that cannot be read leaves the windows not known, and the report says so.
	if seen, err := controller.ReadWindows(filepath.Join(home, ".aimux", "windows.json")); err == nil {
		src.Seen = seen.Models
		src.Sessions = controller.NearWindow(seen, now, time.Hour)
	} else {
		src.WindowsProblem = "~/.aimux/windows.json could not be read, so no Claude model's window and no session's fill is shown; deleting it lets status lines write it again"
	}
	return controller.Models(src), nil
}

func writeModels(out io.Writer, report controller.ModelsReport) error {
	var text strings.Builder
	for _, problem := range report.Problems {
		text.WriteString(printable(problem) + "\n")
	}
	if len(report.Problems) > 0 {
		text.WriteString("\n")
	}
	if len(report.Rows) == 0 {
		text.WriteString("No models are known yet: Codex has not written its list, no model is named in the settings, and nothing has answered through the proxy.\n")
		_, err := io.WriteString(out, text.String())
		return err
	}
	table := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "MODEL\tENGINE\tWINDOW\tPRICED\tYOUR NAMES\tCALLS 7D\tLAST")
	var notes []string
	for _, r := range report.Rows {
		name := printable(r.Name)
		if r.Default {
			name += " (default)"
		}
		engine := printable(r.Engine)
		if r.EngineKnown && !r.EngineOn {
			engine += " (off)"
		}
		window := "not known"
		if r.Window > 0 {
			window = costCount(int64(r.Window))
		}
		priced := "yes"
		if !r.Priced {
			priced = "no"
		}
		yours := strings.Join(r.Names, ", ")
		if len(r.Roles) > 0 {
			yours += " (" + strings.Join(r.Roles, ", ") + ")"
		}
		if yours == "" {
			yours = "-"
		}
		last := "-"
		if !r.LastAt.IsZero() {
			last = r.LastAt.Local().Format("Jan 2 15:04")
		}
		_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", cut(name, 44), engine, window, priced, cut(printable(yours), 30), r.Calls, last)
		for _, note := range r.Notes {
			// The one note every unpriced model has is said once, under the table.
			if !strings.HasPrefix(note, "no price") {
				notes = append(notes, printable(r.Name)+": "+printable(note))
			}
		}
	}
	_ = table.Flush()
	text.WriteString("\nWINDOW is the tokens of conversation a model takes. A Codex model's comes from Codex's list. A Claude model's is\n")
	text.WriteString("known once a session on it has drawn its status line through the proxy; until then it is not known.\n")
	text.WriteString("PRICED no: aimux counts that model's calls and tokens and puts no cost on them.\n")
	if len(notes) > 0 {
		text.WriteString("\n" + strings.Join(notes, "\n") + "\n")
	}
	if len(report.Sessions) > 0 {
		text.WriteString("\nSessions seen in the last hour, the fullest first:\n\n")
		sessions := tabwriter.NewWriter(&text, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(sessions, "SESSION\tMODEL\tUSED\tWINDOW\tFULL\tLEFT\tSEEN")
		for _, s := range report.Sessions {
			_, _ = fmt.Fprintf(sessions, "%s\t%s\t%s\t%s\t%d%%\t%s\t%s\n", printable(s.Session[:min(len(s.Session), 8)]), cut(printable(s.Model), 36),
				costCount(int64(s.Used)), costCount(int64(s.Window)), s.Percent, costCount(int64(s.Left)), s.At.Local().Format("15:04"))
		}
		_ = sessions.Flush()
	}
	_, err := io.WriteString(out, text.String())
	return err
}
