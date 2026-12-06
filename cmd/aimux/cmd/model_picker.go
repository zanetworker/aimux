package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/harnessconfig"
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
	route := modelproxy.RouteOf(getenv, "")
	if !route.Through {
		return controller.Lineup{}, "this shell's sessions do not go through the model proxy (" + route.Mode + "), so Claude Code keeps its own picker", nil
	}
	// A pane can use a different listener than the installed service. Offer only its engines.
	report, err := readModels(ctx, home, getenv, func(ctx context.Context, _ int) modelproxy.Liveness {
		return proxyLiveness(ctx, route.Port)
	}, time.Now())
	if err != nil {
		return controller.Lineup{}, "", err
	}
	return controller.PickerLineup(report, all), "", nil
}

// pickerArgs is what a launch adds so its session offers the models aimux can answer: the lineup written to
// a file, named the way the harness reads one. Nothing is added for a harness that reads no such file, since
// the flag that carries it is one harness's, nor for a session that does not run on this machine, which
// cannot read a path written here. A lineup that cannot be built is said on warn and never stops the launch:
// the point is to start the session.
func pickerArgs(ctx context.Context, host harnessconfig.Host, home string, onThisMachine bool, warn io.Writer) []string {
	writer, reads := host.(harnessconfig.PickerWriter)
	if !reads || !onThisMachine {
		return nil
	}
	lineup, _, err := readLineup(ctx, home, os.Getenv, os.Getenv(pickerAllVar) == "1")
	if err == nil {
		var path string
		if path, err = writeLaunchLineup(home, lineup, time.Now()); err == nil {
			if path == "" {
				return nil
			}
			return writer.PickerArgs(path)
		}
	}
	_, _ = fmt.Fprintf(warn, "aimux: the /model picker is %s's own: %v\n", host.Name(), err)
	return nil
}

// inPickersDir says whether a path is a file in ~/.aimux/pickers, the folder aimux writes launch lineups to.
// A relative path is read against this process's folder, as the harness would.
func inPickersDir(home string) func(string) bool {
	dir := filepath.Join(home, ".aimux", "pickers") + string(filepath.Separator)
	return func(path string) bool {
		abs, err := filepath.Abs(path)
		return err == nil && strings.HasPrefix(abs, dir)
	}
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
	return path, writeWhole(path, append(data, '\n'))
}

// launchPickerAge is how long a launch's picker file is kept after it was last handed to a launch.
const launchPickerAge = 7 * 24 * time.Hour

// writeLaunchLineup is writeLineup for a launch: the file is named after its contents
// (~/.aimux/pickers/<hash>.json), so no later launch can replace what an earlier one handed its harness, and
// launches with the same lineup share a file. Files no launch was handed for a week are removed here; the one
// just handed over is touched, never removed.
func writeLaunchLineup(home string, l controller.Lineup, now time.Time) (string, error) {
	doc, ok := controller.PickerSettings(l)
	if !ok {
		return "", nil
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	sum := sha256.Sum256(data)
	dir := filepath.Join(home, ".aimux", "pickers")
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+".json")
	if _, err := os.Stat(path); err == nil { // #nosec G703 -- home, a fixed folder and a hex hash
		// Same contents already there: mark it used, so it is not cleared under a session that reads it.
		_ = os.Chtimes(path, now, now)
	} else if err := writeWhole(path, data); err != nil {
		return "", err
	} else {
		_ = os.Chtimes(path, now, now)
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			full := filepath.Join(dir, e.Name())
			if full == path || filepath.Ext(e.Name()) != ".json" {
				continue
			}
			// A file that cannot be read or removed stays; clearing is housekeeping, never a reason to fail.
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > launchPickerAge {
				_ = os.Remove(full)
			}
		}
	}
	return path, nil
}

