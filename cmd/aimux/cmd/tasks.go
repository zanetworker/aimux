package cmd

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/frontend/taskscreen"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/keyring"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/parts"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/runner"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// tasksEnv is what the tasks commands reach outside themselves; tests replace the programs and the proxy.
type tasksEnv struct {
	Home   string
	Cwd    string
	Gh     string // the GitHub CLI
	Claude string // the harness task sessions run in
	// PassEnv names extra variables task sessions get (runner.Runner.PassEnv).
	PassEnv []string
	// Origin is the address git fetches the clone's origin from, after its own rewrites (insteadOf): the
	// repository task worktrees are made from.
	Origin func(ctx context.Context, clone string) (string, error)
	// ProxyEnv returns how a session on model goes through the model proxy, after the proxy has proved it holds
	// the key and answers model's engine as proxy describes it.
	ProxyEnv func(ctx context.Context, proxy parts.PartSettings, model string) (proxySession, error)
}

// proxySession is what a task session needs to go through the model proxy: Env (the address with the key in
// it; names with no = to remove) and Hidden, the values never to show in what the session reports.
type proxySession struct {
	Env    []string
	Hidden []string
	// LedgerOff is a proxy that answers but records no calls: a session through it is not metered.
	LedgerOff bool
	// LedgerFailed is how many ledger writes the proxy failed since it started: a lost call leaves no trace in the file.
	LedgerFailed uint64
	// StartedAt is when the proxy started: a restart resets LedgerFailed, so a new start time is a change too.
	StartedAt time.Time
}

func defaultTasksEnv() tasksEnv {
	home, _ := os.UserHomeDir() // "" when it cannot be told: every command refuses then
	cwd, _ := os.Getwd()
	return tasksEnv{Home: home, Cwd: cwd, Gh: "gh", Claude: "claude", Origin: fetchOrigin,
		ProxyEnv: proxySessionEnv(func() int { return installedProxyPort(home) }, keyring.Stored(modelproxy.KeyService).Lookup)}
}

// installedProxyPort is the port the model proxy's launchd job under home listens on, the stable port without one.
func installedProxyPort(home string) int {
	return parts.InstalledProxyPort(filepath.Join(home, "Library", "LaunchAgents", parts.MustService("model-proxy").Label+".plist"), modelproxy.StablePort)
}

// fetchOrigin is the address git fetches origin from in clone, rewrites applied.
func fetchOrigin(ctx context.Context, clone string) (string, error) {
	return controller.GitOrigin(ctx, clone)
}

// errNoHome is a home folder that is not an absolute path: the task list and the settings are kept there.
var errNoHome = errors.New("the home folder is not an absolute path, and the task list is kept there; set HOME")

// homeOK reports whether env names a home folder tasks can be kept in.
func homeOK(env tasksEnv) bool { return filepath.IsAbs(env.Home) }

// modelAliasVars are Claude Code's variables that turn a model alias (opus, a subagent's model) into another
// model: a task session runs without them, so nothing reaches an engine the proxy check did not look at.
var modelAliasVars = []string{"ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"}

func newTasksCmd() *cobra.Command { return newTasksCmdWith(defaultTasksEnv()) }

func newTasksCmdWith(env tasksEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tasks",
		Short: "Hand issues to agents: add them as tasks, run them, see where each stands",
		Long:  tasksHelp,
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return tasksList(c.Context(), env, jsonOutput, c.OutOrStdout())
		},
	}
	// The shared flag: with --json an error is written as JSON too (Execute reads it).
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the tasks as JSON")
	cmd.AddCommand(newTasksCreateCmd(env), newTasksStartCmd(env), newTasksGetCmd(env), newTasksRetryCmd(env), newTasksDropCmd(env), newTasksReviseCmd(env), newTasksAcceptCmd(env))
	return cmd
}

func openTaskStore(env tasksEnv) (*store.Store, error) {
	if !homeOK(env) {
		return nil, errNoHome
	}
	dir, _ := controller.TaskPaths(env.Home, env.Cwd)
	return store.Open(dir)
}

// cloneAndRepo is the repository dir is in: controller.TaskPlaceOf, with env's way of reading the origin.
func cloneAndRepo(ctx context.Context, env tasksEnv, dir string) (clone, repo string, err error) {
	p, err := controller.TaskPlaceOf(ctx, dir, env.Origin)
	return p.Clone, p.Repo, err
}

// taskListJSON is the task list as aimux tasks --json prints it.
func taskListJSON(board controller.TaskBoard) []map[string]any {
	rows := make([]map[string]any, 0, len(board.Tasks))
	for _, t := range board.Tasks {
		rows = append(rows, map[string]any{"id": t.ID, "repo": t.Repo, "issue": t.Issue, "title": t.Prompt,
			"kind": t.Kind, "priority": t.Priority, "status": board.Words[t.ID]})
	}
	return rows
}

// TaskListReader reads what aimux tasks --json prints, for the dashboard: the tasks kept under home, checked
// against the clone cwd is in ("" or no clone: listed, nothing checked).
func TaskListReader(home, cwd string) func(context.Context) (any, error) {
	env := defaultTasksEnv()
	env.Home, env.Cwd = home, cwd
	return taskListReader(env)
}

func taskListReader(env tasksEnv) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		if !homeOK(env) {
			return nil, errNoHome
		}
		place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
		board, err := controller.ReadTaskBoard(ctx, env.Home, place)
		if err != nil {
			return nil, err
		}
		return taskListJSON(board), nil
	}
}

