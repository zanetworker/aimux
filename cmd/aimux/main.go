package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"github.com/zanetworker/aimux/cmd/aimux/cmd"
	aimuxcompose "github.com/zanetworker/aimux/internal/compose"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/discovery"
	"github.com/zanetworker/aimux/internal/environment"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/frontend/tui"
	"github.com/zanetworker/aimux/internal/frontend/web"
	"github.com/zanetworker/aimux/internal/history"
	aimuxotel "github.com/zanetworker/aimux/internal/otel"
	"github.com/zanetworker/aimux/internal/plugin"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/search"
	"github.com/zanetworker/aimux/internal/sessions"
	"github.com/zanetworker/aimux/internal/spawn"
	"github.com/zanetworker/aimux/internal/tasks"
	"github.com/zanetworker/aimux/internal/trace"
	"github.com/zanetworker/aimux/internal/waiting"
)

// version is set via ldflags at build time: -X main.version=v0.3.0
var version = "dev"

func main() {
	// fzf calls these on every keystroke; skip the full startup for them.
	if handled, err := cmd.RunPickerHelper(os.Args[1:], os.Stdout); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cfg, _ := config.Load(config.DefaultPath())
	// Merge project-local config if running from a project directory
	if cwd, err := os.Getwd(); err == nil {
		cfg, _ = config.LoadProject(cwd, cfg)
	}
	home, _ := os.UserHomeDir() // "": the providers' own defaults
	registry := provider.NewRegistry(home, cfg)
	disco := discovery.NewOrchestrator(agentProviders(registry.Local())...)

	cmd.AutoRegisterMCP(cfg)

	// Wire TUI launcher
	cmd.SetRunTUI(func(_ *cobra.Command, _ []string) error {
		debuglog.Init()
		defer debuglog.Close()
		debuglog.Log("aimux starting (version %s)", version)

		go func() { _ = interactiveSearch.Refresh(context.Background()) }() // first search finds a fresh index
		app := tui.NewApp()
		app.SetSystemReader(systemReader(home))
		app.SetEvalsReader(evalsReader(home))
		app.SetActions(cmd.ActionRunners(home, version), filepath.Join(home, ".aimux", "ledger"))
		cwd, _ := os.Getwd()
		go cmd.NeedsYouWatcher(home, version, cwd, "")(context.Background()) // no dashboard here: the note says where to look
		app.SetSandboxCommand(sandboxSessionCommand)
		app.SetSandboxEntrance(func() bool { return cmd.SandboxEntranceOn(home) })
		app.SetSessionSearch(sessionContentSearch)
		if exec := createPluginExecutor(); exec != nil {
			app.SetPluginExecutor(exec)
		}
		p := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseCellMotion())
		if _, err := p.Run(); err != nil {
			return err
		}
		return nil
	})

	// Wire TUI + web launcher
	cmd.SetRunBoth(func(c *cobra.Command, _ []string) error {
		port := 3000
		if p, err := c.Flags().GetInt("port"); err == nil && p > 0 {
			port = p
		}
		s := createWebServer(port)
		go func() {
			fmt.Printf("aimux web dashboard: http://127.0.0.1:%d\n", port)
			if err := s.Start(); err != nil {
				debuglog.Log("web server error: %v", err)
			}
		}()

		debuglog.Init()
		defer debuglog.Close()
		debuglog.Log("aimux starting (version %s)", version)

		go func() { _ = interactiveSearch.Refresh(context.Background()) }() // first search finds a fresh index
		app := tui.NewApp()
		app.SetSystemReader(systemReader(home))
		app.SetEvalsReader(evalsReader(home))
		app.SetActions(cmd.ActionRunners(home, version), filepath.Join(home, ".aimux", "ledger"))
		cwd, _ := os.Getwd()
		go cmd.NeedsYouWatcher(home, version, cwd, fmt.Sprintf("http://127.0.0.1:%d/#system", port))(context.Background())
		app.SetSandboxCommand(sandboxSessionCommand)
		app.SetSandboxEntrance(func() bool { return cmd.SandboxEntranceOn(home) })
		app.SetSessionSearch(sessionContentSearch)
		if exec := createPluginExecutor(); exec != nil {
			app.SetPluginExecutor(exec)
		}
		p := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseCellMotion())
		if _, err := p.Run(); err != nil {
			return err
		}
		return nil
	})

	profileStore := profile.NewStore(profile.DefaultPath())
	_ = profileStore.Load()

	var cliComposeEngine *aimuxcompose.Engine
	if cfg.Remote.Backend == "openshell" {
		cliComposeEngine, _ = aimuxcompose.New(aimuxcompose.Options{
			Gateway:  cfg.Remote.Gateway,
			Insecure: true,
			Image:    cfg.Remote.Image,
		})
	}

	activity := localActivity(registry, home) // agents, kill and focus show what the TUI, dashboard and phone show
	deps := cmd.Deps{
		Discover:         activity.Wrap(disco.Discover),
		DiscoverSessions: history.Discover,
		PickSession:      sessions.PickSession,
		ResumeBuilder:    buildResumeBuilder(cfg),
		ResumeExec:       resumeSession,
		IndexSearch:      cmd.DefaultIndexSearch,
		FocusLive:        cmd.FocusLiveVia(disco.Discover),
		LiveIDs:          cmd.LiveIDsVia(disco.Discover),
		SpawnAgent:       buildSpawnFn(disco, cfg),
		WebServer: func(port int) error {
			cwd, _ := os.Getwd()
			go cmd.NeedsYouWatcher(home, version, cwd, fmt.Sprintf("http://127.0.0.1:%d/#system", port))(context.Background())
			return createWebServer(port).Start()
		},
		SkipPermissions: cfg.Resume.SkipPermissions,
		DefaultMode:     cfg.DefaultMode,
		Providers:       providerNames(registry.Local()),
		ProfileStore:    profileStore,
		TraceParsers:    traceParsers(registry.Local()),
		ComposeEngine:   cliComposeEngine,
		Environments:    cfg.Environments,
		AgentConfigs:    cfg.AgentConfigs,
	}

	cmd.RegisterAll(deps)
	cmd.Execute(version)
}

