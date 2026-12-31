package tui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"os"
	"os/exec"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/google/uuid"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/cache"
	aimuxcompose "github.com/zanetworker/aimux/internal/compose"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/correlator"
	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/discovery"
	"github.com/zanetworker/aimux/internal/environment"
	"github.com/zanetworker/aimux/internal/evaluation"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/jobs"
	aimuxotel "github.com/zanetworker/aimux/internal/otel"
	"github.com/zanetworker/aimux/internal/plugin"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/sandboxsync"
	"github.com/zanetworker/aimux/internal/session"
	"github.com/zanetworker/aimux/internal/spawn"
	"github.com/zanetworker/aimux/internal/subagent"
	"github.com/zanetworker/aimux/internal/team"
	"github.com/zanetworker/aimux/internal/terminal"
	"github.com/zanetworker/aimux/internal/trace"
	"github.com/zanetworker/aimux/internal/waiting"
)

type viewType int

const (
	viewAgents viewType = iota
	viewLogs
	viewCosts
	viewTeams
	viewSessions
	viewStarred
	viewHelp
	viewTasks
	viewHealth
	viewPlugin
	viewSystem
	viewWaterfall
	viewProfiles
	viewTaskDiff
	viewEvals
	viewJobs
)

// tickMsg triggers periodic refresh.
type tickMsg time.Time

// traceRefreshMsg signals that the tailer detected new content in the session file.
type traceRefreshMsg struct{}

// sessionFilePollMsg is a fast-poll tick for discovering the session file
// after launching a new agent. Fires every 200ms for 10s, then stops.
type sessionFilePollMsg struct{ deadline time.Time }

// instancesMsg carries discovered instances.
type instancesMsg []agent.Agent

// teamsMsg carries team configs.
type teamsMsg []team.TeamConfig

// k8sSessionReadyMsg is sent when a remote session pod is ready for attachment.
type k8sSessionReadyMsg struct {
	podName   string
	namespace string
	provider  string
	err       error
}

// openshellStatusMsg carries the result of an async openshell status check.
type openshellStatusMsg struct{ connected bool }

// profileCheckedMsg is the answer of a sandbox profile's dry run: nil err, the pane may open.
type profileCheckedMsg struct {
	launch views.LaunchMsg
	seq    int // the launch it answers: only the latest may open the pane
	err    error
}

// remoteLaunchResultMsg is sent when an async remote sandbox launch completes.
type remoteLaunchResultMsg struct {
	provider string
	dir      string
	model    string
	result   *aimuxcompose.LaunchResult
	err      error
}

// App is the root Bubble Tea model that wires all views together.
// It implements a three-state layout machine:
//   - Split view (default): agents table on left (~35%) + preview pane on right (~65%)
//   - Zoomed session: full-screen interactive PTY
//   - Sub-views: costs, teams, help (full-screen, non-interactive)
type App struct {
	// State
	currentView viewType
	instances   []agent.Agent
	teams       []team.TeamConfig
	width       int
	height      int

	// Sub-views
	headerView     *views.HeaderView
	agentsView     *views.AgentsView
	previewPane    *views.PreviewPane
	sessionView    *views.SessionView
	logsView       *views.LogsView
	costsView      *views.CostsView
	teamsView      *views.TeamsView
	sessionsView   *views.SessionsView
	starredView    *views.SessionsView
	cachedSessions []history.Session
	// sessionsLoadSeq identifies the latest sessions scan; older results
	// are dropped.
	sessionsLoadSeq     uint64
	sessionsLoadPending bool   // a scan for sessionsLoadSeq is running
	sessionsLoadDir     string // the directory it scans ("" for all)
	helpView            *views.HelpView
	healthView          *views.HealthView
	systemView          *views.SystemView
	evalsView           *views.EvalsView
	// evalsReader reads and records for the Evals view; nil when the program that built the app gave none.
	evalsReader      *EvalsReader
	profilesView     *views.ProfilesView
	waterfallView    *views.WaterfallView // one session's calls on a clock, from the ledger
	waterfallOf      string               // the session it shows
	waterfallSandbox string               // the sandbox that session runs in, "" on this machine
	waterfallAt      time.Time            // when the reading on the screen began
	// systemReader reads this machine for the System view; nil when the program that built the app gave none.
	systemReader  func(context.Context) controller.SystemSnapshot
	actionDeps    controller.ActionDeps // what the System overview's actions are carried out by
	ledgerDir     string                // where an applied action is recorded
	pendingAction *controller.Action    // the action the System view's confirm panel is for
	actionSeq     int                   // which preview the open panel is for; a reply for another is dropped
	actionBusy    int                   // how many actions are being applied: quitting would cut it off before it rolls back

	// Layout
	layout *Layout
	zoomed bool

	// Split mode: trace (left) + interactive session (right)
	splitMode       bool
	splitFocus      string          // "trace" or "session"
	splitTrace      *views.LogsView // live trace pane in split mode
	splitLaunchTime time.Time       // when :new session was launched (filters old files)
	splitLoading    bool            // true while session is connecting (before first output)

	// Command palette
	commandMode   bool
	commandInput  views.TextInput
	exportConfirm bool // showing export menu
	stickyHint    bool // true = statusHint persists until keypress (not cleared by tick)

	// Preview panel focus (agents dashboard)
	previewFocused bool   // true when right panel has focus
	previewSection string // "trace" or "diff" — which section is active in right panel

	// Filter mode
	filterMode  bool
	filterInput views.TextInput

	// Discovery
	orchestrator *discovery.Orchestrator
	// activity sets each agent's state service activity after discovery
	activity *controller.LocalActivity
	profiles *controller.SessionProfiles // the profile each session was started from
	spend    *controller.SessionSpend    // each session's cost, priced from the ledger
	// sandboxCommand is the command that starts and owns a session of a sandbox profile (aimux spawn --profile
	// <name>); nil: such launches are refused.
	sandboxCommand func(profile, mode string, dryRun bool) []string
	// sandboxEntrance reports whether the model proxy's sandbox entrance is on; nil: off.
	sandboxEntrance func() bool
	// profileCheckSeq numbers sandbox profile launches; a check that answers an older one is discarded.
	profileCheckSeq int

	// Provider access for ResumeCommand — the orchestrator's AgentProvider
	// interface only exposes Name() and Discover(), so we keep the full
	// provider.Provider slice for ResumeCommand lookups.
	providers []provider.Provider

	// Breadcrumb trail
	breadcrumbs []string

	// Temporary status hint (shown once then cleared)
	statusHint string

	// focuser raises an agent's terminal pane (F key); nil callbacks fall back to the real ones.
	focuser controller.Focuser

	// Launcher overlay
	launcherActive bool
	launcherView   *views.LauncherView

	// Tasks view
	tasksView    *views.TasksView
	taskDiffView *views.TaskDiffView
	jobsView     *views.JobsView
	jobLogSeq    int                   // the same for logs
	jobsSeq      int                   // numbers the jobs readings; only the newest is shown
	jobsReadAt   time.Time             // when the newest reading started
	jobsBad      map[string]jobs.State // the jobs the header counts, by label
	jobAsked     *jobs.Job             // the job R asked about, waiting for y
	jobsReading  bool                  // the newest reading has not come back
	jobFollowed  string                // the label of the job the owner started, until it has ended
	// taskHome is the home the task queue is kept under; queueSeq numbers its reads and queueShown is the newest
	// one shown, so an older read never replaces it.
	taskHome               string
	queueSeq, queueShown   int
	detailSeq, detailShown int         // the same for the selected task's screen
	taskAction             *taskAction // an action on a queue task waiting for y

	// Plugin system
	pluginExec       *plugin.Executor
	pluginView       *views.PluginTUIView
	pluginPicker     *views.PluginPickerView
	pluginPickerMode bool

	// Registered environments for lifecycle operations (kill, health, tasks, messaging).
	environments []environment.Environment

	// Compose engine for OpenShell sandbox operations
	composeEngine *aimuxcompose.Engine

	// Kill confirmation
	killConfirm  bool            // true when waiting for y/n confirmation
	killPrompt   string          // survives refreshes that clear statusHint
	killTarget   *agent.Agent    // agent to kill
	hiddenAgents map[string]bool // session IDs hidden from view (session-only entries removed by user)

	// Auto-archive: hide agents idle beyond the configured threshold
	showArchived  bool // toggle to show/hide archived agents
	archivedCount int  // number of currently archived agents

	// Evaluation: annotation persistence
	evalStore     *evaluation.Store
	evalSessionID string

	// Notifications
	prevStatuses   map[int]agent.Status // PID -> last known status for transition detection
	silenced       bool                 // TUI-level mute toggle (m key)
	doneTimestamps map[int]time.Time    // PID -> timestamp when agent finished

	// Config
	cfg       config.Config
	ctrl      *controller.Controller
	launchDir string // CWD when aimux was started; used as default session scope

	// OTEL receiver (optional)
	otelReceiver *aimuxotel.Receiver
	otelStore    *aimuxotel.SpanStore
	sandboxSync  *sandboxsync.Syncer // local copies of sandbox transcripts, read through the gateway

	// Side effects of a discovery refresh, set by NewApp. Left unset (as
	// tests build an App) they are skipped, so a test touches neither the
	// owner's tmux server nor ~/.aimux.
	tmuxCleanup func(live map[string]bool) int // kills aimux tmux sessions not in live
	cachePath   string                         // startup cache written after each refresh

	// Startup cache: tracks which PIDs came from cache (stale) vs fresh discovery
	staleAgents map[int]bool

	// Pending launched agents: injected immediately on spawn, preserved
	// in the instances list until discovery finds the real process.
	// Keyed by tmux session name. Removed once a discovered agent
	// matches the same tmux session or working dir.
	pendingAgents map[string]agent.Agent

	remoteSessionIDs *controller.SessionStore
	sessionMgr       *session.Manager

	// Live trace streaming: tailer watches the session JSONL and signals
	// traceRefresh when new lines are appended.
	activeTailer *trace.Tailer
	traceRefresh chan struct{}

	// refreshing is set while a timed discovery runs: a refresh takes
	// seconds, so ticks arriving meanwhile skip theirs instead of piling up.
	// Shared by the App copies Bubble Tea passes around; nil disables it.
	refreshing *atomic.Bool
}