// TaskScreenReader reads what aimux tasks get <id> --json prints, for the dashboard; store.ErrNotFound for an
// unknown task. Reading never creates the task store.
func TaskScreenReader(home, cwd string) func(context.Context, string) (any, error) {
	env := defaultTasksEnv()
	env.Home, env.Cwd = home, cwd
	return taskScreenReader(env)
}

func taskScreenReader(env tasksEnv) func(context.Context, string) (any, error) {
	return func(ctx context.Context, id string) (any, error) {
		place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
		v, err := controller.ReadTaskScreenAt(ctx, env.Home, place, id, true) // ErrNotFound with no store at all
		if err != nil {
			return nil, err
		}
		st, err := openTaskStore(env) // there is one: the task was just read from it
		if err != nil {
			return nil, err
		}
		defer func() { _ = st.Close() }()
		reviews, err := st.Reviews(ctx, id)
		if err != nil {
			return nil, err
		}
		return taskScreenJSON(v, reviews), nil
	}
}

// TaskDiffReader reads a task's change with its findings for the dashboard (controller.ReadTaskDiff), or with a
// file that file's patch with its findings placed; the change is read in the clone cwd is in.
func TaskDiffReader(home, cwd string) func(ctx context.Context, id, file string, round bool) (any, error) {
	env := defaultTasksEnv()
	env.Home, env.Cwd = home, cwd
	return taskDiffReader(env)
}

func taskDiffReader(env tasksEnv) func(ctx context.Context, id, file string, round bool) (any, error) {
	return func(ctx context.Context, id, file string, round bool) (any, error) {
		place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
		read := controller.ReadTaskDiff
		if round {
			read = controller.ReadTaskRoundDiff
		}
		d, err := read(ctx, env.Home, place, id)
		if err != nil || file == "" {
			return d, err
		}
		return controller.ReadTaskFilePatch(ctx, place, d, file)
	}
}

// TaskActionReader does what aimux tasks retry (kind "retry", abandoned as --abandoned) and drop (kind "drop") do,
// for the dashboard, in the clone cwd is in.
func TaskActionReader(home, cwd string) func(ctx context.Context, id, kind string, abandoned bool) (any, error) {
	env := defaultTasksEnv()
	env.Home, env.Cwd = home, cwd
	return taskActionReader(env)
}

func taskActionReader(env tasksEnv) func(ctx context.Context, id, kind string, abandoned bool) (any, error) {
	return func(ctx context.Context, id, kind string, abandoned bool) (any, error) {
		place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
		switch kind {
		case "retry":
			return controller.RetryTask(ctx, env.Home, place, id, abandoned)
		case "drop":
			return controller.DropTask(ctx, env.Home, place, id)
		}
		return nil, fmt.Errorf("no action %q on a task: retry or drop", kind)
	}
}

func tasksList(ctx context.Context, env tasksEnv, asJSON bool, out io.Writer) error {
	if !homeOK(env) {
		return errNoHome
	}
	place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin) // outside a clone: listed, nothing checked
	board, err := controller.ReadTaskBoard(ctx, env.Home, place)
	if err != nil {
		return err
	}
	all, words := board.Tasks, board.Words
	if asJSON {
		return json.NewEncoder(out).Encode(taskListJSON(board))
	}
	if len(all) == 0 {
		_, err := fmt.Fprintln(out, "No tasks yet. Add one of this repository's issues with: aimux tasks create <issue>")
		return err
	}
	return taskscreen.WriteList(out, all, words, termWidth(out), statusColor(out))
}

