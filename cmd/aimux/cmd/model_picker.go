package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/modelproxy"
)

// pickerAllVar makes a launch offer every model the proxy can answer, as --all does for the command.
const pickerAllVar = "AIMUX_PICKER_ALL"

// pickerFileName is where the lineup is written, beside aimux's own files. A launch hands Claude Code this
// path with --settings; it is rewritten at each launch, so it always says what the proxy can answer now.
const pickerFileName = "model-picker.json"

// pickerPath is the lineup's file under home.
func pickerPath(home string) string { return filepath.Join(home, ".aimux", pickerFileName) }

// readLineup builds the lineup from what the proxy and Codex say now. A shell whose sessions do not go
// through the proxy gets no lineup at all: its sessions would be offered models nothing there can answer, and
// its own picker rows, which aimux's would replace, are the ones that work. why says so when it is empty.
func readLineup(ctx context.Context, home string, getenv func(string) string, all bool) (lineup controller.Lineup, why string, err error) {
	if route := modelproxy.RouteOf(getenv, ""); !route.Through {
		return controller.Lineup{}, "this shell's sessions do not go through the model proxy (" + route.Mode + "), so Claude Code keeps its own picker", nil
	}
	report, err := readModels(ctx, home, getenv, proxyEngines, time.Now())
	if err != nil {
		return controller.Lineup{}, "", err
	}
	return controller.PickerLineup(report, all), "", nil
}

// writeLineup writes the lineup as a Claude Code settings file and answers with its path. A lineup with no
// rows writes nothing and answers with an empty path: a launch then adds no --settings and Claude Code keeps
// the picker it would have had.
func writeLineup(home string, l controller.Lineup) (string, error) {
	doc, ok := controller.PickerSettings(l)
	if !ok {
		return "", nil
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	path := pickerPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("make the aimux folder: %w", err)
	}
	// Written whole or not at all: two launches at once must never hand Claude Code half a file.
	temp, err := os.CreateTemp(filepath.Dir(path), ".model-picker-*.json")
	if err != nil {
		return "", fmt.Errorf("write the picker: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("write the picker: %w", err)
	}
	if _, err := temp.Write(append(data, '\n')); err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("write the picker: %w", err)
	}
	if err := temp.Close(); err != nil {
		return "", fmt.Errorf("write the picker: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return "", fmt.Errorf("write the picker: %w", err)
	}
	return path, nil
}

func newModelPickerCmd() *cobra.Command {
	var write, all bool
	cmd := &cobra.Command{
		Use:   "picker",
		Short: "The models to offer Claude Code's /model picker, from what the proxy can answer now",
		Long: "The rows for Claude Code's /model picker, built from what aimux can reach at this moment: the\n" +
			"engines the running proxy answers with and the models Codex lists. Claude's own models are left out,\n" +
			"since the picker lists them already. The context window is the smallest among the rows, so a session\n" +
			"that switches between them compacts before its engine refuses the conversation.\n\n" +
			"aimux claude writes this file and hands it to Claude Code; --write puts it there without starting one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			lineup, why, err := readLineup(cmd.Context(), home, os.Getenv, all)
			if err != nil {
				return err
			}
			var path string
			if write {
				if path, err = writeLineup(home, lineup); err != nil {
					return err
				}
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"lineup": lineup, "written_to": path, "why_empty": why})
			}
			writePicker(cmd.OutOrStdout(), lineup, path, why)
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Offer every model the proxy can answer, not only the default and the ones used lately")
	cmd.Flags().BoolVar(&write, "write", false, "Write the lineup to ~/.aimux/"+pickerFileName+" without starting a session")
	return cmd
}

// writePicker prints the lineup as a table, then what was left out and why.
func writePicker(out io.Writer, l controller.Lineup, path, why string) {
	if len(l.Options) == 0 {
		if why == "" {
			why = "the proxy answers with no engine of its own"
		}
		_, _ = fmt.Fprintln(out, "No model to offer: "+why+".")
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "MODEL\tSHOWN AS\tWHAT IT SAYS")
		for _, o := range l.Options {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", o.Model, o.Label, o.Description)
		}
		_ = tw.Flush()
		if l.Window > 0 {
			_, _ = fmt.Fprintf(out, "\nContext window told to a session: %d tokens, the largest of these (%s).\n", l.Window, l.WindowModel)
			for _, o := range l.Options {
				if w := l.Windows[o.Model]; w > 0 && w < l.Window {
					_, _ = fmt.Fprintf(out, "  %s compacts at its own %d.\n", o.Model, w)
				}
			}
		} else {
			_, _ = fmt.Fprintln(out, "\nNo context window is known for these, so none is set and Claude Code keeps its own.")
		}
	}
	for _, line := range l.LeftOut {
		_, _ = fmt.Fprintln(out, "left out: "+line)
	}
	if path != "" {
		_, _ = fmt.Fprintf(out, "Written to %s\n", path)
	}
}

func newClaudeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "claude [arguments for claude]",
		Short: "Start Claude Code in this terminal with the models aimux can answer in its /model picker",
		Long: "Runs claude in this terminal, as typing it would, with one thing added: the /model picker lists the\n" +
			"models the aimux proxy can answer now (aimux model picker), and the session is told the context window\n" +
			"that fits every one of them. Every argument is passed to claude untouched, so -c and --resume work as\n" +
			"they always do; a --settings of your own wins over aimux's.\n\n" +
			"The picker offers the default model and the ones used lately; set AIMUX_PICKER_ALL=1 for every model\n" +
			"the proxy can answer. A model with no row is still reachable with /model <name>, and still compacts at\n" +
			"its own limit.\n\n" +
			"Alias it to use it everywhere: alias claude='aimux claude'.",
		DisableFlagParsing: true, // every flag belongs to claude, not to aimux
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			path := ""
			// A lineup that cannot be built is said and never stops the session: the point is to start Claude.
			if lineup, _, err := readLineup(cmd.Context(), home, os.Getenv, os.Getenv(pickerAllVar) == "1"); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "aimux: the /model picker is Claude Code's own: %v\n", err)
			} else if path, err = writeLineup(home, lineup); err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "aimux: the /model picker is Claude Code's own: %v\n", err)
				path = ""
			}
			bin, err := execLookPath("claude")
			if err != nil {
				return fmt.Errorf("find claude: %w", err)
			}
			argv := append([]string{bin}, controller.ClaudeArgs(path, args)...)
			return execReplace(bin, argv, os.Environ())
		},
	}
}

// execLookPath and execReplace are the two steps of handing this terminal to claude; tests replace them.
var (
	execLookPath = exec.LookPath
	execReplace  = syscall.Exec
)