// NewApp creates a new root TUI application.
func newOrchestrator(providers []discovery.AgentProvider, envs []environment.Environment) *discovery.Orchestrator {
	o := discovery.NewOrchestrator(providers...)
	for _, env := range envs {
		o.AddEnvironment(env)
	}
	return o
}

// newApp assembles the app from its inputs: the config, the home folder, the
// launch folder and the agents to show first. Its stores live under home
// (home/.aimux: remote session ids, sessions, sandbox transcripts), not under
// the process HOME. It starts nothing (no telemetry receiver, no compose
// engine) and leaves the refresh's side effects unset (tmuxCleanup,
// cachePath): NewApp adds those. The TUI test harness builds its app here
// with a temp home, so tests run the same wiring.
func newApp(cfg config.Config, home, launchDir string, cachedAgents []agent.Agent) App {
	ctrl := controller.New(cfg)
	configDir := filepath.Join(home, ".aimux") // the stores below live here, not under the process HOME

	// Enabled providers: Claude, Codex, then K8s when active (it takes part
	// in provider-level operations such as ParseTrace; discovery and
	// lifecycle are handled by K8sEnvironment).
	providers := provider.NewRegistry(home, cfg).Enabled()

	// Build AgentProvider slice for the orchestrator from the same providers.
	agentProviders := make([]discovery.AgentProvider, len(providers))
	for i, p := range providers {
		agentProviders[i] = p
	}

	staleAgents := make(map[int]bool)
	for _, a := range cachedAgents {
		staleAgents[a.PID] = true
	}

	// Build environments for remote agent discovery and lifecycle.
	var envs []environment.Environment
	if cfg.Remote.Backend == "openshell" {
		osEnv := environment.NewOpenShellEnvironment("openshell", environment.OpenShellConfig{
			Gateway:  cfg.Remote.Gateway,
			Insecure: true,
			Image:    cfg.Remote.Image,
		})
		envs = append(envs, osEnv)
	}
	if cfg.Kubernetes.IsActive() {
		k8sEnv := environment.NewK8sEnvironment("k8s", environment.K8sEnvironmentConfig{
			RedisURL:   cfg.Kubernetes.RedisURL,
			TeamID:     cfg.Kubernetes.TeamID,
			Namespace:  cfg.Kubernetes.Namespace,
			Kubeconfig: cfg.Kubernetes.Kubeconfig,
		})
		envs = append(envs, k8sEnv)
	}

	orch := newOrchestrator(agentProviders, envs)

	app := App{
		currentView:      viewAgents,
		headerView:       views.NewHeaderView(),
		agentsView:       views.NewAgentsView(),
		previewPane:      views.NewPreviewPane(),
		sessionView:      views.NewSessionView(),
		costsView:        views.NewCostsView(),
		sessionsView:     views.NewSessionsView(),
		starredView:      views.NewSessionsView(),
		teamsView:        views.NewTeamsView(),
		helpView:         views.NewHelpView(),
		healthView:       views.NewHealthView(),
		systemView:       views.NewSystemView(),
		evalsView:        views.NewEvalsView(),
		profilesView:     views.NewProfilesView(),
		waterfallView:    views.NewWaterfallView(),
		tasksView:        views.NewTasksView(),
		taskDiffView:     views.NewTaskDiffView(),
		jobsView:         views.NewJobsView(),
		layout:           NewLayout(0, 0),
		orchestrator:     orch,
		activity:         newLocalActivity(providers, home),
		profiles:         controller.NewSessionProfiles(home, profileDir(home)),
		spend:            controller.NewSessionSpend(home),
		providers:        providers,
		breadcrumbs:      []string{"Agents"},
		hiddenAgents:     make(map[string]bool),
		prevStatuses:     make(map[int]agent.Status),
		doneTimestamps:   make(map[int]time.Time),
		cfg:              cfg,
		ctrl:             ctrl,
		launchDir:        launchDir,
		taskHome:         home,
		otelStore:        aimuxotel.NewSpanStore(),
		sandboxSync:      controller.NewSandboxSync(configDir),
		environments:     envs,
		instances:        cachedAgents,
		staleAgents:      staleAgents,
		pendingAgents:    make(map[string]agent.Agent),
		remoteSessionIDs: controller.NewSessionStore(configDir),
		sessionMgr:       session.NewManager(session.NewFileStore(filepath.Join(configDir, "sessions.json"))),
		traceRefresh:     make(chan struct{}, 1),
		refreshing:       new(atomic.Bool),
	}

	// Set cached agents as initial instances and mark them stale in AgentsView
	app.agentsView.SetStalePIDs(staleAgents)
	app.agentsView.SetHourlyRate(cfg.ROI.HourlyRate)

	return app
}

func NewApp() App {
	cfg, _ := config.Load(config.DefaultPath())

	// Capture launch directory for session scoping and project-local config
	launchDir, _ := os.Getwd()
	if launchDir != "" {
		cfg, _ = config.LoadProject(launchDir, cfg)
	}
	home, _ := os.UserHomeDir() // "": the providers' own defaults

	// Load cached agents for instant first paint
	cachePath := cache.DefaultPath()
	cachedAgents, _ := cache.Load(cachePath)

	app := newApp(cfg, home, launchDir, cachedAgents)
	app.tmuxCleanup = spawn.CleanupOrphanedSessions
	app.cachePath = cachePath

	keysByService := subagentKeys(app.providers)

	// Start OTEL receiver if enabled
	if cfg.OTELReceiver.Enabled {
		app.otelReceiver = aimuxotel.NewReceiverWithKeys(app.otelStore, cfg.OTELReceiverPort(), keysByService)
		// One receiver on the machine: when the collector runs and keeps what it receives, this TUI reads from it
		// and does not listen, so the collector (and with it the ledger) sees every event. With no collector,
		// or an older one, it listens itself as before.
		mirror := &aimuxotel.Mirror{URL: aimuxotel.CollectorURL(cfg.OTELReceiverPort()), Into: app.otelReceiver, TokenPath: aimuxotel.ReplayTokenPath(aimuxConfigDir())}
		if mirror.Available(context.Background()) {
			go mirror.Run(context.Background())
		} else {
			if cfg.Remote.Backend == "openshell" {
				app.otelReceiver.SetBindAll(true)
			}
			_ = app.otelReceiver.Start()
		}
	}

	// Initialize compose engine for OpenShell sandbox operations
	if cfg.Remote.Backend == "openshell" {
		composeEngine, err := aimuxcompose.New(aimuxcompose.Options{
			Gateway:  cfg.Remote.Gateway,
			Insecure: true,
			Image:    cfg.Remote.Image,
		})
		if err != nil {
			debuglog.Log("compose: failed to initialize OpenShell engine: %v", err)
		} else {
			app.composeEngine = composeEngine
		}
	}

	return app
}

func (a App) Init() tea.Cmd {
	return tea.Batch(
		a.discoverUnlessRunning,
		a.discoverTeams,
		a.tick(),
	)
}

// newLocalActivity is the TUI's session state service: every enabled
// provider's live sessions, the hook markers under home, and the hooks'
// settings file for the "Permission alerts need ..." hint.
// profileDir is where the owner's profiles are: AIMUX_PROFILE_DIR, else ~/.config/aimux/profiles.
func profileDir(home string) string {
	if d := os.Getenv("AIMUX_PROFILE_DIR"); d != "" {
		return d
	}
	return filepath.Join(home, ".config", "aimux", "profiles")
}

func newLocalActivity(providers []provider.Provider, home string) *controller.LocalActivity {
	l := controller.NewLocalActivity(provider.LiveOf(providers, discovery.LiveTTL), waiting.Dir(home))
	if home != "" {
		l.HooksSettings = filepath.Join(home, ".claude", "settings.json")
	}
	return l
}

func (a App) tick() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// discoverUnlessRunning is discoverInstances for the timer: it returns nil
// (no message) when the previous timed discovery has not finished.
func (a App) discoverUnlessRunning() tea.Msg {
	if a.refreshing != nil {
		if !a.refreshing.CompareAndSwap(false, true) {
			return nil
		}
		defer a.refreshing.Store(false)
	}
	return a.discoverInstances()
}

func (a App) discoverInstances() tea.Msg {
	instances, _ := a.orchestrator.Discover()
	a.activity.Apply(instances) // needs you / working / idle, as the phone shows them
	a.profiles.Apply(instances) // the profile a session was started from, read here, off the UI thread
	a.spend.Apply(instances)    // the session's cost from the priced ledger, where the ledger holds it
	a.activity.HooksInstalled() // re-reads the settings here, off the UI thread, when due
	files := make([]string, 0, len(instances))
	for _, in := range instances {
		files = append(files, in.SessionFile)
	}
	history.WarmTitles(files) // the preview's title, parsed here rather than in View
	return instancesMsg(instances)
}

func (a App) checkOpenShellStatus() tea.Msg {
	out, err := exec.Command("openshell", "status").CombinedOutput()
	if err != nil {
		return openshellStatusMsg{connected: false}
	}
	return openshellStatusMsg{connected: strings.Contains(strings.ToLower(string(out)), "connected")}
}

func (a App) discoverTeams() tea.Msg {
	teams, _ := team.ListTeamsDefault()
	return teamsMsg(teams)
}

// Update handles msg, then keeps the preview pane on the selected agent:
// any message may move the selection (keys, a refresh re-sorting the list).
// The preview's conversation loads in a command, never here or in View.
func (a App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if loaded, ok := msg.(views.PreviewLoadedMsg); ok {
		if a.previewPane != nil {
			a.previewPane.ApplyLoaded(loaded)
		}
		return a, nil
	}
	m, cmd := a.update(msg)
	app, ok := m.(App)
	if !ok {
		return m, cmd
	}
	if rescan := app.rescanSessionsAfter(msg); rescan != nil {
		cmd = tea.Batch(cmd, rescan)
	}
	if app.currentView != viewAgents || app.previewPane == nil || app.agentsView == nil {
		return app, cmd
	}
	cmds := []tea.Cmd{cmd, app.syncPreview()}
	if _, refresh := msg.(instancesMsg); refresh {
		cmds = append(cmds, app.previewPane.Reload()) // nil when unchanged or already loading
	}
	return app, tea.Batch(cmds...)
}