func newTasksCreateCmd(env tasksEnv) *cobra.Command {
	var kind, priority string
	cmd := &cobra.Command{
		Use:   "create <issue>",
		Short: "Make one of this repository's open issues a task",
		Long: "Reads the issue with gh. Its kind comes from one label (bug, ux, chore, security) and its priority from\n" +
			"p0 to p3 (p2 when there is none); --kind and --priority win over the labels. A feature is refused: it\n" +
			"starts with a design session, unless --kind says otherwise. The issue's text goes with the task, since\n" +
			"the agent cannot read GitHub.",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			number, err := strconv.Atoi(strings.TrimPrefix(args[0], "#"))
			if err != nil || number < 1 {
				return fmt.Errorf("an issue is named by its number, such as 353")
			}
			return tasksAdd(c.Context(), env, number, task.Kind(kind), task.Priority(strings.ToLower(priority)), c.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "bug, ux, chore or security, whatever the labels say")
	cmd.Flags().StringVar(&priority, "priority", "", "p0 to p3, whatever the labels say")
	return cmd
}

func tasksAdd(ctx context.Context, env tasksEnv, number int, kind task.Kind, priority task.Priority, out io.Writer) error {
	if kind != "" && !kind.Valid() {
		return fmt.Errorf("--kind is bug, ux, chore or security")
	}
	if priority != "" && !priority.Valid() {
		return fmt.Errorf("--priority is p0, p1, p2 or p3")
	}
	if !homeOK(env) {
		return errNoHome
	}
	_, repo, err := cloneAndRepo(ctx, env, env.Cwd)
	if err != nil {
		return err
	}
	// The host is named: with GH_HOST set, an owner/name alone would be read on that host.
	raw, err := run(ctx, env.Cwd, env.Gh, "issue", "view", strconv.Itoa(number), "--repo", "github.com/"+repo, "--json", "number,title,body,state,labels")
	if err != nil {
		return fmt.Errorf("read %s#%d: %w", repo, number, err)
	}
	var is struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		State  string `json:"state"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal([]byte(raw), &is); err != nil {
		return fmt.Errorf("read %s#%d: gh answered something other than the issue: %w", repo, number, err)
	}
	issue := controller.Issue{Repo: repo, Number: is.Number, Title: is.Title, Body: is.Body, State: is.State}
	for _, l := range is.Labels {
		issue.Labels = append(issue.Labels, l.Name)
	}
	nt, notes, err := controller.TaskFromIssue(issue, kind, priority)
	if err != nil {
		return err
	}
	st, err := openTaskStore(env)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	t, err := st.Add(ctx, nt)
	if errors.Is(err, store.ErrAlreadyListed) {
		return fmt.Errorf("%s#%d is a task already; see: aimux tasks", repo, number)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Added %s: %s#%d %s (%s, %s)\n", t.ID, repo, number, t.Prompt, t.Kind, t.Priority)
	for _, n := range notes {
		_, _ = fmt.Fprintf(out, "  %s\n", n)
	}
	return err
}

func newTasksStartCmd(env tasksEnv) *cobra.Command {
	var timeout time.Duration
	var all bool
	var maxUSD float64
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Run the most urgent waiting task of this repository once (or, with --all, until none waits or a spending threshold)",
		Long:  tasksStartHelp,
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if c.Flags().Changed("max-usd") && !all {
				return errors.New("--max-usd caps a run of every waiting task: use it with --all")
			}
			if all && (maxUSD <= 0 || math.IsNaN(maxUSD) || math.IsInf(maxUSD, 0)) {
				return errors.New("--max-usd must be above zero and finite: a run of every waiting task needs a spending cap")
			}
			return tasksStart(c.Context(), env, timeout, jsonOutput, c.OutOrStdout(), all, maxUSD)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "keep running steps, one at a time, until no task of this repository waits")
	cmd.Flags().Float64Var(&maxUSD, "max-usd", 20, "with --all: start no step that could take the run past this many US dollars (a running session is not stopped at it; --timeout bounds each)")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print how it ended as JSON")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "how long the session may run")
	return cmd
}

func tasksStart(ctx context.Context, env tasksEnv, timeout time.Duration, asJSON bool, out io.Writer, all bool, maxUSD float64) error {
	if !homeOK(env) {
		return errNoHome
	}
	// Progress is written while a task is claimed: a reader that went away (aimux tasks start | head) must make
	// those writes fail, not kill the runner before it ends the attempt. Asking for SIGPIPE does that.
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	defer signal.Stop(broken)
	// Ctrl+C or a stop ends the session and its children and frees the task, rather than leaving them running.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	config := filepath.Join(env.Home, ".aimux", "config.yaml")
	settings, err := parts.Load(config)
	if err != nil {
		return err
	}
	if problems := settings.Validate(); len(problems) > 0 {
		return fmt.Errorf("%s has a problem to fix first: line %d, %s: %s", config, problems[0].Line, problems[0].Path, problems[0].Message)
	}
	proxy := settings.Parts["inference-proxy"]
	if proxy.Enabled != nil && !*proxy.Enabled {
		return fmt.Errorf("the inference proxy is turned off in %s, and task sessions run through it; turn it on with: aimux enable inference-proxy", config)
	}
	model, ok := roleModel(proxy, parts.RoleImplement)
	if !ok {
		return fmt.Errorf("no model is set for task fixes yet. Name one and give it the implement role, for example:\n" +
			"  aimux engine enable anthropic\n  aimux engine model update opus claude-opus-5-6\n  aimux engine role update implement opus")
	}
	if err := checkTaskEngine(proxy, parts.RoleImplement, model); err != nil {
		return err
	}
	reviewModel, reviewing := roleModel(proxy, parts.RoleReview)
	if reviewing {
		if err := checkTaskEngine(proxy, parts.RoleReview, reviewModel); err != nil {
			return err
		}
		// A review is a second opinion: from another company's model than the fix it reviews.
		if controller.Vendor(proxy, reviewModel) == controller.Vendor(proxy, model) {
			return fmt.Errorf("the review role (%s) must be another vendor's model than the implement role (%s), so a review is a second opinion", reviewModel, model)
		}
	}
	clone, repo, err := cloneAndRepo(ctx, env, env.Cwd)
	if err != nil {
		return err
	}
	// proxied checks the model proxy proves it holds the key and has the engines, and gives the sessions' settings.
	// It runs before every step: a run of every waiting task can last hours, and the proxy may restart meanwhile.
	// For such a run the proxy must also be metering: its ledger on, and no write lost since the check before the
	// last step (a lost write leaves no trace in the file; a restart resets the count, which counts as a change).
	failedBefore, startedBefore, checked := uint64(0), time.Time{}, false
	metered := func(answers ...proxySession) error {
		if !all {
			return nil
		}
		for _, a := range answers {
			if a.LedgerOff {
				return errors.New("the model proxy's ledger is off, so a run of every waiting task could not count its spend or keep its cap; see: aimux model proxy doctor")
			}
			if checked && !a.StartedAt.Equal(startedBefore) {
				return errors.New("the model proxy restarted during the last step, so a ledger write it lost before then would not show and the cap could not be kept; see: aimux model proxy doctor")
			}
			if checked && a.LedgerFailed != failedBefore {
				return errors.New("the model proxy lost ledger writes during the last step, so what it spent may be short and the cap could not be kept; see: aimux model proxy doctor")
			}
			failedBefore, startedBefore, checked = a.LedgerFailed, a.StartedAt, true
		}
		return nil
	}
	proxied := func(ctx context.Context) (sessionEnv, reviewEnv, hidden []string, err error) {
		session, err := env.ProxyEnv(ctx, proxy, model)
		if err != nil {
			return nil, nil, nil, err
		}
		answers := []proxySession{session}
		sessionEnv = append(slices.Clone(session.Env), modelAliasVars...) // names alone: removed
		hidden = session.Hidden
		if reviewing {
			review, err := env.ProxyEnv(ctx, proxy, reviewModel)
			if err != nil {
				return nil, nil, nil, err
			}
			answers = append(answers, review)
			reviewEnv = append(slices.Clone(review.Env), modelAliasVars...)
			hidden = append(hidden, review.Hidden...)
		}
		if err := metered(answers...); err != nil {
			return nil, nil, nil, err
		}
		return sessionEnv, reviewEnv, hidden, nil
	}
	sessionEnv, reviewEnv, hidden, err := proxied(ctx)
	if err != nil {
		return err
	}
	host, _ := harnessconfig.HostFor("claude-code")
	st, err := openTaskStore(env)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	_, root := controller.TaskPaths(env.Home, clone)
	r := &runner.Runner{Store: st, Repo: repo, Worktrees: &worktree.Manager{Root: root, Clone: clone}, Host: host,
		Binary: env.Claude, Timeout: timeout, PassEnv: env.PassEnv, Model: model, Env: sessionEnv, Hidden: hidden, ReviewModel: reviewModel, ReviewEnv: reviewEnv,
		Vendor: func(m string) string { return controller.Vendor(proxy, m) }}
	// step runs the next step and says how it ended; noTask is true when nothing waited.
	stepped := false
	step := func(ctx context.Context) (res runner.Result, noTask, started bool, err error) {
		if stepped {
			if r.Env, r.ReviewEnv, r.Hidden, err = proxied(ctx); err != nil {
				return res, false, false, err
			}
		}
		stepped = true
		// Say what runs before it runs, then that it still does, every minute: a session takes minutes and is silent.
		// OnStart comes just before the session starts, after the checks that end a step without one: from then on
		// the step spent, however it ends.
		done := make(chan struct{})
		var beating sync.WaitGroup
		r.OnStart = func(res runner.Result) {
			started = true
			if asJSON {
				return
			}
			writeStarting(out, res, timeout, env.Home)
			beating.Add(1)
			go func() {
				defer beating.Done()
				heartbeat(out, done, time.Now())
			}()
		}
		res, err = r.RunNext(ctx)
		close(done)
		beating.Wait() // nothing else writes until it has stopped
		if errors.Is(err, runner.ErrNoTask) {
			if asJSON {
				return res, true, false, json.NewEncoder(out).Encode(map[string]any{"reason": "no_task", "repo": repo})
			}
			_, err := fmt.Fprintf(out, "No task is waiting for %s. Add one with: aimux tasks create <issue>\n", repo)
			return res, true, false, err
		}
		return res, false, started, writeStep(ctx, env, st, out, asJSON, repo, res, err)
	}
	if !all {
		_, _, _, err := step(ctx)
		return err
	}
	ledgerDir := filepath.Join(env.Home, ".aimux", "ledger")
	run, err := controller.RunTaskLoop(ctx, controller.TaskLoop{
		MaxUSD: maxUSD,
		Spent:  func(session string) (controller.Price, bool) { return controller.SessionPrice(ledgerDir, session) },
		Step: func(ctx context.Context) (controller.TaskLoopStep, error) {
			res, noTask, started, err := step(ctx)
			return controller.TaskLoopStep{NoTask: noTask, Session: res.Attempt.Session, Ran: started}, err
		},
	})
	return errors.Join(writeRun(out, asJSON, run, maxUSD), err)
}

// writeRun says how a run of every waiting task ended: its steps, what they spent against the cap, and why it
// stopped.
func writeRun(out io.Writer, asJSON bool, run controller.TaskLoopResult, maxUSD float64) error {
	if asJSON {
		return json.NewEncoder(out).Encode(map[string]any{"steps": run.Steps, "spent_usd": run.SpentUSD, "max_usd": maxUSD, "stop": run.Stop})
	}
	why := map[string]string{
		controller.LoopDone:         "no task waits",
		controller.LoopCap:          fmt.Sprintf("the next step could take the run past its cap of $%.2f (the most one step cost: $%.2f); raise it with --max-usd", maxUSD, run.MaxStep),
		controller.LoopSpendUnknown: "what the last step spent could not be counted from the ledger, so the cap could not be kept; see: aimux cost",
		controller.LoopFailed:       "it stopped on the error above",
		controller.LoopInterrupted:  "it was interrupted",
	}[run.Stop]
	steps := "steps"
	if run.Steps == 1 {
		steps = "step"
	}
	_, err := fmt.Fprintf(out, "Stopped after %d %s, $%.2f of $%.2f spent: %s.\n", run.Steps, steps, run.SpentUSD, maxUSD, why)
	return err
}

// writeStep says how one step ended (the result of runner.RunNext, err its error), and returns the error the
// command returns for it.
func writeStep(ctx context.Context, env tasksEnv, st *store.Store, out io.Writer, asJSON bool, repo string, res runner.Result, err error) error {
	// A crashed or timed-out session is a failure for whoever runs the command, though the task is safe and waits
	// to be tried again: the exit code says so, after the result is shown.
	err = errors.Join(err, failedEnding(res.Reason, err))
	if asJSON {
		return errors.Join(json.NewEncoder(out).Encode(map[string]any{"task": res.Task.ID, "issue": res.Task.Issue, "title": res.Task.Prompt,
			"model": res.Attempt.Model, "session": res.Attempt.Session, "reason": res.Reason, "commit": res.Commit, "worktree": res.Worktree.Path, "branch": res.Worktree.Branch,
			"detail": res.Detail, "review": reviewJSON(res.Review)}), err)
	}
	step := "fix"
	if res.Attempt.Step == store.StepReview {
		step = "review"
	}
	_, _ = fmt.Fprintf(out, "Task %s: %s#%d %s, %s on %s\n", res.Task.ID, repo, res.Task.Issue, res.Task.Prompt, step, res.Attempt.Model)
	defer func() {
		if res.Attempt.Session != "" {
			_, _ = fmt.Fprintf(out, "  What it spent: aimux cost --session %s\n", res.Attempt.Session)
		}
	}()
	switch res.Reason {
	case store.EndReviewed:
		_ = taskscreen.WriteRound(out, *res.Review, termWidth(out), statusColor(out)) // the lines after it report the same failure
		switch res.Review.Verdict {
		case store.VerdictApprove:
			_, _ = fmt.Fprintf(out, "Ready to merge: read it with git -C %s log -p origin/main..HEAD\n", res.Worktree.Path)
		default:
			if statusOf(ctx, st, res.Task.ID) == task.StatusBlocked {
				why := "the review loop stopped with findings still open."
				if v, err := readTaskScreen(ctx, env, st, res.Task.ID, false); err == nil {
					why = v.Why
				}
				_, _ = fmt.Fprintf(out, "Needs you. %s\nSee it all: aimux tasks get %s\n", why, res.Task.ID)
			} else {
				_, _ = fmt.Fprintln(out, "Back to a fix: the next aimux tasks start answers these findings")
			}
		}
	case store.EndBranchReady:
		_, _ = fmt.Fprintf(out, "Ready for review: commit %s on %s\n  Read it: git -C %s log -p origin/main..HEAD\n", short(res.Commit), res.Worktree.Branch, res.Worktree.Path)
	case "":
	default:
		_, _ = fmt.Fprintf(out, "Ended: %s. %s\n", strings.ReplaceAll(string(res.Reason), "_", " "), res.Detail)
		if res.Worktree.Path != "" {
			_, _ = fmt.Fprintf(out, "  Worktree: %s\n", res.Worktree.Path)
		}
	}
	return err
}

// failedEnding is the error a crashed or timed-out session makes the command return, nil for any other ending.
// It says the task waits to be tried again only when recorded is nil: when ending the attempt failed, the task
// may still be claimed.
func failedEnding(reason store.EndReason, recorded error) error {
	if reason != store.EndCrashed && reason != store.EndDeadline {
		return nil
	}
	ended := fmt.Errorf("the task's session ended %s", strings.ReplaceAll(string(reason), "_", " "))
	if recorded != nil {
		return ended
	}
	return fmt.Errorf("%w; it waits to be tried again", ended)
}

func short(commit string) string { return commit[:min(len(commit), 12)] }

// run runs a program in dir and returns its trimmed output, or its error output in the error.
func run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- gh and git with fixed arguments
	cmd.Dir = dir
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(b)), nil
}

// proxySessionEnv sends task sessions through the model proxy this machine runs, as aimux model proxy env does:
// the proxy first proves it holds the key, then the session gets the address with the key in it, and loses
// whatever would send it elsewhere (another key, another provider's switch).
func proxySessionEnv(port func() int, key func(context.Context) (string, error)) func(context.Context, parts.PartSettings, string) (proxySession, error) {
	return func(ctx context.Context, proxy parts.PartSettings, model string) (proxySession, error) {
		p := port()
		proxyKey, err := key(ctx)
		if err != nil {
			return proxySession{}, fmt.Errorf("task sessions run through the model proxy, and its key cannot be read: %w; start it once with: aimux model proxy serve", err)
		}
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		nonce := rand.Text()
		live, err := challengeModelLiveness(probe, fmt.Sprintf("127.0.0.1:%d", p), nonce)
		if err != nil {
			return proxySession{}, fmt.Errorf("task sessions run through the model proxy, and nothing answers on port %d; see: aimux model proxy status --port %d", p, p)
		}
		if err := taskProxyCheck(live, proxy, model, proxyKey, nonce, p); err != nil {
			return proxySession{}, err
		}
		env := []string{"ANTHROPIC_BASE_URL=" + modelproxy.SessionBaseURL(p, proxyKey), "ANTHROPIC_AUTH_TOKEN"}
		if parts.ModelEngine(model) != parts.EngineAnthropic {
			// As aimux model proxy env --codex: on an engine other than Anthropic's, the key is the session's own
			// credential, for a machine with no Claude login.
			env = append(env, "ANTHROPIC_API_KEY="+proxyKey)
		} else {
			env = append(env, "ANTHROPIC_API_KEY")
		}
		// Keys for providers the session does not use: the harness would hold them for nothing.
		// And custom headers, which could carry another gateway's credential through the proxy.
		env = append(env, "ANTHROPIC_FOUNDRY_API_KEY", "ANTHROPIC_AWS_API_KEY", "ANTHROPIC_CUSTOM_HEADERS")
		return proxySession{Env: append(env, modelproxy.OtherProviderVars...), Hidden: []string{proxyKey}, LedgerOff: live.LedgerOff, LedgerFailed: live.LedgerFailed, StartedAt: live.StartedAt}, nil
	}
}

// taskProxyCheck says whether a session on model may be sent to the proxy whose answer to the challenge nonce on
// port was live: it must prove it holds key, and answer model's engine as the same kind and target proxy (the
// settings) describes, so the task's code and issue go to the upstream the owner configured and no other.
func taskProxyCheck(live modelproxy.Liveness, proxy parts.PartSettings, model, key, nonce string, port int) error {
	engine := parts.ModelEngine(model)
	check := modelproxy.CheckProxyIdentity
	if engine == parts.EngineAnthropic {
		check = modelproxy.CheckSessionProxy // only an Anthropic model needs the Anthropic engine
	}
	if err := check(live, key, nonce, port); err != nil {
		return fmt.Errorf("the listener on port %d cannot take task sessions: %w; see: aimux model proxy status --port %d", port, err, port)
	}
	if !slices.Contains(sameKindEngines(live, engineWant(proxy)), engine) {
		return fmt.Errorf("the model proxy on port %d does not answer the %s engine as ~/.aimux/config.yaml describes it, so %s cannot be used; make it match with: aimux setup --apply", port, engine, model)
	}
	return nil
}

// roleModel is the model role names in the proxy's settings, codex:default resolved to the proxy's default.
func roleModel(proxy parts.PartSettings, role string) (string, bool) {
	model, ok := proxy.RoleModel(role)
	if model == parts.CodexDefault {
		model = "codex:" + modelproxy.DefaultCodexModel
	}
	return model, ok
}

// checkTaskEngine refuses a model on a named Messages engine: its upstream is not something the running proxy
// reports, so it cannot be checked to be the one the settings name before a task's code is sent there.
func checkTaskEngine(proxy parts.PartSettings, role, model string) error {
	if engine := parts.ModelEngine(model); engine != parts.EngineAnthropic && proxy.Engine(engine).Type == parts.TypeMessages {
		return fmt.Errorf("tasks run on the anthropic, codex or vertex engines, whose destination aimux can check; %s is a messages engine. Give the %s role a model on another engine", engine, role)
	}
	return nil
}

func reviewJSON(r *store.Review) any {
	if r == nil {
		return nil
	}
	return map[string]any{"round": r.Round, "model": r.Model, "verdict": r.Verdict, "commit": r.Head, "findings": r.Findings, "stop": r.Stop}
}

func newTasksGetCmd(env tasksEnv) *cobra.Command {
	var allRounds bool
	cmd := &cobra.Command{
		Use:   "get <task>",
		Short: "Show a task: why it is where it is, its change, its rounds, and what you can do",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			return tasksGet(c.Context(), env, args[0], jsonOutput, allRounds, c.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the task screen as JSON")
	cmd.Flags().BoolVar(&allRounds, "rounds", false, "show every round's findings, not only the last round's")
	return cmd
}

func tasksGet(ctx context.Context, env tasksEnv, id string, asJSON, allRounds bool, out io.Writer) error {
	st, err := openTaskStore(env)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	v, err := readTaskScreen(ctx, env, st, id, true)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no task %s; see: aimux tasks", id)
	}
	if err != nil {
		return err
	}
	reviews, err := st.Reviews(ctx, id)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(taskScreenJSON(v, reviews))
	}
	return taskscreen.WriteDetail(out, v, taskscreen.Options{Width: termWidth(out), Color: statusColor(out), AllRounds: allRounds, Reviews: reviews,
		HomeDir: env.Home})
}

// readTaskScreen reads a task's screen with its branch from this clone when the clone is the task's repository's,
// and without it otherwise: another repository's branch of that name is not the task's.
func readTaskScreen(ctx context.Context, env tasksEnv, st *store.Store, id string, withCost bool) (controller.TaskDetail, error) {
	place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
	return controller.ReadTaskScreen(ctx, st, env.Home, place, id, withCost)
}

// taskScreenJSON is the task screen as aimux tasks get --json prints it: the same facts as the text, every
// review in full.
func taskScreenJSON(v controller.TaskDetail, reviews []store.Review) map[string]any {
	t := v.Task
	rs := []any{}
	for k := range reviews {
		rs = append(rs, reviewJSON(&reviews[k]))
	}
	rounds := []any{}
	for _, r := range v.Rounds {
		round := map[string]any{"round": r.N, "fix": stepJSON(r.Fix), "verdict": r.Verdict,
			"counts": map[string]int{"P0": r.Counts[0], "P1": r.Counts[1], "P2": r.Counts[2], "P3": r.Counts[3]}}
		if r.Review != nil {
			round["review"] = stepJSON(*r.Review)
		}
		rounds = append(rounds, round)
	}
	commands := func(list []controller.TaskCommand) []any {
		out := []any{}
		for _, c := range list {
			out = append(out, map[string]string{"label": c.Label, "command": c.Command})
		}
		return out
	}
	branch := map[string]any{"name": v.Branch.Name, "exists": v.Branch.Exists, "tip": v.Branch.Tip, "reviewed": v.Reviewed,
		"moved": v.Moved, "worktree": v.Branch.Worktree, "commits": v.Branch.Stat.Commits, "files": v.Branch.Stat.Files,
		"insertions": v.Branch.Stat.Insertions, "deletions": v.Branch.Stat.Deletions,
		"stats_known": v.Branch.Exists && v.Branch.StatErr == nil} // false: commits, files and lines are not read
	return map[string]any{"id": t.ID, "repo": t.Repo, "issue": t.Issue, "title": t.Prompt, "kind": t.Kind, "priority": t.Priority,
		"status": v.Status, "why": v.Why, "description": t.Description, "branch": branch, "rounds": rounds,
		"spent_usd": v.Spent.USD, "spent_floor": v.Spent.Floor || !v.Spent.Priced, "sessions": v.Sessions,
		"read": commands(v.Read), "actions": commands(v.Actions), "reviews": rs}
}

func stepJSON(s controller.TaskStep) map[string]any {
	return map[string]any{"model": s.Model, "commit": s.Commit, "session": s.Session, "cost_usd": s.Cost.USD, "priced": s.Cost.Priced}
}

const tasksHelp = `Tasks are issues handed to agents. aimux tasks lists them; aimux tasks create <issue> takes one of this
repository's issues; aimux tasks start runs the next step of the most urgent one: a fix in a worktree of its own
on the implement role's model, or, with the review role set, a review of a ready fix by another vendor's model;
aimux tasks get <task> shows why it is where it is, its change, its rounds and what you can do; aimux tasks
retry <task> and aimux tasks drop <task> act on it. Everything goes through the model proxy. Nothing is pushed
until you run aimux tasks accept <task>: you read the branch first.`

const tasksStartHelp = `Runs the next step of this repository's most urgent task, under guard rails, through the model proxy:
- a waiting fix: Claude Code on the implement role's model, in the task's worktree beside the clone. When the
  session ends, aimux commits its changes to the task's branch.
- otherwise, with the review role set, a ready fix's review: Claude Code on the review role's model (another
  vendor's than the fix's), in a disposable checkout of the fix's commit. Its P0 or P1 findings send the task
  back for a fix, until a finding the fix was asked to fix comes back, or ten rounds; then it needs you. Whatever the review changes is thrown away.
It says what it runs before the session starts, and once a minute while it runs. Nothing is pushed.

With --all it keeps going, one step at a time, until no task of this repository waits: fix, review, fix again,
across tasks. It starts no step that could take the run past --max-usd (20 US dollars unless set: what it spent
so far plus the most one step has cost). That is a threshold, not a hard limit: a session already running is not
stopped at it, so one step can cost more than any before it; --timeout bounds each session. It stops after a step
whose spend the ledger cannot fully show, refuses a model proxy whose ledger is off, stops after a step that fails,
and on Ctrl+C; then it says how many steps it ran, what they spent and why it stopped. It runs on your machine
under the task guard rails, not in a sandbox: run it while you are around, on issues you trust.`

// statusOf is a task's status now, "" when it cannot be read.
func statusOf(ctx context.Context, st *store.Store, id string) task.Status {
	all, _ := st.List(context.WithoutCancel(ctx), store.Filter{})
	i := slices.IndexFunc(all, func(t task.Task) bool { return t.ID == id })
	if i < 0 {
		return ""
	}
	return all[i].Status
}

func newTasksRetryCmd(env tasksEnv) *cobra.Command {
	var abandoned bool
	cmd := &cobra.Command{
		Use:   "retry <task>",
		Short: "Put a task that needs you back in its queue, or have a changed approved one reviewed again",
		Long: `Once you have dealt with why a task needs you (changes of yours in its worktree, a branch that moved, reviews
that kept finding problems), retry puts it back where it left off: a fix waits for a fix, a review for a review.
On an approved task whose branch moved since its review, retry asks for a review of the branch as it is now.

A task left running by a runner that was killed (or a machine that restarted) is released back to its queue with
--abandoned, once you have made sure nothing of it still runs. It refuses while the runner that claimed it, or anything
of its session's process group, still runs.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			ctx, out, id := c.Context(), c.OutOrStdout(), args[0]
			if !homeOK(env) {
				return errNoHome
			}
			place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
			r, err := controller.RetryTask(ctx, env.Home, place, id, abandoned)
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no task %s; see: aimux tasks", id)
			}
			if err != nil {
				return err
			}
			if jsonOutput {
				doc := map[string]string{"id": id, "status": r.Status}
				if r.Released {
					doc["released"] = "its runner went away"
				}
				return json.NewEncoder(out).Encode(doc)
			}
			if r.Released {
				_, err = fmt.Fprintf(out, "%s is released: its runner went away before it ended. It is %s again: aimux tasks start\n", id, r.Status)
				return err
			}
			_, err = fmt.Fprintf(out, "%s is %s again; run it with: aimux tasks start\n", id, r.Status)
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the result as JSON")
	cmd.Flags().BoolVar(&abandoned, "abandoned", false, "release a running task whose runner was killed, once nothing of it runs")
	return cmd
}