// writeWhole writes data to path whole or not at all, 0600: two launches at once must never hand Claude Code
// half a file.
func writeWhole(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { // #nosec G703 -- a path aimux built under home
		return fmt.Errorf("make the aimux folder: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".model-picker-*.json")
	if err != nil {
		return fmt.Errorf("write the picker: %w", err)
	}
	defer func() { _ = os.Remove(temp.Name()) }() // #nosec G703 -- the temp file just created beside it
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write the picker: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write the picker: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("write the picker: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil { // #nosec G703 -- a path aimux built under home
		return fmt.Errorf("write the picker: %w", err)
	}
	return nil
}

func newModelPickerCmd() *cobra.Command {
	var write, all bool
	cmd := &cobra.Command{
		Use:   "picker",
		Short: "The models to offer Claude Code's /model picker, from what the proxy can answer now",
		Long: "The rows for Claude Code's /model picker, built from what aimux can reach at this moment: the\n" +
			"engines the running proxy answers with and the models Codex lists. Claude's own models are left out,\n" +
			"since the picker lists them already. Each model gets its own compaction budget; the session window is the largest.\n\n" +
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

// newHarnessCmds is one command per harness aimux can prepare a session for (`aimux claude`), each handing
// this terminal to that harness with every argument untouched but an earlier launch's picker file, adding only
// what aimux has to add. A harness
// that does not read its own command line is left out: aimux would have nothing to add that is safely its,
// and a wrapper that only passed the arguments on would be that harness's own command under another name.
func newHarnessCmds(defaultMode string) []*cobra.Command {
	var cmds []*cobra.Command
	for _, host := range harnessconfig.Hosts() {
		if _, reads := host.(harnessconfig.ArgsReader); !reads {
			continue
		}
		cmds = append(cmds, newHarnessCmd(host, defaultMode))
	}
	return cmds
}

func newHarnessCmd(host harnessconfig.Host, defaultMode string) *cobra.Command {
	name := host.Provider()
	return &cobra.Command{
		Use:   name + " [arguments for " + name + "]",
		Short: "Start " + name + " in this terminal, with aimux's /model picker and the session recorded",
		Long: "Runs " + name + " in this terminal, as typing it would, with what aimux adds: the /model picker lists\n" +
			"the models the aimux proxy can answer (aimux model picker), the session is told the context window that\n" +
			"fits them, your default permission mode is applied when you name none, and the session is recorded as\n" +
			"started by aimux. Carrying on a session (-c, --resume) adds none of that: the session already exists.\n\n" +
			"Every argument is passed to " + name + " untouched, so a flag of your own always wins, except a picker file\n" +
			"of an earlier launch (a --settings in ~/.aimux/pickers/, left on a command line a restart reuses), which\n" +
			"is taken off so the lineup is this launch's.\n\n" +
			"Profiles are aimux spawn's: aimux spawn --profile <name> starts a session from one, on this machine or\n" +
			"in a sandbox of its own, as the profile says.\n\n" +
			"Alias it to use it everywhere: alias " + name + "='aimux " + name + "'.",
		DisableFlagParsing: true, // every flag belongs to the harness, not to aimux
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("find the home directory: %w", err)
			}
			// A restart that reuses an earlier command line still carries that launch's picker file; as the later
			// --settings it would win over the one just written, and with none written it would still offer the
			// earlier launch's models. aimux owns the folder, so any file in it is a stale copy of its own and
			// goes; the caller's other settings stay. Taken off first, so what aimux adds is decided on the
			// command line the harness will get.
			if writer, ok := host.(harnessconfig.PickerWriter); ok {
				args = writer.WithoutPickerArgs(args, inPickersDir(home))
			}
			// What aimux adds. A mode the harness lacks is the one thing here worth stopping for.
			run, err := controller.WrapHarnessRun(host, args, defaultMode, uuid.NewString)
			if err != nil {
				return err
			}
			picker := pickerArgs(cmd.Context(), host, home, true, cmd.ErrOrStderr())
			bin, err := execLookPath(name)
			if err != nil {
				return fmt.Errorf("find %s: %w", name, err)
			}
			// Recorded before the handover, since after it this process is the harness.
			if run.Launch.Session != "" {
				if err := controller.RecordLaunch(filepath.Join(home, ".aimux", "ledger"), run.Launch, time.Now()); err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "aimux: not recorded in the ledger: %v\n", err)
				}
			}
			// The caller's own arguments come last, so a file or a flag of theirs is the later one and wins.
			argv := append([]string{bin}, append(picker, append(run.Args, args...)...)...)
			env := os.Environ()
			// The generated settings replace aimux's shell-wide window for this child only.
			// Leave an owner's explicit environment and launches with no picker alone.
			if marker := os.Getenv(modelproxy.ContextWindowMarker); len(picker) > 0 && marker != "" && marker == os.Getenv(modelproxy.ContextWindowVar) {
				env = slices.DeleteFunc(env, func(entry string) bool {
					key, _, _ := strings.Cut(entry, "=")
					return key == modelproxy.ContextWindowVar || key == modelproxy.ContextWindowMarker
				})
			}
			return execReplace(bin, argv, env)
		},
	}
}

// execLookPath and execReplace are the two steps of handing this terminal to claude; tests replace them.
var (
	execLookPath = exec.LookPath
	execReplace  = syscall.Exec
)