func (a App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = msg.Width
		a.height = msg.Height
		a.resizeViews()
		// Resize split panes if active
		if a.splitMode {
			leftW := a.width * 40 / 100
			rightW := a.width - leftW - 1
			if a.splitTrace != nil {
				a.splitTrace.SetSize(leftW, a.height-3)
			}
			a.sessionView.SetSize(rightW, a.height)
		}
		return a, nil

	case waterfallMsg:
		// An answer for a session the owner has left is dropped, and so is one read before the one on the screen.
		if msg.session == a.waterfallOf && !msg.at.Before(a.waterfallAt) {
			a.waterfallAt = msg.at
			if msg.err != "" {
				a.waterfallView.SetError(msg.err)
			} else {
				a.waterfallView.SetWaterfall(msg.act)
			}
		}
		return a, nil

	case tickMsg:
		cmds := []tea.Cmd{a.discoverUnlessRunning, a.tick()}
		if a.currentView == viewWaterfall && a.waterfallOf != "" {
			cmds = append(cmds, a.readWaterfall(a.waterfallOf)) // a running session's timeline follows it
		}
		if a.cfg.Remote.Backend == "openshell" {
			cmds = append(cmds, a.checkOpenShellStatus)
		}
		if a.jobsDue(time.Now()) {
			m, read := a.readJobs()
			a = m.(App)
			cmds = append(cmds, read)
		}
		if a.currentView == viewTasks { // the queue changes while a runner works
			a.queueSeq++
			detail := a.readQueueDetail(a.tasksView.SelectedQueueID()) // numbers the read on a, before a is returned
			cmds = append(cmds, a.readQueue(a.queueSeq), detail)
		}
		return a, tea.Batch(cmds...)

	case openshellStatusMsg:
		if msg.connected {
			a.headerView.SetOpenShellStatus("connected")
		} else {
			a.headerView.SetOpenShellStatus("disconnected")
		}
		return a, nil

	case instancesMsg:
		a.instances = controller.FilterHidden([]agent.Agent(msg), a.hiddenAgents)

		// Merge pending launched agents that discovery hasn't found yet.
		// Match by TMuxSession OR SandboxName. When a discovered agent
		// matches by SandboxName but lacks TMuxSession, copy it from
		// the pending agent so re-entry works without creating a new session.
		for key, pending := range a.pendingAgents {
			found := false
			for i, discovered := range a.instances {
				matchTmux := discovered.TMuxSession != "" && discovered.TMuxSession == pending.TMuxSession
				matchSandbox := discovered.SandboxName != "" && discovered.SandboxName == pending.SandboxName
				if matchTmux || matchSandbox {
					if discovered.TMuxSession == "" && pending.TMuxSession != "" {
						a.instances[i].TMuxSession = pending.TMuxSession
					}
					if discovered.SessionID == "" && pending.SessionID != "" {
						a.instances[i].SessionID = pending.SessionID
					}
					found = true
					break
				}
			}
			if found {
				delete(a.pendingAgents, key)
			} else {
				a.instances = append(a.instances, pending)
			}
		}

		// Clean up orphaned aimux tmux sessions (from crashed aimux instances)
		liveTmux := make(map[string]bool)
		for _, ag := range a.instances {
			if ag.TMuxSession != "" {
				liveTmux[ag.TMuxSession] = true
			}
		}
		if a.tmuxCleanup != nil {
			a.tmuxCleanup(liveTmux)
		}

		// Auto-archive idle agents past the configured threshold.
		threshold := a.cfg.ArchiveThreshold()
		if threshold > 0 && !a.showArchived {
			active, archived := controller.PartitionByArchive(a.instances, threshold)
			a.instances = active
			a.archivedCount = len(archived)
		} else {
			a.archivedCount = 0
		}

		// Every refresh: discovery replaced a.instances above, so the subagent
		// rows from telemetry must be added again or they blink out.
		a.instances = correlator.EnrichFromOTEL(a.instances, a.otelStore)

		// Evaluate configurable badges for each agent.
		controller.ApplyBadges(a.instances, a.cfg.Badges)

		// Save cache on discovery refresh. Copy first: msg shares its backing
		// array with a.instances, which SetAgents sorts in place below.
		if a.cachePath != "" {
			snapshot := append([]agent.Agent(nil), msg...)
			path := a.cachePath
			go func() {
				if err := cache.Save(path, snapshot); err != nil {
					debuglog.Log("cache save failed: %v", err)
				}
			}()
		}
		a.staleAgents = make(map[int]bool)
		a.agentsView.SetStalePIDs(a.staleAgents)

		now := time.Now()
		// Status transitions are keyed by PID, so in-process subagent rows
		// (PID 0) stay out: they would pass for another PID-less agent.
		tracked := withoutVirtualSubagents(a.instances)
		// Detect state transitions, fire notifications, and ring bell
		for _, inst := range tracked {
			prev, known := a.prevStatuses[inst.PID]
			if known && prev != inst.Status {
				// Track Active → Idle transitions (agent finished)
				if prev == agent.StatusActive && inst.Status == agent.StatusIdle {
					a.doneTimestamps[inst.PID] = now
				}

				// Fire notifications
				if !a.silenced && a.cfg.Notifications.Enabled {
					a.maybeNotify(inst)
				}

				// Ring terminal bell for attention events
				shouldBell := false
				switch {
				case prev == agent.StatusActive && inst.Status == agent.StatusWaitingPermission:
					shouldBell = true
				case prev == agent.StatusActive && inst.Status == agent.StatusIdle:
					shouldBell = true
				case inst.Status == agent.StatusError && prev != agent.StatusError:
					shouldBell = true
				}
				if shouldBell && !a.silenced && a.cfg.Notifications.Bell {
					fmt.Print("\a")
				}
			}
		}

		// Update previous statuses
		a.prevStatuses = make(map[int]agent.Status, len(tracked))
		for _, inst := range tracked {
			a.prevStatuses[inst.PID] = inst.Status
		}

		// Calculate attention count: waiting + recently done (last 60s)
		attention := 0
		for _, inst := range a.instances {
			if inst.Status == agent.StatusWaitingPermission {
				attention++
			}
		}
		// Add recently-done agents (within 60 seconds)
		for pid, doneAt := range a.doneTimestamps {
			if now.Sub(doneAt) < 60*time.Second {
				attention++
			} else {
				delete(a.doneTimestamps, pid)
			}
		}
		a.headerView.SetAttentionCount(attention)

		a.agentsView.SetAgents(a.instances)
		a.sessionsView.SetActivity(controller.ActivityBySession(a.instances))
		hooksMissing := !a.activity.HooksInstalled() // cached; discoverInstances refreshed it
		a.headerView.SetHooksMissing(hooksMissing)
		a.helpView.SetHooksMissing(hooksMissing)
		starredMap := make(map[string]bool)
		for _, ag := range a.instances {
			if ag.SessionFile != "" {
				meta := history.LoadMeta(ag.SessionFile)
				if meta.Starred {
					starredMap[ag.SessionFile] = true
				}
			}
		}
		a.agentsView.SetStarredFiles(starredMap)
		// The header counts sessions: a subagent row from telemetry has no live
		// status of its own and would keep a finished session "working".
		a.headerView.SetAgents(withoutVirtualSubagents(a.instances))
		a.headerView.SetSilenced(a.silenced)
		a.costsView.SetAgents(a.instances)

		// Environment health checks dispatched as async commands.

		// Refresh tasks only when viewing the tasks tab
		if a.currentView == viewTasks {
			a.refreshTasks()
		}
		if a.currentView == viewLogs && a.logsView != nil {
			a.logsView.Reload()
		}
		// The preview pane reloads in Update, off the UI goroutine.
		// Clear stale status hints on tick (unless sticky)
		if !a.stickyHint {
			a.statusHint = ""
		}

		// Refresh live trace in split/zoomed mode
		if a.zoomed && a.splitTrace != nil {
			// Keep trying to discover the session file until found.
			// New sessions start with empty filePath (OTEL fills the gap),
			// then switch to file parsing once the session file is created.
			if a.splitTrace.FilePath() == "" && a.sessionView != nil && a.sessionView.Agent() != nil {
				ag := a.sessionView.Agent()
				if p := a.providerFor(ag.ProviderName); p != nil {
					if sf := p.FindSessionFile(*ag); sf != "" {
						// For :new launches, only accept files created after launch
						// to avoid showing traces from previous sessions in the same dir.
						if !a.splitLaunchTime.IsZero() {
							if info, err := os.Stat(sf); err == nil && info.ModTime().Before(a.splitLaunchTime) {
								sf = "" // stale file, skip
							}
						}
						if sf != "" {
							a.splitTrace.SetFilePath(sf)
							if a.activeTailer == nil {
								a.activeTailer = startTraceTailer(sf, a.traceRefresh)
							}
							a.splitTrace.Reload()
							if a.activeTailer != nil {
								return a, tea.Batch(a.waitForTraceRefresh())
							}
						}
					}
				}
			}
			a.splitTrace.Reload()
		}
		return a, nil

	case systemHealthMsg:
		a.systemView.SetHealth(provider.SystemHealth(msg))
		return a, nil

	case queueBoardMsg:
		return a.applyQueue(msg)

	case queueDetailMsg:
		return a.applyDetail(msg)

	case taskDiffMsg:
		return a.openTaskDiff(msg)

	case taskActionMsg:
		return a.taskActionDone(msg)

	case taskPatchMsg:
		return a.openTaskPatch(msg)

	case jobsMsg:
		if msg.seq == a.jobsSeq {
			a.jobsReading = false
			a.showJobs(msg)
		}
		return a, nil
	case jobActedMsg:
		return a.jobActed(msg)
	case jobLogMsg:
		if msg.seq == a.jobLogSeq {
			a.jobsView.SetLog(msg.name, msg.log, msg.err)
		}
		return a, nil
	case profilesMsg:
		a.profilesView.SetProfiles(msg)
		return a, nil
	case systemActionPreviewMsg:
		return a.showSystemActionPreview(msg)
	case systemActionDoneMsg:
		return a.showSystemActionDone(msg)
	case evalsPatternsMsg, evalsCorrectionsMsg, evalsTypesMsg, evalsReviewedMsg, evalsContextMsg, evalsFixPageMsg, evalsFixDoneMsg, evalsProposedMsg:
		return a.evalsMessage(msg)
	case systemMsg:
		// Two reads can be in flight; the one taken earlier never replaces the one taken later.
		if snap := controller.SystemSnapshot(msg); !snap.At.Before(a.systemView.ReadAt()) {
			a.systemView.SetSnapshot(snap)
			a.statusHint = ""
		}
		return a, nil

	case teamsMsg:
		a.teams = []team.TeamConfig(msg)
		a.teamsView.SetTeams(a.teams)
		return a, nil

	case traceRefreshMsg:
		if a.splitMode && a.splitTrace != nil {
			a.splitTrace.Reload()
		}
		if a.activeTailer != nil {
			return a, a.waitForTraceRefresh()
		}
		return a, nil

	case sessionFilePollMsg:
		if !a.splitMode || a.splitTrace == nil || a.splitTrace.FilePath() != "" {
			return a, nil
		}
		if time.Now().After(msg.deadline) {
			return a, nil
		}
		if a.sessionView != nil && a.sessionView.Agent() != nil {
			ag := a.sessionView.Agent()
			if p := a.providerFor(ag.ProviderName); p != nil {
				if sf := p.FindSessionFile(*ag); sf != "" {
					if !a.splitLaunchTime.IsZero() {
						if info, err := os.Stat(sf); err == nil && info.ModTime().Before(a.splitLaunchTime) {
							sf = ""
						}
					}
					if sf != "" {
						a.splitTrace.SetFilePath(sf)
						if a.activeTailer == nil {
							a.activeTailer = startTraceTailer(sf, a.traceRefresh)
						}
						a.splitTrace.Reload()
						if a.activeTailer != nil {
							return a, a.waitForTraceRefresh()
						}
						return a, nil
					}
				}
			}
		}
		return a, a.pollSessionFile(msg.deadline)

	case views.LaunchResumeMsg:
		a.launcherActive = false
		a.launcherView = nil
		// The owner's default mode, unless the session was started from a profile that does not take it.
		return a.resumeUnlessHeld(msg.SessionID, msg.Dir, msg.FilePath, a.profiles.DefaultMode(msg.SessionID, a.cfg.DefaultMode), time.Time{})
	case views.LaunchMsg:
		a.profileCheckSeq++ // any newer launch discards a sandbox profile's pending check
		a.launcherActive = false
		a.launcherView = nil
		p := a.providerFor(msg.Provider)
		if p == nil {
			a.statusHint = fmt.Sprintf("Launch failed: unknown provider %q", msg.Provider)
			return a, nil
		}

		// Resolve runtime from environment when set
		runtime := msg.Runtime
		if msg.Environment != "" {
			if envCfg, ok := a.cfg.Environments[msg.Environment]; ok {
				runtime = controller.ResolveLaunchRuntime(envCfg)
			} else {
				a.statusHint = fmt.Sprintf("Launch failed: unknown environment %q", msg.Environment)
				return a, nil
			}
		}

		// A profile with an openshell environment starts a session in a sandbox of its own (openProfileSession).
		if msg.Profile != "" && a.cfg.Environments[msg.Environment].Type == "openshell" {
			return a.openProfileSession(msg)
		}
		// With the entrance on, a sandbox started without a profile (with credentials of its own) is refused.
		if msg.Profile == "" && a.cfg.Environments[msg.Environment].Type == "openshell" && a.sandboxEntrance != nil && a.sandboxEntrance() {
			a.statusHint = "Launch refused: the sandbox entrance is on, so choose a sandbox profile (research) in the Profile row"
			return a, nil
		}
		// Any other profile here is one that runs on this machine: chosen with any other runtime, the launch is
		// refused before anything is started, never started without it.
		if msg.Profile != "" && runtime != "" && runtime != "local" {
			a.statusHint = fmt.Sprintf("Launch failed: profile %s runs on this machine, and the runtime chosen is %s", msg.Profile, runtime)
			return a, nil
		}

		// Remote path: async launch with TUI-specific loading state
		if runtime == "remote" {
			if a.composeEngine == nil {
				a.statusHint = "Remote launch requires OpenShell backend — check config remote.backend and gateway"
				return a, nil
			}
			otelEndpoint := fmt.Sprintf("http://localhost:%d", a.cfg.OTELReceiverPort())
			a.splitMode = true
			a.zoomed = true
			a.splitLoading = true
			a.layout.SetZoomed(true)
			a.statusHint = fmt.Sprintf("Launching %s remotely...", msg.Provider)

			sOpts := aimuxcompose.LaunchOpts{
				Image:        a.cfg.Remote.Image,
				OTELEndpoint: otelEndpoint,
			}
			provider, dir, model := msg.Provider, msg.Dir, msg.Model
			return a, func() tea.Msg {
				result, err := a.composeEngine.LaunchInSandbox(provider, dir, sOpts)
				return remoteLaunchResultMsg{
					provider: provider, dir: dir, model: model,
					result: result, err: err,
				}
			}
		}

		// Local/container: build spec via shared controller, execute
		otelEndpoint := ""
		if msg.OTELEnabled && a.cfg.OTELReceiver.Enabled {
			otelEndpoint = fmt.Sprintf("http://localhost:%d", a.cfg.OTELReceiverPort())
		}
		cOpts := spawn.ContainerOpts{}
		if runtime == "container" {
			for _, rt := range a.cfg.Runtimes {
				if rt.Type == "container" {
					cOpts.Engine = rt.Engine
					cOpts.Image = rt.Image
					break
				}
			}
		}
		// What a launch on this machine starts from: the profile chosen, or none. The same plan, refusals and
		// record as aimux spawn (controller.PlanHostSpawn).
		var plan controller.HostLaunch
		if runtime == "" || runtime == "local" {
			home, _ := os.UserHomeDir()
			var planErr error
			plan, planErr = controller.PlanHostSpawn(msg.Profile, msg.Provider, msg.Model, controller.LaunchedByTUI,
				func(name string) (profile.Manifest, error) {
					user, _ := profile.LoadDir(profileDir(home))
					return profile.Resolve(name, user)
				}, uuid.NewString)
			if planErr != nil {
				a.statusHint = fmt.Sprintf("Launch failed: %v", planErr)
				return a, nil
			}
			if plan.Profile != "" {
				msg.Model = plan.Model
				if msg.Dir == "" {
					msg.Dir = plan.Dir
				}
			}
		}
		// Permissions the owner did not set are the default, and the default follows the profile as it is now:
		// a global default does not reach a profile that starts clean, whatever the launcher showed.
		if !msg.ModeChosen && plan.Profile != "" && !plan.OwnerDefaults {
			msg.Mode = ""
		}
		spec, specErr := controller.CheckedLaunchSpec(p, controller.LaunchRequest{
			Dir:            msg.Dir,
			Model:          msg.Model,
			Mode:           msg.Mode,
			ExtraArgs:      plan.Args,
			Shell:          msg.Shell,
			SessionManager: msg.SessionManager,
			OTELEnabled:    msg.OTELEnabled,
			OTELEndpoint:   otelEndpoint,
			Runtime:        runtime,
			ContainerOpts:  cOpts,
		})
		if specErr != nil {
			a.statusHint = fmt.Sprintf("Launch failed: %v", specErr)
			return a, nil
		}
		if spec.Shell == "/bin/sh" && a.cfg.ResolveShell() != "" {
			spec.Shell = a.cfg.ResolveShell()
		}
		// A profile that leaves out the owner's setup is recorded before it starts, or not started: the resume
		// check knows it by that line alone.
		home, homeErr := os.UserHomeDir() // none: a clean launch is refused, any other is not recorded
		ledgerDir := filepath.Join(home, ".aimux", "ledger")
		recordedFirst, recErr := controller.RecordBeforeStart(ledgerDir, plan, time.Now())
		if recErr != nil {
			a.statusHint = recErr.Error()
			return a, nil
		}
		if _, err := controller.ExecuteLocalLaunch(spec); err != nil {
			a.statusHint = fmt.Sprintf("Launch failed: %v", err)
			return a, nil
		}
		// Any other launch is recorded as started by aimux after it starts: a ledger that cannot be written never fails it.
		if !recordedFirst && homeErr == nil {
			if err := controller.RecordLaunch(ledgerDir, plan, time.Now()); err != nil {
				debuglog.Log("launch not recorded in the ledger: %v", err)
			}
		}

		envName := msg.Environment
		if envName == "" {
			envName = runtime
		}
		if _, err := a.sessionMgr.CreateSession(msg.Provider, envName, msg.Dir, msg.Model, ""); err != nil {
			debuglog.Log("session create failed: %v", err)
		}
		name := filepath.Base(msg.Dir)

		// Immediately open split view (both local and container use tmux)
		if runtime == "local" || runtime == "container" {
			tmuxName := spawn.TmuxSessionName(msg.Provider, msg.Dir)

			// Size the session view
			rightW := a.width * 60 / 100
			a.sessionView.SetSize(rightW, a.height)

			contentH := a.height - 2
			if contentH < 1 {
				contentH = 24
			}
			contentW := rightW
			if contentW < 1 {
				contentW = 80
			}

			backend, err := terminal.AttachTmux(tmuxName, contentW, contentH)
			if err != nil {
				a.statusHint = fmt.Sprintf("Launched %s in %s but mirror failed: %v", msg.Provider, name, err)
				return a, nil
			}

			newAgent := &agent.Agent{
				Name:         name,
				ProviderName: msg.Provider,
				WorkingDir:   msg.Dir,
				TMuxSession:  tmuxName,
				Status:       agent.StatusActive,
				Model:        msg.Model,
				StartTime:    time.Now(),
				LastActivity: time.Now(),
				GroupCount:   1,
				GroupPIDs:    []int{},
			}

			// Track as pending so it survives instancesMsg replacements
			// until discovery finds the real process.
			a.pendingAgents[tmuxName] = *newAgent
			a.instances = append(a.instances, *newAgent)
			a.agentsView.SetAgents(a.instances)

			teaCmd, err := a.sessionView.Open(newAgent, backend)
			if err != nil {
				runtimeLabel := runtime
				if msg.Environment != "" {
					runtimeLabel = msg.Environment
				}
				a.statusHint = fmt.Sprintf("Launched %s in %s (%s)", msg.Provider, name, runtimeLabel)
				return a, nil
			}

			// Create trace pane -- always start empty for new sessions.
			// The tick handler will discover the session file once the agent
			// creates one. Don't use FindSessionFile here because it would
			// pick up an old session file from a previous run in the same dir.
			leftW := a.width - rightW - 1
			sessionFile := ""

			// Set launch time and eval context BEFORE creating parser,
			// since the parser closure captures a copy of App
			a.splitLaunchTime = time.Now()
			a.evalSessionID = newAgent.SessionID
			if a.evalSessionID == "" {
				a.evalSessionID = tmuxName
			}

			a.splitTrace = views.NewLogsView(0, sessionFile, a.parserForProvider(p))
			a.splitTrace.SetSize(leftW, a.height-1)

			a.zoomed = true
			a.splitMode = true
			a.splitFocus = "session"
			a.splitLoading = true
			a.layout.SetZoomed(true)
			a.statusHint = fmt.Sprintf("Launched %s in %s", msg.Provider, name)
			pollDeadline := time.Now().Add(10 * time.Second)
			return a, tea.Batch(teaCmd, a.pollSessionFile(pollDeadline))
		}

		runtimeLabel := runtime
		if msg.Environment != "" {
			runtimeLabel = msg.Environment
		}
		a.statusHint = fmt.Sprintf("Launched %s in %s (%s)", msg.Provider, name, runtimeLabel)
		return a, nil

	case views.LaunchCancelMsg:
		a.launcherActive = false
		a.launcherView = nil
		a.statusHint = "Launch cancelled"
		return a, nil

	case views.PTYOutputMsg:
		if a.splitLoading {
			a.splitLoading = false
		}
		if a.sessionView != nil {
			cmd := a.sessionView.HandleOutput(msg.Data)
			return a, cmd
		}
		return a, nil

	case views.PTYExitMsg:
		debuglog.Log("tui: PTYExitMsg received — exiting zoom")
		a.stopActiveTailer()
		a.zoomed = false
		a.splitMode = false
		a.splitTrace = nil
		a.splitLoading = false
		a.layout.SetZoomed(false)
		if a.sessionView != nil {
			agentName := ""
			if ag := a.sessionView.Agent(); ag != nil {
				agentName = ag.ShortProject()
			}
			a.sessionView.Close()
			a.statusHint = fmt.Sprintf("Session ended: %s", agentName)
			a.stickyHint = true
		}
		return a, nil

	case views.SessionTogglePermsMsg:
		if a.sessionView == nil || !a.sessionView.Active() {
			return a, nil
		}
		ag := a.sessionView.Agent()
		if ag != nil && ag.Location == "remote" { // the toggle restarts the session here, where its transcript is not
			a.statusHint = "Cannot toggle: the permission toggle works for sessions on this machine only"
			return a, nil
		}
		if ag == nil || ag.SessionID == "" {
			a.statusHint = "Cannot toggle: no session ID"
			return a, nil
		}
		if refusal := a.resumeRefusal(ag.SessionID); refusal != "" { // before closing: a refused restart keeps the session
			a.statusHint = refusal
			return a, nil
		}
		newMode := controller.ToggleBypass(a.sessionView.PermMode())
		a.sessionView.Close()
		sessionFile := ""
		if a.splitTrace != nil {
			sessionFile = a.splitTrace.FilePath()
		}
		return a.resumeSession(ag.SessionID, ag.WorkingDir, sessionFile, newMode)

	case views.SessionToggleScopeMsg:
		dir := ""
		if !msg.ShowAll {
			dir = a.sessionsView.CurrentDir()
		}
		return a, a.loadSessions(dir)
	case sessionsLoadedMsg:
		a.applySessions(msg)
		return a, nil
	case views.SessionAnnotateMsg:
		// Persist session-level annotation
		a.statusHint = fmt.Sprintf("Session: [%s]", strings.ToUpper(msg.Annotation))
		if msg.Annotation == "" {
			a.statusHint = "Session: annotation removed"
		}
		if err := controller.SetAnnotation(msg.Session.FilePath, msg.Annotation); err != nil {
			a.statusHint = fmt.Sprintf("Session: save failed: %v", err)
		}
	case views.SessionStarMsg:
		a.cachedSessions = nil
		if msg.Starred {
			a.statusHint = "Session pinned ★"
		} else {
			a.statusHint = "Session unpinned"
		}
		if err := controller.SetStarred(msg.Session.FilePath, msg.Starred); err != nil {
			a.statusHint = fmt.Sprintf("Session: save failed: %v", err)
		}
	case views.SessionTagMsg:
		a.statusHint = fmt.Sprintf("Session: tags updated (%d)", len(msg.Tags))
		if err := controller.SetTags(msg.Session.FilePath, msg.Tags); err != nil {
			a.statusHint = fmt.Sprintf("Session: save failed: %v", err)
		}
	case views.SessionGenerateTitlesMsg:
		a.statusHint = "Generating titles..."
		return a, func() tea.Msg {
			cfg := history.TitleConfig{
				Enabled: true,
				Model:   a.cfg.Sessions.TitleModel,
				APIKey:  a.cfg.Sessions.APIKey,
				Output:  io.Discard,
			}
			sessions, _ := history.Discover(history.DiscoverOpts{}, "")
			count, err := history.GenerateTitles(sessions, cfg)
			return views.SessionTitlesGeneratedMsg{Count: count, Err: err}
		}
	case views.SessionTitlesGeneratedMsg:
		a.sessionsView.SetGeneratingTitles(false)
		a.starredView.SetGeneratingTitles(false)
		if msg.Err != nil {
			a.statusHint = fmt.Sprintf("Generated %d titles (stopped: %v)", msg.Count, msg.Err)
		} else {
			a.statusHint = fmt.Sprintf("Generated %d titles", msg.Count)
		}
		a.cachedSessions = nil
		sessions, _ := history.Discover(history.DiscoverOpts{}, "")
		a.sessionsLoadSeq++ // a scan still running predates these titles
		a.sessionsLoadPending = false
		a.cachedSessions = sessions
		a.sessionsView.SetSessions(sessions)
	case views.SessionDeleteMsg:
		if err := controller.DeleteSession(msg.Session); err != nil {
			a.statusHint = fmt.Sprintf("Delete failed: %v", err)
		} else {
			a.statusHint = "Session deleted"
		}
	case views.SessionBulkDeleteMsg:
		deleted, _ := controller.BulkDeleteSessions(msg.Sessions)
		a.statusHint = fmt.Sprintf("Deleted %d sessions", deleted)
	case views.SessionNoteMsg:
		a.statusHint = "Session: note saved"
		if err := controller.SetNote(msg.Session.FilePath, msg.Note); err != nil {
			a.statusHint = fmt.Sprintf("Session: save failed: %v", err)
		}
	case views.SessionROIMsg:
		if msg.Multiplier > 0 {
			a.statusHint = fmt.Sprintf("Session: ROI set to %.1fx", msg.Multiplier)
		} else {
			a.statusHint = "Session: ROI cleared"
		}
		if err := controller.SetROI(msg.Session.FilePath, msg.Multiplier, msg.TaskType); err != nil {
			a.statusHint = fmt.Sprintf("Session: save failed: %v", err)
		}
	case views.SessionContentSearchResultMsg:
		a.sessionsView.HandleContentSearchResult(msg)
		count := len(msg.Matches)
		if count == 0 {
			a.statusHint = fmt.Sprintf("No sessions match '%s'", msg.Query)
		} else {
			a.statusHint = fmt.Sprintf("Found %d sessions matching '%s'", count, msg.Query)
		}
		return a, nil
	case views.SessionResumeMsg:
		debuglog.Log("tui: SessionResumeMsg received: id=%q dir=%q file=%q mode=%q", msg.SessionID, msg.WorkingDir, msg.FilePath, msg.Mode)
		if msg.SessionID == "" {
			a.statusHint = "No session ID to resume"
			return a, nil
		}
		mode := msg.Mode
		// A mode the owner set in the view is used as it is. The view's starting mode is the owner's default,
		// which a session started from a profile that does not take the default resumes without.
		if !msg.ModeChosen {
			mode = controller.ResolveMode("", a.profiles.DefaultMode(msg.SessionID, a.cfg.DefaultMode))
		}
		return a.resumeUnlessHeld(msg.SessionID, msg.WorkingDir, msg.FilePath, mode, msg.LastActive)
	case views.AnnotationMsg:
		// Persist annotation to disk and update views
		if a.evalStore != nil {
			if msg.Label == "" {
				_ = a.evalStore.Remove(msg.Turn)
				a.statusHint = fmt.Sprintf("Turn %d: annotation removed", msg.Turn)
			} else {
				_ = a.evalStore.Save(evaluation.Annotation{
					Turn:      msg.Turn,
					Label:     msg.Label,
					Note:      msg.Note,
					Timestamp: time.Now(),
				})
				hint := fmt.Sprintf("Turn %d: [%s]", msg.Turn, strings.ToUpper(msg.Label))
				if msg.Note != "" {
					hint += fmt.Sprintf(" \"%s\"", msg.Note)
				}
				hint += "  a:cycle  N:note  :export  :export-otel"
				a.statusHint = hint
			}
		}
		// Sync annotation state to whichever trace view is active
		if a.splitTrace != nil {
			annots := a.splitTrace.Annotations()
			notes := a.splitTrace.Notes()
			if msg.Label == "" {
				delete(annots, msg.Turn)
				delete(notes, msg.Turn)
			} else {
				annots[msg.Turn] = msg.Label
				if msg.Note != "" {
					notes[msg.Turn] = msg.Note
				}
			}
		}
		return a, nil

	case tea.MouseMsg:
		// Intercept mouse wheel for scrolling in zoomed session view
		if a.zoomed && a.sessionView != nil && a.sessionView.Active() {
			if tv := a.sessionView.TermView(); tv != nil {
				switch msg.Button {
				case tea.MouseButtonWheelUp:
					tv.ScrollUp(1)
					return a, nil
				case tea.MouseButtonWheelDown:
					tv.ScrollDown(1)
					return a, nil
				}
			}
		}
		return a, nil

	case focusResultMsg:
		a.statusHint = msg.hint
		return a, nil

	case profileCheckedMsg:
		if msg.seq != a.profileCheckSeq || a.sessionView.Active() {
			return a, nil // superseded by a newer launch, or another session took the pane meanwhile
		}
		if msg.err != nil {
			a.statusHint = fmt.Sprintf("Cannot start a %s sandbox session: %v", msg.launch.Profile, msg.err)
			a.stickyHint = true // kept until a key, past the next refresh
			return a, nil
		}
		return a.openCheckedProfileSession(msg.launch)

	case remoteLaunchResultMsg:
		if msg.err != nil {
			debuglog.Log("remote launch FAILED: %v", msg.err)
			a.splitLoading = false
			a.splitMode = false
			a.zoomed = false
			a.layout.SetZoomed(false)
			a.statusHint = fmt.Sprintf("Remote launch failed: %v", msg.err)
			return a, nil
		}

		result := msg.result
		debuglog.Log("remote launch OK: sandbox=%s otel=%s", result.SandboxName, result.OTELSessionID)

		name := filepath.Base(msg.dir)
		rightW := a.width * 60 / 100
		a.sessionView.SetSize(rightW, a.height)

		contentH := a.height - 2
		if contentH < 1 {
			contentH = 24
		}
		contentW := rightW
		if contentW < 1 {
			contentW = 80
		}

		// Establish the interactive terminal by running "openshell sandbox
		// connect" in a real PTY (no tmux). Gateway is resolved by the
		// openshell CLI's own config, matching how create/delete work.
		backend, err := terminal.NewOpenShellExec(result.SandboxName, "", false, contentW, contentH)
		if err != nil {
			debuglog.Log("remote launch: openshell connect FAILED for %s: %v", result.SandboxName, err)
			a.splitLoading = false
			a.statusHint = fmt.Sprintf("Launched %s in %s but connect failed: %v", msg.provider, name, err)
			return a, nil
		}

		newAgent := &agent.Agent{
			Name:         name,
			ProviderName: msg.provider,
			WorkingDir:   msg.dir,
			SessionID:    result.OTELSessionID,
			Status:       agent.StatusActive,
			Model:        msg.model,
			StartTime:    time.Now(),
			LastActivity: time.Now(),
			GroupCount:   1,
			GroupPIDs:    []int{},
			Location:     "remote",
			SandboxName:  result.SandboxName,
		}

		a.pendingAgents[result.SandboxName] = *newAgent
		a.remoteSessionIDs.PutMeta(result.SandboxName, controller.LaunchMeta{
			SessionID: result.OTELSessionID,
			Provider:  msg.provider,
			Dir:       msg.dir,
		})
		if _, err := a.sessionMgr.CreateSession(msg.provider, "remote", msg.dir, msg.model, result.SandboxName); err != nil {
			debuglog.Log("session create failed: %v", err)
		}
		a.instances = append(a.instances, *newAgent)
		a.agentsView.SetAgents(a.instances)

		teaCmd, err := a.sessionView.Open(newAgent, backend)
		if err != nil {
			a.statusHint = fmt.Sprintf("Launched %s remotely in %s", msg.provider, name)
			return a, nil
		}

		// Auto-start the agent inside the sandbox once the shell is ready,
		// pinning the Claude session id to the OTEL session id for trace
		// continuity across reconnects.
		go sendAgentCommand(backend, controller.RemoteAgentCommand(msg.provider, result.OTELSessionID, false))

		leftW := a.width - rightW - 1
		a.splitLaunchTime = time.Now()
		a.evalSessionID = result.OTELSessionID

		remoteParser := a.parserForRemote(result.OTELSessionID, result.SandboxName)
		a.splitTrace = views.NewLogsView(0, "", remoteParser)
		a.splitTrace.SetSize(leftW, a.height-1)

		a.zoomed = true
		a.splitMode = true
		a.splitFocus = "session"
		a.splitLoading = true
		a.layout.SetZoomed(true)
		a.statusHint = fmt.Sprintf("Launched %s remotely in sandbox %s", msg.provider, result.SandboxName)
		return a, teaCmd

	case k8sSessionReadyMsg:
		a.stickyHint = false
		if msg.err != nil {
			a.statusHint = fmt.Sprintf("Remote session failed: %v", msg.err)
			return a, nil
		}
		// Build a synthetic agent for the new pod and attach.
		podAgent := &agent.Agent{
			SessionID:    "pod-" + msg.podName,
			Name:         msg.podName,
			ProviderName: msg.provider,
			WorkingDir:   "k8s://" + msg.namespace + "/" + msg.podName,
			Status:       agent.StatusActive,
			Source:       agent.SourceSDK,
		}
		return a.openK8sSession(podAgent)

	case tea.KeyMsg:
		// Launcher overlay active — route all keys to it
		if a.launcherActive && a.launcherView != nil {
			cmd := a.launcherView.Update(msg)
			return a, cmd
		}
		// Plugin picker overlay
		if a.pluginPickerMode && a.pluginPicker != nil {
			switch msg.String() {
			case "j", "down":
				a.pluginPicker.CursorDown()
			case "k", "up":
				a.pluginPicker.CursorUp()
			case "enter":
				if sel := a.pluginPicker.Selected(); sel != nil {
					return a.openPlugin(*sel)
				}
			case "esc":
				a.pluginPickerMode = false
				a.statusHint = ""
			}
			return a, nil
		}
		// Kill confirmation prompt
		if a.killConfirm {
			return a.handleKillConfirm(msg)
		}
		if a.jobAsked != nil {
			a.stickyHint = false
			return a.answerJobRun(msg.String())
		}
		if a.taskAction != nil {
			a.stickyHint = false
			return a.answerTaskAction(msg)
		}
		// Export menu (e key in split view)
		if a.exportConfirm {
			a.exportConfirm = false
			a.stickyHint = false
			switch msg.String() {
			case "j", "J":
				return a.exportTrace()
			case "o", "O":
				return a.exportOTEL()
			default:
				a.statusHint = ""
				return a, nil
			}
		}
		// Command mode takes priority over zoomed key handling
		// so typing :export works from split view
		if a.commandMode {
			return a.handleCommandInput(msg)
		}
		// When zoomed into a session, intercept only Ctrl+] to zoom out.
		// All other keys are forwarded to the PTY subprocess.
		if a.zoomed && a.sessionView != nil && a.sessionView.Active() {
			return a.handleZoomedKey(msg)
		}
		// A line typed on the fix page (a note, evidence) is the owner's text: it goes to the input before anything
		// logs keys.
		if a.currentView == viewEvals && a.evalsView.Typing() && msg.String() != "esc" {
			return a.fixInputKey(msg)
		}
		debuglog.Log("tui: key %q NOT routed to zoomed handler: zoomed=%v sessionView=%v active=%v",
			msg.String(), a.zoomed, a.sessionView != nil, a.sessionView != nil && a.sessionView.Active())
		// Fallback: if zoomed was set to false but session view is still showing,
		// handle Ctrl+] to force exit.
		if msg.String() == "ctrl+]" || msg.String() == "ctrl+g" {
			debuglog.Log("tui: fallback exit key %q (zoomed=%v)", msg.String(), a.zoomed)
			if a.sessionView != nil && a.sessionView.Active() {
				return a.exitZoom()
			}
		}
		if a.filterMode {
			return a.handleFilterInput(msg)
		}
		return a.handleKey(msg)
	}
	return a, nil
}