func newTasksAcceptCmd(env tasksEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "accept <task>",
		Short: "Publish an approved task's change: push the reviewed commit and open its pull request",
		Long: `accept publishes the commit a task's review approved, and nothing later: it pushes it to the task's branch (no
tags, and without your pre-push hooks, which build and run the code being pushed: CI checks it on GitHub) and
opens the pull request into main that closes the issue. You merge it on GitHub once CI passes; run accept again afterwards and it records the merge and completes
the task (only a merge of that commit into main counts). Running it again before is safe: the open pull request is
reused, and nothing is pushed or opened twice.

It refuses a task that is not approved or whose branch moved since its review, a security task, a credential file
in any commit it would push (merges included), a clone with git replace refs, and a second accept of the task
while one runs. It pushes to the task's repository on github.com from a repository of its own, so nothing in the
clone's git config (origin, rewrites, hooks) applies, with gh's login as the credential.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			ctx, out, id := c.Context(), c.OutOrStdout(), args[0]
			if !homeOK(env) {
				return errNoHome
			}
			place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
			opts := controller.AcceptOptions{GH: env.Gh}
			if !jsonOutput {
				opts.Progress = func(s string) { _, _ = fmt.Fprintln(out, "  "+s) }
			}
			r, err := controller.AcceptTask(ctx, env.Home, place, id, opts)
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no task %s; see: aimux tasks", id)
			}
			if err != nil {
				return err
			}
			if jsonOutput {
				return json.NewEncoder(out).Encode(r)
			}
			_, err = fmt.Fprintf(out, "%s: %s\n", id, r.Note)
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the result as JSON")
	return cmd
}

func newTasksReviseCmd(env tasksEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revise <task> <what to change>",
		Short: "Send a task back for a fix that answers your words",
		Long: `revise sends an approved task, or one that needs you, back for a fix: the next aimux tasks start answers your
words, with any findings the last review left open. Your words are yours, not a review round, so the loop's rounds
stay the reviewers'. A task being worked on is refused.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			ctx, out, id := c.Context(), c.OutOrStdout(), args[0]
			if !homeOK(env) {
				return errNoHome
			}
			r, err := controller.ReviseTask(ctx, env.Home, id, strings.Join(args[1:], " "))
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no task %s; see: aimux tasks", id)
			}
			if err != nil {
				return err
			}
			if jsonOutput {
				return json.NewEncoder(out).Encode(map[string]string{"id": id, "status": r.Status})
			}
			_, err = fmt.Fprintf(out, "%s is %s: the next fix answers your words. Run it with: aimux tasks start\n", id, r.Status)
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the result as JSON")
	return cmd
}