// agentProviders is ps as the orchestrator's discovery.AgentProvider list.
func agentProviders(ps []provider.Provider) []discovery.AgentProvider {
	out := make([]discovery.AgentProvider, len(ps))
	for i, p := range ps {
		out[i] = p
	}
	return out
}

// providerNames is the names of ps, in order.
func providerNames(ps []provider.Provider) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name()
	}
	return out
}

// traceParsers maps each provider's name to its ParseTrace.
func traceParsers(ps []provider.Provider) map[string]func(filePath string) ([]trace.Turn, error) {
	out := make(map[string]func(filePath string) ([]trace.Turn, error), len(ps))
	for _, p := range ps {
		out[p.Name()] = p.ParseTrace
	}
	return out
}

// buildResumeBuilder returns a function that looks up a session's work dir
// and constructs the claude resume command string.
func buildResumeBuilder(cfg config.Config) func(sessionID string, danger bool) (string, string, error) {
	return func(sessionID string, danger bool) (string, string, error) {
		if err := explicitResumeRefusal(sessionID); err != nil {
			return "", "", err
		}
		workDir, err := sessionFolder(sessionID)
		if err != nil {
			return "", "", err
		}

		claudeBin := "claude"
		if path, err := exec.LookPath("claude"); err == nil {
			claudeBin = path
		}

		command := claudeBin + " --resume " + sessionID
		if danger {
			command += " --dangerously-skip-permissions"
		}
		return command, workDir, nil
	}
}

// resumeSession executes the claude resume command directly.
func resumeSession(sessionID string, danger bool) {
	c, err := resumeCommand(sessionID, danger)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr

	if err := c.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Resume failed: %v\n", err)
		os.Exit(1)
	}
}