// handleZoomedKey processes keys while the session view is zoomed in.
// In split mode: Tab switches focus, Ctrl+g exits, keys go to focused pane.
// In full-screen mode: Ctrl+g/]/\ exits, all other keys go to PTY.
func (a App) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Clear any status hint on keypress
	a.statusHint = ""

	if a.actionBusy > 0 && (msg.String() == "q" || msg.String() == "ctrl+c") {
		a.statusHint = "An action is being applied; quit once it has finished"
		return a, nil
	}
	if a.currentView == viewEvals {
		// Esc closes a type choice, then a pattern or the queue; on the patterns it leaves the view.
		if msg.String() == "esc" && a.evalsView.Back() {
			return a, a.readEvals()
		}
		if m, cmd, handled := a.evalsKey(msg.String()); handled {
			return m, cmd
		}
	}
	switch msg.String() {
	case "q":
		if a.currentView == viewAgents {
			return a, tea.Quit
		}
		return a.navigateBack()
	case ":":
		a.commandMode = true
		a.commandInput.Reset()
		return a, nil
	case "/":
		if a.currentView == viewAgents {
			a.filterMode = true
			a.filterInput.Reset()
			return a, nil
		}
		if a.currentView == viewLogs && a.logsView != nil {
			cmd := a.logsView.Update(msg)
			return a, cmd
		}
		if a.currentView == viewSessions {
			cmd := a.sessionsView.Update(msg)
			return a, cmd
		}
	case "?":
		return a.navigateTo(viewHelp, "Help")
	case "*":
		if a.currentView == viewAgents {
			selected := a.agentsView.Selected()
			if selected != nil && selected.SessionFile != "" {
				starred, err := controller.ToggleStar(selected.SessionFile)
				if err != nil {
					a.statusHint = fmt.Sprintf("Star toggle failed: %v", err)
					return a, nil
				}
				starredMap := make(map[string]bool)
				for _, ag := range a.instances {
					if ag.SessionFile != "" {
						m := history.LoadMeta(ag.SessionFile)
						if m.Starred {
							starredMap[ag.SessionFile] = true
						}
					}
				}
				a.agentsView.SetStarredFiles(starredMap)
				a.cachedSessions = nil
				if starred {
					a.statusHint = "Session pinned ★"
				} else {
					a.statusHint = "Session unpinned"
				}
			}
			return a, nil
		}
		if a.currentView == viewLogs && a.logsView != nil {
			return a.starFromTrace(a.logsView.FilePath())
		}
	case "x":
		if a.currentView == viewAgents {
			return a.promptKill()
		}
	case "t":
		if a.currentView == viewAgents {
			return a.openLogsForSelected()
		}
	case "w":
		if a.currentView == viewAgents {
			return a.openWaterfall(a.agentsView.Selected())
		}
	case "c":
		if a.currentView == viewAgents {
			return a.navigateTo(viewCosts, "Costs")
		}
	case "T":
		if a.currentView == viewAgents {
			return a.openTasks()
		}
	case "L": // J jumps to a session
		if a.currentView == viewAgents {
			return a.openJobs()
		}
	case "B":
		if a.currentView == viewAgents {
			return a.openStarred()
		}
	case "P":
		if a.currentView == viewAgents {
			return a.openPlugins()
		}
	case "S":
		if a.currentView == viewAgents {
			return a.openSessions()
		}
	case "F":
		if a.currentView == viewAgents {
			return a.focusSelectedPane()
		}
	case "C":
		if a.currentView == viewAgents {
			return a.copySessionID()
		}
		if a.currentView == viewSessions && !a.sessionsView.HasActiveInput() { // in its filter, C is text
			return a.copySessionIDFromSessions(a.sessionsView)
		}
		if a.currentView == viewStarred && !a.starredView.HasActiveInput() { // in its filter, C is text
			return a.copySessionIDFromSessions(a.starredView)
		}
		if a.currentView == viewLogs {
			return a.copySessionIDFromTrace()
		}
	case "m":
		if a.currentView == viewAgents {
			a.silenced = !a.silenced
			a.headerView.SetSilenced(a.silenced)
			if a.silenced {
				a.statusHint = "Notifications silenced"
			} else {
				a.statusHint = "Notifications enabled"
			}
			a.stickyHint = false
			return a, nil
		}
	case "o":
		if a.currentView == viewAgents {
			a.showArchived = !a.showArchived
			if a.showArchived {
				a.statusHint = "Showing all agents (including archived)"
			} else {
				a.statusHint = fmt.Sprintf("Hiding %d archived agents", a.archivedCount)
			}
			return a, nil
		}
	case "a":
		if a.currentView == viewAgents {
			// NextAttend walks the agent list; the rows on screen are ordered
			// differently (subagents under their parent), so translate both ways.
			idx := controller.NextAttend(a.instances, a.agentsView.IndexOfSelected(a.instances))
			if idx >= 0 && a.agentsView.SelectAgent(a.instances[idx]) {
				ag := a.instances[idx]
				a.statusHint = fmt.Sprintf("Attend: %s (%s)", ag.ShortProject(), ag.Status)
			} else {
				a.statusHint = "No agents need attention"
			}
			return a, nil
		}
	case "H":
		// Health is a section of the System screen now; the key still works, and :health opens the old screen.
		if a.currentView == viewAgents {
			return a.openSystem()
		}
	case "M":
		if a.currentView == viewAgents {
			return a.openSystem()
		}
	case "E":
		if a.currentView == viewAgents || a.currentView == viewSystem {
			return a.openEvals()
		}
	case "R":
		if a.currentView == viewAgents {
			return a.openProfiles()
		}
	case "d":
		if a.currentView == viewTasks && !a.tasksView.DetailOpen() {
			if id := a.tasksView.SelectedQueueID(); id != "" {
				a.statusHint = "Reading the change…"
				return a, a.readTaskDiff(id)
			}
			a.statusHint = "d shows the change of a task on this machine"
			return a, nil
		}
		if a.currentView == viewAgents && a.previewPane != nil && !a.previewShown() {
			a.statusHint = "The diff opens in the preview, shown from 100 columns wide"
			return a, nil
		}
		if a.currentView == viewAgents && a.previewPane != nil {
			if a.previewPane.IsDiffExpanded() {
				a.previewPane.ToggleDiff()
				a.statusHint = "Diff view closed"
			} else if a.previewPane.IsDiffPickerMode() {
				a.previewPane.ToggleDiff()
				a.statusHint = ""
			} else {
				a.previewPane.ToggleDiff()
				if a.previewPane.IsDiffPickerMode() {
					a.statusHint = "Select file (j/k:navigate, Enter:view, Esc:close)"
				} else {
					a.statusHint = "No git changes"
				}
			}
			return a, nil
		}
	case "esc":
		// On the System view, Esc closes an open action panel first. This comes before clearing the agents filter,
		// which is not on screen here: otherwise Esc would clear the hidden filter and leave an armed confirmation
		// open, so a later y would still apply it. Only the panel moves ahead; going back from a page stays below.
		if a.currentView == viewSystem && a.systemView.Confirm() != nil {
			a.systemView.SetConfirm(nil)
			a.pendingAction = nil
			a.actionSeq++
			return a, nil
		}
		if a.currentView == viewJobs && a.jobsView.Back() { // a log back to the list, before the hidden filter too
			return a, nil
		}
		if a.filterInput.Value() != "" {
			a.filterInput.Reset()
			a.agentsView.SetFilter("")
			return a, nil
		}
		// Let sessions view handle esc for its own input/filter modes
		if a.currentView == viewSessions {
			if a.sessionsView.HasActiveInput() || a.sessionsView.HasActiveFilter() {
				cmd := a.sessionsView.Update(msg)
				return a, cmd
			}
		}
		if a.currentView == viewStarred {
			if a.starredView.HasActiveInput() || a.starredView.HasActiveFilter() {
				cmd := a.starredView.Update(msg)
				return a, cmd
			}
		}
		// On a System page, Esc goes back to the overview.
		if a.currentView == viewSystem && a.systemView.Back() {
			return a, nil
		}
		if a.currentView == viewTasks && a.tasksView.DetailOpen() { // back to the list, not out of the view
			a.tasksView.CloseDetail()
			return a, nil
		}
		if a.currentView == viewTaskDiff { // a file back to the files, the files back to the Tasks view
			if a.taskDiffView.Back() {
				return a, nil
			}
			return a.openTasks()
		}
		// Let logs view handle esc for its own filter/search mode first
		if a.currentView == viewLogs && a.logsView != nil && a.logsView.HasActiveFilter() {
			cmd := a.logsView.Update(msg)
			return a, cmd
		}
		return a.navigateBack()
	case "enter", " ":
		if a.currentView == viewTaskDiff && msg.String() == "enter" {
			if file := a.taskDiffView.Picked(); file != "" {
				a.taskDiffView.Want(file)
				return a, a.readTaskPatch(a.taskDiffView.Diff(), file)
			}
			a.taskDiffView.HandleKey("enter")
			return a, nil
		}
		if a.currentView == viewJobs && msg.String() == "enter" {
			return a.jobsKey("enter")
		}
		if a.currentView == viewTasks && msg.String() == "enter" {
			if !a.tasksView.OpenDetail() && a.tasksView.SelectedQueueID() != "" {
				a.statusHint = "Reading the task; Enter again in a moment"
			}
			return a, nil
		}
		// Enter on the System overview opens the page an item is on, or the session it names
		if a.currentView == viewSystem && msg.String() == "enter" {
			if session := a.systemView.Open(); session != "" {
				return a.openWaterfall(&agent.Agent{Name: session[:min(8, len(session))], SessionID: session})
			}
			return a, nil
		}
		// Enter on a call in the Timeline -> the same moment in the session's trace
		if a.currentView == viewWaterfall && msg.String() == "enter" {
			return a.openTraceAtSelectedCall()
		}
		// Enter in file diff view -> back to file picker
		if a.currentView == viewAgents && a.previewPane != nil && a.previewPane.IsDiffExpanded() {
			a.previewPane.DiffPickerBack()
			a.statusHint = "Select file (j/k:navigate, Enter:view, Esc:close)"
			return a, nil
		}
		// Enter in diff file picker -> select file
		if a.currentView == viewAgents && a.previewPane != nil && a.previewPane.IsDiffPickerMode() {
			a.previewPane.DiffPickerSelect()
			if a.previewPane.IsDiffExpanded() {
				a.statusHint = "File diff (j/k:scroll, Enter/Esc:back, d:close)"
			}
			return a, nil
		}
		// Enter/Space in logs view -> expand/collapse turns
		if a.currentView == viewLogs && a.logsView != nil {
			cmd := a.logsView.Update(msg)
			return a, cmd
		}
		// Enter in sessions view -> resume
		if a.currentView == viewSessions {
			cmd := a.sessionsView.Update(msg)
			return a, cmd
		}
		// Enter on the Starred list -> resume, as on the sessions list (in its filter Enter does nothing, as before)
		if a.currentView == viewStarred && !a.starredView.HasActiveInput() {
			cmd := a.starredView.Update(msg)
			return a, cmd
		}
		return a.handleEnter()
	case "J":
		if a.currentView == viewLogs {
			return a.jumpToSession()
		}
		return a.handleJump()
	case "$":
		if a.currentView == viewLogs && a.logsView != nil {
			a.logsView.ToggleCostPerTurn()
			return a, nil
		}
	}

	// Right panel focused: j/k navigate within current section, boundary crossing switches sections
	if a.currentView == viewAgents && a.previewFocused && a.previewPane != nil {
		switch msg.String() {
		case "j", "down":
			switch a.previewSection {
			case "trace":
				if a.previewPane.TraceIsAtBottom() && a.previewPane.HasDiffChanges() {
					a.previewSection = "diff"
					a.previewPane.ToggleDiff()
					a.statusHint = fmt.Sprintf("Preview [%s] (Tab:back, j/k:scroll)", a.previewSection)
				} else {
					a.previewPane.TraceScrollDown()
				}
			case "diff":
				if a.previewPane.IsDiffPickerMode() {
					a.previewPane.DiffPickerDown()
				} else if a.previewPane.IsDiffExpanded() {
					a.previewPane.ScrollDiff(1)
				}
			}
			return a, nil
		case "k", "up":
			switch a.previewSection {
			case "trace":
				if a.previewPane.TraceIsAtTop() && a.previewPane.HasDiffChanges() {
					a.previewSection = "diff"
					a.previewPane.ToggleDiff()
					a.statusHint = fmt.Sprintf("Preview [%s] (Tab:back, j/k:scroll)", a.previewSection)
				} else {
					a.previewPane.TraceScrollUp()
				}
			case "diff":
				if a.previewPane.IsDiffPickerMode() {
					a.previewPane.DiffPickerUp()
				} else if a.previewPane.IsDiffExpanded() {
					a.previewPane.ScrollDiff(-1)
				}
			}
			return a, nil
		case "enter", " ":
			if a.previewSection == "diff" {
				if a.previewPane.IsDiffExpanded() {
					a.previewPane.DiffPickerBack()
					a.statusHint = "Preview [diff] (j/k:navigate, Enter:view, Esc:back)"
				} else if a.previewPane.IsDiffPickerMode() {
					a.previewPane.DiffPickerSelect()
					if a.previewPane.IsDiffExpanded() {
						a.statusHint = "Preview [diff] (j/k:scroll, Enter/Esc:back)"
					}
				}
				return a, nil
			}
			// In trace section, switch to diff section
			a.previewSection = "diff"
			a.previewPane.ToggleDiff()
			a.statusHint = fmt.Sprintf("Preview [%s] (Tab:back, j/k:scroll)", a.previewSection)
			return a, nil
		case "esc":
			if a.previewSection == "diff" {
				if a.previewPane.IsDiffExpanded() {
					a.previewPane.DiffPickerBack()
					a.statusHint = "Preview [diff] (j/k:navigate, Enter:view)"
					return a, nil
				}
				if a.previewPane.IsDiffPickerMode() {
					a.previewPane.DiffPickerBack()
				}
				// Switch back to trace
				a.previewSection = "trace"
				a.statusHint = fmt.Sprintf("Preview [%s] (Tab:back, j/k:scroll)", a.previewSection)
				return a, nil
			}
			// Esc from trace in right panel -> return focus to left
			a.previewFocused = false
			a.statusHint = ""
			return a, nil
		case "tab":
			a.previewFocused = false
			a.statusHint = ""
			return a, nil
		}
	}

	// Intercept j/k for diff scrolling when diff is expanded in preview pane
	if a.currentView == viewAgents && a.previewPane != nil && a.previewPane.IsDiffPickerMode() {
		switch msg.String() {
		case "j", "down":
			a.previewPane.DiffPickerDown()
			return a, nil
		case "k", "up":
			a.previewPane.DiffPickerUp()
			return a, nil
		case "esc":
			a.previewPane.DiffPickerBack()
			a.statusHint = ""
			return a, nil
		}
	}

	if a.currentView == viewAgents && a.previewPane != nil && a.previewPane.IsDiffExpanded() {
		switch msg.String() {
		case "j", "down":
			a.previewPane.ScrollDiff(1)
			return a, nil
		case "k", "up":
			a.previewPane.ScrollDiff(-1)
			return a, nil
		case "esc":
			a.previewPane.DiffPickerBack()
			a.statusHint = "Select file (j/k:navigate, Enter:view, Esc:close)"
			return a, nil
		}
	}

	// Delegate navigation keys to the current view
	switch a.currentView {
	case viewHelp:
		switch msg.String() {
		case "j", "down":
			a.helpView.Scroll(1)
		case "k", "up":
			a.helpView.Scroll(-1)
		}
	case viewAgents:
		a.agentsView.Update(msg) // Update syncs the preview with the new selection
	case viewLogs:
		if a.logsView != nil {
			cmd := a.logsView.Update(msg)
			return a, cmd
		}
	case viewSessions:
		cmd := a.sessionsView.Update(msg)
		return a, cmd
	case viewStarred:
		cmd := a.starredView.Update(msg)
		return a, cmd
	case viewTaskDiff:
		a.taskDiffView.HandleKey(msg.String())
	case viewTasks:
		if k := msg.String(); (k == "R" || k == "D") && a.tasksView != nil && !a.tasksView.DetailOpen() {
			return a.askTaskAction(k)
		}
		if msg.String() == "r" && a.tasksView != nil && !a.tasksView.DetailOpen() {
			if id := a.tasksView.SelectedQueueID(); id != "" {
				a.statusHint = "Reading the round…"
				return a, a.readTaskRoundDiff(id)
			}
			return a, nil
		}
		if a.tasksView != nil {
			before := a.tasksView.SelectedQueueID()
			a.tasksView.HandleKey(msg.String())
			if after := a.tasksView.SelectedQueueID(); after != before {
				cmd := a.readQueueDetail(after)
				return a, cmd
			}
		}
	case viewWaterfall:
		switch msg.String() {
		case "j", "down":
			a.waterfallView.Move(1)
		case "k", "up":
			a.waterfallView.Move(-1)
		case "d":
			a.waterfallView.Move(10)
		case "u":
			a.waterfallView.Move(-10)
		case "]", "l", "right":
			a.waterfallView.StepTurn(1)
		case "[", "h", "left":
			a.waterfallView.StepTurn(-1)
		case "0":
			a.waterfallView.ToggleAll()
		case "r":
			return a, a.readWaterfall(a.waterfallOf)
		}
	case viewJobs:
		return a.jobsKey(msg.String())
	case viewProfiles:
		switch msg.String() {
		case "j", "down":
			a.profilesView.Move(1)
		case "k", "up":
			a.profilesView.Move(-1)
		case "r":
			return a, a.readProfiles
		}
	case viewSystem:
		switch k := msg.String(); k {
		case "j", "down":
			a.systemView.Move(1)
		case "k", "up":
			a.systemView.Move(-1)
		case "d":
			a.systemView.Scroll(10)
		case "u":
			a.systemView.Scroll(-10)
		case "1", "2", "3", "4", "5", "6", "7":
			a.systemView.OpenPage(k)
		case "r":
			a.statusHint = "Reading this machine..."
			return a, tea.Batch(a.readSystem, a.readSystemHealth())
		case "a":
			return a.previewSystemAction()
		case "y":
			return a.answerSystemAction()
		case "n":
			// Cancels the open panel, and a preview still on its way, which then opens nothing.
			a.systemView.SetConfirm(nil)
			a.pendingAction = nil
			a.actionSeq++
		}
	case viewPlugin:
		if a.pluginView != nil {
			switch msg.String() {
			case "j", "down":
				a.pluginView.ScrollDown(1)
			case "k", "up":
				a.pluginView.ScrollUp(1)
			case "d":
				a.pluginView.ScrollDown(10)
			case "u":
				a.pluginView.ScrollUp(10)
			case "r":
				return a.refreshPlugin()
			}
		}
	}
	return a, nil
}