func newTasksDropCmd(env tasksEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "drop <task>",
		Short: "Give up on a task: it is never run again; its worktree goes, its branch stays",
		Long: `drop ends a task you no longer want worked on. Its worktree in this clone is removed (only one aimux made);
its branch is kept, so any work on it can still be read or merged by hand. A task a session is running is refused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			ctx, out, id := c.Context(), c.OutOrStdout(), args[0]
			if !homeOK(env) {
				return errNoHome
			}
			place, _ := controller.TaskPlaceOf(ctx, env.Cwd, env.Origin)
			r, err := controller.DropTask(ctx, env.Home, place, id)
			switch {
			case errors.Is(err, store.ErrNotFound):
				return fmt.Errorf("no task %s; see: aimux tasks", id)
			case errors.Is(err, store.ErrStale):
				return fmt.Errorf("%s cannot be dropped: %w", id, err)
			case err != nil:
				return err
			}
			if jsonOutput {
				return json.NewEncoder(out).Encode(map[string]string{"id": id, "status": r.Status, "note": r.Note})
			}
			_, err = fmt.Fprintf(out, "%s is dropped: %s\n", id, r.Note)
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the result as JSON")
	return cmd
}

// writeStarting says what a task session is about to do: the step, the issue, the model and where, how long it
// may take, and how to follow and stop it.
func writeStarting(out io.Writer, res runner.Result, timeout time.Duration, home string) {
	verb := "Fixing"
	if res.Attempt.Step == store.StepReview {
		verb = "Reviewing"
	}
	where := taskscreen.Options{HomeDir: home}.Home(res.Worktree.Path)
	_, _ = fmt.Fprintf(out, "%s #%d on %s in %s (stops after %s)\n", verb, res.Task.Issue, taskscreen.ModelName(res.Attempt.Model), where,
		timeoutWords(timeout))
	_, _ = fmt.Fprintf(out, "Follow it: aimux timeline %s    Stop it: Ctrl+C\n", res.Attempt.Session)
}

// heartbeatEvery is how often heartbeat says a session still runs.
var heartbeatEvery = time.Minute

// heartbeat writes a line every heartbeatEvery until done closes, so a long session is not taken for a hang.
func heartbeat(out io.Writer, done <-chan struct{}, started time.Time) {
	tick := time.NewTicker(heartbeatEvery)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case now := <-tick.C:
			_, _ = fmt.Fprintf(out, "  still running, %s\n", now.Sub(started).Round(time.Minute))
		}
	}
}

// timeoutWords is a duration as it was likely given: 30m, 1m30s, 2h, 1h1m.
func timeoutWords(d time.Duration) string {
	s := d.String()
	for _, zero := range []string{"m0s", "h0m"} {
		if strings.HasSuffix(s, zero) {
			s = strings.TrimSuffix(s, zero[1:])
		}
	}
	return s
}
