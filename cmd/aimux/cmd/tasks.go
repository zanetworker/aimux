package cmd

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zanetworker/aimux/internal/controller"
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
	return run(ctx, clone, "git", "remote", "get-url", "origin")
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
		Long: "Tasks are issues handed to agents. aimux tasks lists them; aimux tasks create <issue> takes one of this\n" +
			"repository's issues; aimux tasks start runs the most urgent waiting one in a worktree of its own, on the\n" +
			"model of the implement role, through the model proxy. Nothing is pushed: you read the branch.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return tasksList(c.Context(), env, jsonOutput, c.OutOrStdout())
		},
	}
	// The shared flag: with --json an error is written as JSON too (Execute reads it).
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the tasks as JSON")
	cmd.AddCommand(newTasksCreateCmd(env), newTasksStartCmd(env))
	return cmd
}

func openTaskStore(env tasksEnv) (*store.Store, error) {
	if !homeOK(env) {
		return nil, errNoHome
	}
	dir, _ := controller.TaskPaths(env.Home, env.Cwd)
	return store.Open(dir)
}

// cloneAndRepo is the repository dir is in: its main checkout (the same for every linked worktree of it, so
// task worktrees have one home) and the GitHub repository its origin is fetched from, read in that checkout
// with git's own rewrites applied (env.Origin). Never gh's choice, which GH_REPO or a default remote could point
// at another repository than the one task worktrees are made from.
func cloneAndRepo(ctx context.Context, env tasksEnv, dir string) (clone, repo string, err error) {
	common, err := run(ctx, dir, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", "", fmt.Errorf("aimux tasks runs in a clone of the repository: %w", err)
	}
	if filepath.Base(common) != ".git" {
		return "", "", fmt.Errorf("aimux tasks needs a clone with a checkout, not a bare repository")
	}
	clone = filepath.Dir(common)
	origin, err := env.Origin(ctx, clone)
	if err != nil {
		return "", "", fmt.Errorf("this clone has no origin, and tasks are a GitHub repository's issues")
	}
	if repo, err = controller.RepoFromRemote(origin); err != nil {
		return "", "", err
	}
	return clone, repo, nil
}

// statusWord is how a task's status reads in the list.
func statusWord(s task.Status) string {
	switch s {
	case task.StatusPending:
		return "waiting"
	case task.StatusClaimed:
		return "running"
	case task.StatusInProgress:
		return "ready for review"
	case task.StatusBlocked:
		return "needs you"
	case task.StatusCompleted:
		return "done"
	}
	return string(s)
}

func tasksList(ctx context.Context, env tasksEnv, asJSON bool, out io.Writer) error {
	st, err := openTaskStore(env)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	all, err := st.List(ctx, store.Filter{})
	if err != nil {
		return err
	}
	if asJSON {
		rows := make([]map[string]any, 0, len(all))
		for _, t := range all {
			rows = append(rows, map[string]any{"id": t.ID, "repo": t.Repo, "issue": t.Issue, "title": t.Prompt,
				"kind": t.Kind, "priority": t.Priority, "status": statusWord(t.Status)})
		}
		return json.NewEncoder(out).Encode(rows)
	}
	if len(all) == 0 {
		_, err := fmt.Fprintln(out, "No tasks yet. Add one of this repository's issues with: aimux tasks create <issue>")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tKIND\tPRI\tSTATUS\tISSUE\tTITLE")
	for _, t := range all {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s#%d\t%s\n", t.ID, t.Kind, t.Priority, statusWord(t.Status), t.Repo, t.Issue, t.Prompt)
	}
	return w.Flush()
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
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Run the most urgent waiting task of this repository once, and say how it ended",
		Long: "Takes the most urgent waiting fix of this repository, gives it a worktree beside the clone, and starts\n" +
			"Claude Code headless in it under guard rails, on the model of the implement role, through the model\n" +
			"proxy. When the session ends, aimux commits its changes to the task's branch. Nothing is pushed.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return tasksStart(c.Context(), env, timeout, jsonOutput, c.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print how it ended as JSON")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "how long the session may run")
	return cmd
}

func tasksStart(ctx context.Context, env tasksEnv, timeout time.Duration, asJSON bool, out io.Writer) error {
	if !homeOK(env) {
		return errNoHome
	}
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
	model, ok := proxy.RoleModel(parts.RoleImplement)
	if model == parts.CodexDefault {
		model = "codex:" + modelproxy.DefaultCodexModel
	}
	if !ok {
		return fmt.Errorf("no model is set for task fixes yet. Name one and give it the implement role, for example:\n" +
			"  aimux engine model update vertex-opus vertex:claude-opus-5-5\n  aimux engine role update implement vertex-opus")
	}
	// A named Messages engine's upstream is not something the running proxy reports, so it cannot be checked to be
	// the one the settings name before the task's code is sent there.
	if engine := parts.ModelEngine(model); engine != parts.EngineAnthropic && proxy.Engine(engine).Type == parts.TypeMessages {
		return fmt.Errorf("tasks run on the anthropic, codex or vertex engines, whose destination aimux can check; %s is a messages engine. Give the implement role a model on another engine", engine)
	}
	clone, repo, err := cloneAndRepo(ctx, env, env.Cwd)
	if err != nil {
		return err
	}
	session, err := env.ProxyEnv(ctx, proxy, model)
	if err != nil {
		return err
	}
	sessionEnv := append(slices.Clone(session.Env), modelAliasVars...) // names alone: removed
	host, _ := harnessconfig.HostFor("claude-code")
	st, err := openTaskStore(env)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	_, root := controller.TaskPaths(env.Home, clone)
	r := &runner.Runner{Store: st, Repo: repo, Worktrees: &worktree.Manager{Root: root, Clone: clone}, Host: host,
		Binary: env.Claude, Timeout: timeout, PassEnv: env.PassEnv, Model: model, Env: sessionEnv, Hidden: session.Hidden}
	res, err := r.RunNext(ctx)
	if errors.Is(err, runner.ErrNoTask) {
		if asJSON {
			return json.NewEncoder(out).Encode(map[string]any{"reason": "no_task", "repo": repo})
		}
		_, err := fmt.Fprintf(out, "No task is waiting for %s. Add one with: aimux tasks create <issue>\n", repo)
		return err
	}
	// A crashed or timed-out session is a failure for whoever runs the command, though the task is safe and waits
	// to be tried again: the exit code says so, after the result is shown.
	err = errors.Join(err, failedEnding(res.Reason, err))
	if asJSON {
		return errors.Join(json.NewEncoder(out).Encode(map[string]any{"task": res.Task.ID, "issue": res.Task.Issue, "title": res.Task.Prompt,
			"model": model, "session": res.Attempt.Session, "reason": res.Reason, "commit": res.Commit, "worktree": res.Worktree.Path, "branch": res.Worktree.Branch,
			"detail": res.Detail}), err)
	}
	_, _ = fmt.Fprintf(out, "Task %s: %s#%d %s, on %s\n", res.Task.ID, repo, res.Task.Issue, res.Task.Prompt, model)
	defer func() {
		if res.Attempt.Session != "" {
			_, _ = fmt.Fprintf(out, "  What it spent: aimux cost --session %s\n", res.Attempt.Session)
		}
	}()
	switch res.Reason {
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
		return proxySession{Env: append(env, modelproxy.OtherProviderVars...), Hidden: []string{proxyKey}}, nil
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