// syncPreview updates the preview pane with the currently selected agent.
func (a App) handleCommandInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		raw := strings.TrimSpace(a.commandInput.Value())
		a.commandMode = false
		a.commandInput.Reset()
		// Handle commands that take arguments (e.g. "send hello world").
		if strings.HasPrefix(raw, "send ") {
			return a.sendMessageToSelected(strings.TrimPrefix(raw, "send "))
		}
		cmd := resolveCommand(raw)
		return a.executeCommand(cmd)
	case "esc":
		a.commandMode = false
		a.commandInput.Reset()
		return a, nil
	case "tab":
		completions := commandCompletions(a.commandInput.Value())
		if len(completions) == 1 {
			a.commandInput.SetValue(completions[0])
		}
		return a, nil
	default:
		a.commandInput.HandleKey(msg)
		return a, nil
	}
}

func (a App) handleFilterInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		a.filterMode = false
		a.agentsView.SetFilter(a.filterInput.Value())
		return a, nil
	case "esc":
		a.filterMode = false
		a.filterInput.Reset()
		a.agentsView.SetFilter("")
		return a, nil
	default:
		a.filterInput.HandleKey(msg)
		return a, nil
	}
}

func (a App) executeCommand(cmd string) (tea.Model, tea.Cmd) {
	switch cmd {
	case "instances":
		return a.navigateTo(viewAgents, "Agents")
	case "logs", "traces":
		return a.openLogsForSelected()
	case "teams":
		a2, _ := a.navigateTo(viewTeams, "Teams")
		return a2, a.discoverTeams
	case "tasks":
		return a.openTasks()
	case "jobs":
		return a.openJobs()
	case "costs":
		return a.navigateTo(viewCosts, "Costs")
	case "plugins":
		return a.openPlugins()
	case "health":
		return a.openHealth()
	case "system":
		return a.openSystem()
	case "evals":
		return a.openEvals()
	case "profiles":
		return a.openProfiles()
	case "help":
		return a.navigateTo(viewHelp, "Help")
	case "export":
		return a.exportTrace()
	case "kill":
		return a.promptKill()
	case "new":
		return a.openLauncher()
	case "export-otel":
		return a.exportOTEL()
	case "quit":
		if a.actionBusy > 0 {
			a.statusHint = "An action is being applied; quit once it has finished"
			return a, nil
		}
		return a, tea.Quit
	}
	return a, nil
}