// explicitResumeRefusal is why a resume of the session id given must not run: none given (aimux resume ""
// passes cobra's one-argument check), or cmd.ResumeRefusal's reason.
func explicitResumeRefusal(sessionID string) error {
	if sessionID == "" {
		return errors.New("cannot resume: no session id given")
	}
	if refusal := cmd.ResumeRefusal(sessionID); refusal != "" {
		return errors.New(refusal)
	}
	return nil
}

// resumeCommand is the command that resumes the session, or why it must not be resumed: every CLI path that
// runs a resume (aimux resume, the sessions picker with or without fzf) builds it here, so none skips the check.
func resumeCommand(sessionID string, danger bool) (*exec.Cmd, error) {
	if err := explicitResumeRefusal(sessionID); err != nil {
		return nil, err
	}
	workDir, err := sessionFolder(sessionID)
	if err != nil {
		return nil, err
	}

	claudeBin := "claude"
	if path, err := exec.LookPath("claude"); err == nil {
		claudeBin = path
	}

	cmdArgs := []string{"--resume", sessionID}
	if danger {
		cmdArgs = append(cmdArgs, "--dangerously-skip-permissions")
	}

	c := controller.ThroughHarnessWrapper(exec.Command(claudeBin, cmdArgs...), "claude", controller.ThisExecutable()) // #nosec G204
	c.Dir = workDir
	return c, nil
}

// sessionFolder is the folder a resume of the session runs in: the one it recorded (history.Session.ResumeDir),
// "" when the session is not in history. A recorded folder that is not there is the error: run anywhere else, the
// resume would not be the same session's work. aimux resume and its dry run both ask it.
func sessionFolder(sessionID string) (string, error) {
	allSessions, _ := history.Discover(history.DiscoverOpts{}, "")
	for _, s := range allSessions {
		if s.ID != sessionID {
			continue
		}
		dir := s.ResumeDir()
		if info, err := os.Stat(dir); dir != "" && (err != nil || !info.IsDir()) {
			return "", fmt.Errorf("cannot resume: the session's folder %s is not there", dir)
		}
		return dir, nil
	}
	return "", nil
}

// buildSpawnFn returns a function that spawns an agent via the provider's
// SpawnCommand and the spawn.Launch helper.
func buildSpawnFn(disco *discovery.Orchestrator, cfg config.Config) func(opts spawn.LaunchOpts) (int, string, error) {
	return func(opts spawn.LaunchOpts) (int, string, error) {
		p := disco.ProviderFor(opts.Provider)
		if p == nil {
			return 0, "", fmt.Errorf("unknown provider: %s", opts.Provider)
		}
		h, ok := p.(controller.Harness)
		if !ok {
			return 0, "", fmt.Errorf("provider %s does not support spawning", opts.Provider)
		}

		spec, err := controller.CheckedLaunchSpec(h, controller.LaunchRequest{
			Dir: opts.Dir, Model: opts.Model, Mode: opts.Mode, Prompt: opts.Prompt,
			Shell: opts.Shell, SessionManager: opts.SessionManager,
			OTELEnabled: opts.OTELEnabled, OTELEndpoint: opts.OTELEndpoint,
			Runtime: opts.Runtime, ContainerOpts: opts.ContainerOpts,
			ExtraArgs: opts.ExtraArgs, HarnessWrapper: opts.HarnessWrapper,
		})
		if err != nil {
			return 0, "", err
		}
		if spec.Shell == "/bin/sh" {
			spec.Shell = cfg.ResolveShell()
		}
		// Only this, the launch of a command a person typed, may give its terminal to the agent.
		if spec.SessionManager == "here" {
			return 0, "", controller.ExecuteHereLaunch(spec)
		}
		result, err := controller.ExecuteLocalLaunch(spec)
		if err != nil {
			return 0, "", err
		}
		return 0, result.TmuxSession, nil
	}
}

