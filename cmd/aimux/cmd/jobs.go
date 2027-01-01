package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/jobs"
)

// errJobsInterrupted ends a listing cut short by Ctrl+C, once the health command and what it started are stopped.
var errJobsInterrupted = errors.New("interrupted")

func newJobsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "See your recurring jobs: which failed, when each last ran, what it logged",
		Long: "List the launchd jobs in ~/Library/LaunchAgents, what needs a look first with the reason. A job's state\n" +
			"comes from its exit code. For scripts that exit 0 even when they fail, set jobs.launchd.health_command in\n" +
			"~/.aimux/config.yaml; jobs.launchd.label_prefixes narrows the list to your own jobs. Listing\n" +
			"changes nothing; run, pause and resume act on one job. Exits 0 whether or not a job failed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			cfg, home, err := jobsSetup()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			l, err := controller.ListJobs(ctx, cfg, home)
			if ctx.Err() != nil {
				return errJobsInterrupted
			}
			stop() // from here Ctrl+C ends aimux as ever
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), l)
			}
			out := cmd.OutOrStdout()
			return writeJobs(out, l, jobsStyle{now: time.Now(), width: termWidth(out), color: statusColor(out)})
		},
	}
	cmd.PersistentFlags().BoolVar(&jsonOutput, "json", false, "print JSON")
	cmd.AddCommand(newJobsLogsCmd(),
		newJobActionCmd(controller.JobRun, "Start a job now, without waiting for its time",
			"Starts the job and returns; aimux jobs logs shows how it goes. A job that runs now is left alone."),
		newJobActionCmd(controller.JobPause, "Keep a job from starting until you resume it",
			"The job stays off after a restart too. A job that runs now is not paused, because launchd would stop it."),
		newJobActionCmd(controller.JobResume, "Let a paused job start at its times again",
			"The job starts at its next time. One whose file sets RunAtLoad or KeepAlive starts at once."),
		newJobsApplyCmd(), newJobsExecCmd())
	return cmd
}

func newJobsApplyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "apply",
		Short: "Schedule the OpenShell jobs from your settings",
		Long: "Give the jobs in jobs.openshell in ~/.aimux/config.yaml to launchd, change the ones whose schedule changed\n" +
			"and take back the ones you removed. Your other launchd jobs are not touched.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			if runtime.GOOS != "darwin" {
				return errors.New("scheduling jobs needs launchd, which is macOS only")
			}
			cfg, home, err := jobsSetup()
			if err != nil {
				return err
			}
			aimux, err := os.Executable()
			if err != nil {
				return fmt.Errorf("find the aimux program: %w", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			did, err := controller.ApplyJobs(ctx, cfg, home, aimux, os.Getenv("PATH"))
			if jsonOutput { // also when it stopped halfway
				return errors.Join(err, writeJSON(cmd.OutOrStdout(), map[string][]string{"changes": append([]string{}, did...)}))
			}
			if len(did) == 0 && err == nil {
				did = []string{"Nothing to change."}
			}
			for i := range did {
				did[i] += "\n"
			}
			_, wrote := fmt.Fprint(cmd.OutOrStdout(), strings.Join(did, "")) // also when it stopped halfway
			return errors.Join(err, wrote)
		},
	}
}

// newJobsExecCmd is what launchd starts at a job's time.
func newJobsExecCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "exec <job>",
		Short:  "Run an OpenShell job to its end in this terminal",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			cfg, home, err := jobsSetup()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return controller.ExecJob(ctx, cfg, home, args[0], cmd.OutOrStdout())
		},
	}
}

func newJobsLogsCmd() *cobra.Command {
	var lines int
	cmd := &cobra.Command{
		Use:   "logs <job>",
		Short: "Print the end of a job's log",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if lines < 1 {
				return errors.New("--lines must be at least 1")
			}
			cmd.SilenceUsage = true
			cfg, home, err := jobsSetup()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log, err := controller.JobLog(ctx, cfg, home, args[0], lines)
			if ctx.Err() != nil {
				return errJobsInterrupted
			}
			stop() // from here Ctrl+C ends aimux as ever
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), log)
			}
			for _, line := range log.Lines {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&lines, "lines", "n", 100, "how many lines from the end")
	return cmd
}

func newJobActionCmd(act controller.JobAction, short, long string) *cobra.Command {
	return &cobra.Command{
		Use:   string(act) + " <job>",
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			cfg, home, err := jobsSetup()
			if err != nil {
				return err
			}
			said, err := controller.ActOnJob(cmd.Context(), cfg, home, args[0], act)
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"job": args[0], "action": string(act), "message": said})
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), said)
			return err
		},
	}
}

func jobsSetup() (config.JobsConfig, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return config.JobsConfig{}, "", fmt.Errorf("find the home directory: %w", err)
	}
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return config.JobsConfig{}, "", err
	}
	return cfg.Jobs, home, nil
}