// sendMessageToSelected sends a message to the currently selected K8s agent
// via its Redis inbox. Only works for providers implementing Messenger.
// Usage: :send <text>

// isVirtualSubagent reports an in-process subagent row made from telemetry:
// it has no PID, so PID-keyed bookkeeping (status transitions, bells) would
// mistake it for another PID-less agent.
func isVirtualSubagent(a agent.Agent) bool {
	return a.IsSubagent() && a.PID == 0
}

// withoutVirtualSubagents returns agents minus the in-process subagent rows.
func withoutVirtualSubagents(agents []agent.Agent) []agent.Agent {
	out := make([]agent.Agent, 0, len(agents))
	for _, a := range agents {
		if !isVirtualSubagent(a) {
			out = append(out, a)
		}
	}
	return out
}

// subagentKeys maps each provider's telemetry service name to the attribute
// names its subagent identity arrives under, for the OTEL receiver; providers
// that report no subagents are left out.
func subagentKeys(providers []provider.Provider) map[string]subagent.AttrKeys {
	keysByService := make(map[string]subagent.AttrKeys)
	for _, p := range providers {
		keys := p.SubagentAttrKeys()
		if sn := p.OTELServiceName(); sn != "" && !keys.Empty() {
			keysByService[sn] = keys
		}
	}
	return keysByService
}