// createWebServer builds and wires a web.Server with all dependencies.
func createPluginExecutor() *plugin.Executor {
	allPlugins := plugin.Builtins()
	if custom, err := plugin.ScanPlugins(plugin.DefaultPluginsDir()); err == nil {
		allPlugins = append(allPlugins, custom...)
	}
	if len(allPlugins) == 0 {
		return nil
	}
	return plugin.NewExecutor(allPlugins)
}

// sessionContentSearch adapts the shared search service to the TUI's
// content-search shape, keeping the ranking (best match first).
// dir is the sessions view's scope ("" = all projects).
// newInteractiveSearch is the search service for long-lived frontends: it
// embeds what live sessions wrote in the background, so a search never waits
// on the embedding API.
func newInteractiveSearch() *search.Service {
	s := search.DefaultService(nil)
	s.EmbedInBackground = true
	return s
}

// interactiveSearch is shared by the TUI and the web dashboard.
var interactiveSearch = newInteractiveSearch()

func sessionContentSearch(q, dir string) ([]history.ContentMatch, error) {
	rs, _, err := interactiveSearch.Query(context.Background(), q, search.QueryOpts{Limit: 200, Dir: dir})
	if err != nil {
		return nil, err
	}
	out := make([]history.ContentMatch, len(rs))
	for i, r := range rs {
		out[i] = history.ContentMatch{SessionID: r.SessionID, FilePath: r.Path, Snippet: r.Snippet}
	}
	return out, nil
}

// systemReader reads this machine for the TUI's System view, from the functions the commands print from. The
// subagent definitions of the folder aimux was started in are included, as aimux engine list run there has them.
func systemReader(home string) func(context.Context) controller.SystemSnapshot {
	cwd, _ := os.Getwd()
	return cmd.SystemReader(home, version, cwd)
}