// jobsStyle is how the list is drawn: when it is, and the terminal's columns (0 cuts nothing) and colours.
type jobsStyle struct {
	now   time.Time
	width int
	color bool
}

// minWhy is the narrowest a reason's column gets before the reason goes under its job instead.
const minWhy = 36

var jobWordStyles = map[string]string{"failed": styleRed, "overdue": styleRed, "waiting": styleYellow, "running": styleGreen, "ok": styleGreen}

func writeJobs(out io.Writer, l jobs.Listing, st jobsStyle) error {
	if len(l.Jobs) == 0 {
		_, err := fmt.Fprintln(out, controller.NoJobs)
		return err
	}
	var text strings.Builder
	total, tally := controller.JobTally(l)
	for i, part := range tally {
		_, word, _ := strings.Cut(part, " ")
		if style := jobWordStyles[word]; style != styleGreen { // colour is for what to look at
			tally[i] = paint(st.color, style, part)
		}
	}
	text.WriteString(paint(st.color, styleBold, total) + "  " + strings.Join(joinWrapped(tally, st.color, max(0, st.width-len(total)-2)), "\n") + "\n")
	if l.Warning != "" {
		for _, line := range wrapWords("! "+l.Warning, cmp.Or(st.width, math.MaxInt), 2) {
			text.WriteString(paint(st.color, styleYellow, line) + "\n")
		}
	}

	// Both tables share their first three columns, so the page reads as one.
	name, last, when := len("NEEDS A LOOK"), len("LAST RUN"), len("SCHEDULE")
	split := slices.IndexFunc(l.Jobs, func(j jobs.Job) bool { return !controller.JobNeedsALook(j) })
	if split < 0 {
		split = len(l.Jobs)
	}
	if split == 0 {
		name = len("JOB")
	}
	for _, j := range l.Jobs {
		name = max(name, runewidth.StringWidth(j.Name))
		last = max(last, runewidth.StringWidth(controller.JobLastRun(j, st.now)))
		when = max(when, runewidth.StringWidth(j.Schedule))
	}
	const state = len("running")
	if st.width > 0 { // the name gives way first, then the schedule
		name = min(name, max(12, st.width-last-when-state-6))
		when = min(when, max(8, st.width-name-last-state-6))
	}
	row := func(style, a, b, c, d string) {
		cells := runewidth.FillRight(cut(a, name), name) + "  " + runewidth.FillRight(b, last) + "  "
		if style == styleDim { // a header
			text.WriteString(strings.TrimRight(paint(st.color, style, cells+runewidth.FillRight(c, when)+"  "+d), " ") + "\n")
			return
		}
		text.WriteString(strings.TrimRight(cells+runewidth.FillRight(cut(c, when), when)+"  "+paint(st.color, style, d), " ") + "\n")
	}
	if problems := l.Jobs[:split]; len(problems) > 0 {
		text.WriteString("\n")
		room := st.width - name - last - when - 6
		under := st.width > 0 && room < minWhy
		if under {
			row(styleDim, "NEEDS A LOOK", "LAST RUN", "SCHEDULE", "")
		} else {
			row(styleDim, "NEEDS A LOOK", "LAST RUN", "SCHEDULE", "WHY")
		}
		for _, j := range problems {
			ago, why := controller.JobLastRun(j, st.now), cmp.Or(j.Problem, string(j.State))
			switch {
			case under:
				row("", j.Name, ago, cmp.Or(j.Schedule, "-"), "")
				text.WriteString("  " + paint(st.color, styleRed, cut(why, st.width-2)) + "\n")
			case st.width > 0:
				row(styleRed, j.Name, ago, cmp.Or(j.Schedule, "-"), cut(why, room))
			default:
				row(styleRed, j.Name, ago, cmp.Or(j.Schedule, "-"), why)
			}
		}
		if i := slices.IndexFunc(problems, func(j jobs.Job) bool { return j.LogPath != "" }); i >= 0 {
			hint, command := "Read a log:", "aimux jobs logs "+shellWord(problems[i].Name)
			if strings.HasPrefix(problems[i].Name, "-") { // not a flag
				command = "aimux jobs logs -- " + shellWord(problems[i].Name)
			}
			if st.width > 0 && len(hint)+1+runewidth.StringWidth(command) > st.width {
				hint += "\n " // a command is never cut: it is there to copy
			}
			text.WriteString(paint(st.color, styleDim, hint+" "+command) + "\n")
		}
	}
	if rest := l.Jobs[split:]; len(rest) > 0 {
		text.WriteString("\n")
		row(styleDim, "JOB", "LAST RUN", "SCHEDULE", "STATE")
		for _, j := range rest {
			word := controller.JobWord(j)
			row(jobWordStyles[word], j.Name, controller.JobLastRun(j, st.now), cmp.Or(j.Schedule, "-"), word)
		}
	}
	_, err := io.WriteString(out, text.String())
	return err
}