func createWebServer(port int) *web.Server {
	cfg, _ := config.Load(config.DefaultPath())
	// Merge project-local config if running from a project directory
	cwd, cwdErr := os.Getwd()
	if cwdErr == nil {
		cfg, _ = config.LoadProject(cwd, cfg)
	}
	home, _ := os.UserHomeDir() // "": the providers' own defaults
	registry := provider.NewRegistry(home, cfg)
	disco := discovery.NewOrchestrator(agentProviders(registry.Local())...)
	claude := registry.ByName("claude")

	// Register environments for remote agent discovery
	if cfg.Remote.Backend == "openshell" {
		disco.AddEnvironment(environment.NewOpenShellEnvironment("openshell", environment.OpenShellConfig{
			Gateway:  cfg.Remote.Gateway,
			Insecure: true,
			Image:    cfg.Remote.Image,
		}))
	}

	// Initialize compose engine for OpenShell sandbox operations
	var composeEngine *aimuxcompose.Engine
	if cfg.Remote.Backend == "openshell" {
		composeEngine, _ = aimuxcompose.New(aimuxcompose.Options{
			Gateway:  cfg.Remote.Gateway,
			Insecure: true,
			Image:    cfg.Remote.Image,
		})
	}

	s := web.NewServer(port)
	if composeEngine != nil {
		s.SetComposeEngine(composeEngine)
	}
	s.SetDiscoverFunc(disco.Discover)
	s.SetMachineReaders(web.MachineReaders{
		Services:           cmd.ServicesReader(home, version),
		TaskList:           cmd.TaskListReader(home, cwd),
		TaskScreen:         cmd.TaskScreenReader(home, cwd),
		TaskDiff:           cmd.TaskDiffReader(home, cwd),
		TaskAction:         cmd.TaskActionReader(home, cwd),
		ProxyDoctor:        cmd.ProxyDoctorReader(home, version),
		Models:             cmd.ModelsReader(home),
		Engines:            cmd.EnginesReader(home, cwd), // cwd is "" when it is not known: the home folder's definitions alone
		Budgets:            cmd.BudgetsReader(home),
		Findings:           cmd.FindingsReader(home, version),
		Corrections:        cmd.CorrectionsReader(home),
		Patterns:           cmd.PatternsReader(home),
		PatternCorrections: cmd.PatternCorrectionsReader(home),
		FixPage:            cmd.FixPageReader(home),
		System:             cmd.SystemReader(home, version, cwd),
		Actions:            cmd.ActionRunners(home, version),
		LedgerDir:          filepath.Join(home, ".aimux", "ledger"),
	})
	s.SetActivity(localActivity(registry, home))
	s.SetProfiles(controller.NewSessionProfiles(home, cmd.ProfileDir()))
	spend := controller.NewSessionSpend(home)
	spend.Refresh() // read once before serving, so the first answer is not the transcripts' estimate
	s.SetSpend(spend)
	s.SetProfileDir(cmd.ProfileDir())
	s.SetSearchFunc(func(q string, automated bool) ([]search.Result, error) {
		rs, _, err := interactiveSearch.Query(context.Background(), q, dashboardSearchOpts(automated))
		return rs, err
	})
	s.SetLaunchFunc(func(opts spawn.LaunchOpts) (spawn.LaunchResult, error) {
		p := disco.ProviderFor(opts.Provider)
		if p == nil {
			return spawn.LaunchResult{}, fmt.Errorf("unknown provider: %s", opts.Provider)
		}

		// A profile here is one that runs on this machine: asked for with any other runtime, it is refused
		// before anything is started, never dropped.
		if opts.Profile != "" && opts.Runtime != "" && opts.Runtime != "local" {
			return spawn.LaunchResult{}, fmt.Errorf("%w: profile %s runs on this machine, and the runtime asked for is %s", controller.ErrProfileNotHost, opts.Profile, opts.Runtime)
		}
		if opts.Runtime == "remote" {
			if composeEngine == nil {
				return spawn.LaunchResult{}, fmt.Errorf("remote runtime requires openshell backend configured")
			}
			result, err := composeEngine.LaunchInSandbox(opts.Provider, opts.Dir, aimuxcompose.LaunchOpts{Image: cfg.Remote.Image})
			if err != nil {
				return spawn.LaunchResult{}, err
			}
			return spawn.LaunchResult{SandboxName: result.SandboxName, OTELSessionID: result.OTELSessionID}, nil
		}

		h, ok := p.(controller.Harness)
		if !ok {
			return spawn.LaunchResult{}, fmt.Errorf("provider %s does not support spawning", opts.Provider)
		}
		// What a launch on this machine starts from: the profile asked for, or none. The same plan, refusals
		// and record as aimux spawn and the TUI's launcher (controller.PlanHostSpawn).
		var plan controller.HostLaunch
		if opts.Runtime == "" || opts.Runtime == "local" {
			var planErr error
			plan, planErr = controller.PlanHostSpawn(opts.Profile, opts.Provider, opts.Model, controller.LaunchedByDashboard,
				func(name string) (profile.Manifest, error) {
					user, _ := profile.LoadDir(cmd.ProfileDir())
					return profile.Resolve(name, user)
				}, uuid.NewString)
			if planErr != nil {
				// Whatever is wrong with the profile asked for (it does not resolve, it widens its parent, the
				// launch refuses it) is what was asked for being wrong.
				if opts.Profile != "" {
					return spawn.LaunchResult{}, fmt.Errorf("%w: %w", controller.ErrProfileUnsupported, planErr)
				}
				return spawn.LaunchResult{}, planErr
			}
			if plan.Profile != "" {
				opts.Model = plan.Model
				if opts.Dir == "" {
					opts.Dir = plan.Dir
				}
			}
		}
		spec, err := controller.CheckedLaunchSpec(h, controller.LaunchRequest{
			Dir: opts.Dir, Model: opts.Model, Mode: opts.Mode, Prompt: opts.Prompt,
			Shell: opts.Shell, SessionManager: opts.SessionManager,
			OTELEnabled: opts.OTELEnabled, OTELEndpoint: opts.OTELEndpoint,
			Runtime: opts.Runtime, ContainerOpts: opts.ContainerOpts,
			ExtraArgs: plan.Args,
		})
		if err != nil {
			return spawn.LaunchResult{}, err
		}
		if spec.Shell == "/bin/sh" {
			spec.Shell = cfg.ResolveShell()
		}
		// A profile that leaves out the owner's setup is recorded before it starts, or not started: the resume
		// check knows it by that line alone.
		ledgerDir := filepath.Join(home, ".aimux", "ledger")
		recordedFirst, rerr := controller.RecordBeforeStart(ledgerDir, plan, time.Now())
		if rerr != nil {
			return spawn.LaunchResult{}, rerr
		}
		result, err := controller.ExecuteLocalLaunch(spec)
		if err != nil {
			return spawn.LaunchResult{}, err
		}
		// Any other launch is recorded as started by aimux after it starts: a ledger that cannot be written never fails it.
		if !recordedFirst {
			if rerr := controller.RecordLaunch(ledgerDir, plan, time.Now()); rerr != nil {
				debuglog.Log("launch not recorded in the ledger: %v", rerr)
			}
		}
		return spawn.LaunchResult{TmuxSession: result.TmuxSession}, nil
	})
	s.SetKillFunc(func(pid int, tmuxSession string) error {
		// Kill the tmux session if it exists
		if tmuxSession != "" {
			_ = exec.Command("tmux", "kill-session", "-t", tmuxSession).Run() // #nosec G204
		}
		// Also kill the process
		if pid > 0 {
			proc, err := os.FindProcess(pid)
			if err == nil {
				_ = proc.Signal(syscall.SIGTERM)
			}
		}
		return nil
	})

	// Wire provider lookup for trace parsing
	s.SetProviderLookup(func(name string) interface {
		ParseTrace(string) ([]trace.Turn, error)
	} {
		p := disco.ProviderFor(name)
		if p == nil {
			return claude
		}
		type tracer interface {
			ParseTrace(string) ([]trace.Turn, error)
		}
		if t, ok := p.(tracer); ok {
			return t
		}
		return claude
	})

	s.SetController(controller.New(cfg))
	s.SetConfig(cfg)

	configDir := filepath.Join(os.Getenv("HOME"), ".aimux")
	s.SetSessionStore(controller.NewSessionStore(configDir))
	// The dashboard never listens for telemetry: it reads what the collector received, when one runs.
	otelStore := aimuxotel.NewSpanStore()
	s.SetOTELStore(otelStore)
	if cfg.OTELReceiver.Enabled {
		mirror := &aimuxotel.Mirror{URL: aimuxotel.CollectorURL(cfg.OTELReceiverPort()), Into: aimuxotel.NewReceiver(otelStore, 0), TokenPath: aimuxotel.ReplayTokenPath(configDir)}
		go mirror.Run(context.Background())
	}

	allPlugins := plugin.Builtins()
	if custom, err := plugin.ScanPlugins(plugin.DefaultPluginsDir()); err == nil {
		allPlugins = append(allPlugins, custom...)
	}
	if len(allPlugins) > 0 {
		s.SetPluginExecutor(plugin.NewExecutor(allPlugins))
	}

	// Wire recent directories from all providers
	s.SetRecentDirsFunc(func(max int) []web.RecentDirInfo {
		type dirEntry struct {
			path     string
			lastUsed time.Time
		}
		byPath := make(map[string]*dirEntry)
		for _, p := range registry.Local() {
			for _, rd := range p.RecentDirs(max) {
				if existing, ok := byPath[rd.Path]; ok {
					if rd.LastUsed.After(existing.lastUsed) {
						existing.lastUsed = rd.LastUsed
					}
				} else {
					byPath[rd.Path] = &dirEntry{path: rd.Path, lastUsed: rd.LastUsed}
				}
			}
		}
		sorted := make([]*dirEntry, 0, len(byPath))
		for _, de := range byPath {
			sorted = append(sorted, de)
		}
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].lastUsed.After(sorted[j].lastUsed) })
		if len(sorted) > max {
			sorted = sorted[:max]
		}
		var result []web.RecentDirInfo
		for _, de := range sorted {
			display := filepath.Base(de.path)
			if display == "" || display == "." {
				display = de.path
			}
			age := ""
			if !de.lastUsed.IsZero() {
				d := time.Since(de.lastUsed)
				switch {
				case d < time.Minute:
					age = fmt.Sprintf("%ds ago", int(d.Seconds()))
				case d < time.Hour:
					age = fmt.Sprintf("%dm ago", int(d.Minutes()))
				case d < 24*time.Hour:
					age = fmt.Sprintf("%dh ago", int(d.Hours()))
				default:
					age = fmt.Sprintf("%dd ago", int(d.Hours()/24))
				}
			}
			result = append(result, web.RecentDirInfo{Path: de.path, Display: display, Age: age})
		}
		return result
	})

	// Best-effort tasks provider initialization
	taskProvider, taskErr := tasks.NewProvider(cfg.Tasks.Backend, cfg.Tasks.MCPEndpoint)
	if taskErr != nil {
		// Log but don't fail — tasks panel will just be unavailable
		debuglog.Log("tasks: %v (tasks panel will be unavailable)", taskErr)
	}
	if taskProvider != nil {
		s.SetTaskProvider(taskProvider)
	}

	return s
}

// dashboardSearchOpts is the web dashboard's content search: automated
// sessions only while its Automated switch is on (automated=1), so they never
// take places in the limit when they cannot show; the dashboard drops hits its
// other switches hide (web/src/components/sessionFilter.ts).
func dashboardSearchOpts(includeAutomated bool) search.QueryOpts {
	return search.QueryOpts{Limit: 50, IncludeAutomated: includeAutomated}
}

// localActivity is the session state service for the dashboard and the CLI:
// every local provider's live sessions, the hook markers under home, and the
// hooks' settings file for the "Permission alerts need ..." hint.
func localActivity(registry *provider.Registry, home string) *controller.LocalActivity {
	l := controller.NewLocalActivity(provider.LiveOf(registry.Local(), discovery.LiveTTL), waiting.Dir(home))
	if home != "" {
		l.HooksSettings = filepath.Join(home, ".claude", "settings.json")
	}
	return l
}

// sandboxSessionCommand is the command the TUI runs for a session of a sandbox profile: this binary's aimux spawn
// --profile, which owns the sandbox and the session's pass; --in-sandbox refuses a profile that runs anywhere
// else. mode, when chosen, is spawn's --mode; dryRun runs the start's checks and makes nothing.
func sandboxSessionCommand(profile, mode string, dryRun bool) []string {
	exe, err := os.Executable()
	if err != nil {
		exe = "aimux"
	}
	argv := []string{exe, "spawn", "--profile", profile, "--in-sandbox"}
	if mode != "" {
		argv = append(argv, "--mode", mode)
	}
	if dryRun {
		argv = append(argv, "--dry-run")
	}
	return argv
}

// evalsReader is the Evals view's reader of the owner's store, with corrections' context read as the CLI review
// reads it.
func evalsReader(home string) tui.EvalsReader {
	r := tui.EvalsReaderOver(evals.Store{Dir: evals.DefaultStoreDir(home)}, time.Now)
	r.Context = cmd.CorrectionContext(home)
	propose := cmd.Proposer(home, "sonnet")
	r.Propose = func(ctx context.Context, failureType, expect string, withdraw bool) (controller.ProposeResult, error) {
		return propose(ctx, failureType, &expect, withdraw)
	}
	return r
}
