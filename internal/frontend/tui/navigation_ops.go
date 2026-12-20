package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/clipboard"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/environment"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/notify"
	"github.com/zanetworker/aimux/internal/plugin"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/task"
)

// syncPreview points the preview pane at the selected agent and returns the
// command loading its conversation (nil when the selection did not change).
// The parse runs off the UI goroutine; Update applies its PreviewLoadedMsg.
func (a *App) syncPreview() tea.Cmd {
	selected := a.agentsView.Selected()
	if selected != nil {
		if selected.Location == "remote" {
			sandboxName := selected.SandboxName
			if sandboxName == "" {
				sandboxName = selected.Name
			}
			sessionID := selected.SessionID
			if !controller.UUIDValid(sessionID) {
				if mapped := a.remoteSessionIDs.Get(sandboxName); mapped != "" {
					sessionID = mapped
					debuglog.Log("syncPreview: recovered session %s for sandbox %s", sessionID, sandboxName)
				} else {
					debuglog.Log("syncPreview: no session in map for sandbox %q", sandboxName)
				}
			}
			a.previewPane.SetParser(a.previewParserForRemote(sessionID, sandboxName))
		} else if p := a.providerFor(selected.ProviderName); p != nil {
			if parser, tail := a.previewParserFor(p); tail {
				a.previewPane.SetTailParser(parser)
			} else {
				a.previewPane.SetParser(parser)
			}
		}
	}
	return a.previewPane.SetAgent(selected)
}

// refreshTasks updates the tasks view and header summary.

func (a *App) refreshTasks() {
	var allTasks []task.Task
	if k8s := a.k8sEnvironment(); k8s != nil {
		if tasks, err := k8s.ListTasks(); err == nil {
			allTasks = tasks
		}
	}

	a.tasksView.SetTasks(allTasks)
	a.tasksView.SetKubernetes(a.k8sEnvironment() != nil)

	// Compute summary counts for the header
	pending, active, completed, failed := 0, 0, 0, 0
	for _, t := range allTasks {
		switch t.Status {
		case task.StatusPending:
			pending++
		case task.StatusInProgress, task.StatusClaimed:
			active++
		case task.StatusCompleted:
			completed++
		case task.StatusFailed, task.StatusDead:
			failed++
		}
	}
	a.headerView.SetTaskSummary(pending, active, completed, failed)
}

// parserForProvider returns a TraceParser function that checks the OTEL store
// first (if receiver is enabled and has data), then falls back to the provider's
// file-based ParseTrace.

func (a App) sendMessageToSelected(text string) (tea.Model, tea.Cmd) {
	if text == "" {
		a.statusHint = "Usage: :send <message text>"
		return a, nil
	}
	selected := a.agentsView.Selected()
	if selected == nil {
		a.statusHint = "No agent selected"
		return a, nil
	}
	if k8s := a.k8sEnvironment(); k8s != nil && selected.SessionID != "" {
		if err := k8s.SendMessage(selected.SessionID, text); err != nil {
			a.statusHint = fmt.Sprintf("Send failed: %v", err)
		} else {
			a.statusHint = fmt.Sprintf("Sent to %s", selected.ShortProject())
		}
		return a, nil
	}
	a.statusHint = selected.ProviderName + " does not support messaging yet"
	return a, nil
}

// systemMsg is one reading of this machine, for the System view.
type systemMsg controller.SystemSnapshot

// systemReadLimit bounds one reading: each part has its own shorter limit inside.
const systemReadLimit = 10 * time.Second

// SetSystemReader gives the app the function that reads this machine for the System view: the services, the
// proxy's diagnosis, the engines and roles, the model calls. The program that builds the app supplies it.
func (a *App) SetSystemReader(read func(context.Context) controller.SystemSnapshot) {
	a.systemReader = read
}

// readSystem reads the machine off the UI thread and brings the reading back as a message.
func (a App) readSystem() tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), systemReadLimit)
	defer cancel()
	return systemMsg(a.systemReader(ctx))
}

// systemHealthMsg is the harnesses installed and the state of the sandboxes' gateway, for the System view.
type systemHealthMsg provider.SystemHealth

// readSystemHealth reads what the Health screen shows, off the UI thread: it runs each harness's binary for its
// version and asks the gateway, which can take seconds. The counts of running agents are taken now.
func (a App) readSystemHealth() tea.Cmd {
	counts := make(map[string]int)
	for _, ag := range a.instances {
		counts[ag.ProviderName]++
	}
	providers, remote := a.providers, provider.RemoteHealthConfig{Backend: a.cfg.Remote.Backend, Gateway: a.cfg.Remote.Gateway}
	return func() tea.Msg {
		return systemHealthMsg(provider.GatherHealthWithRemote(providers, counts, remote))
	}
}

// openSystem opens the System view and starts a reading. The view keeps its last reading until the new one
// arrives, and says it is reading when it has none.
func (a App) openSystem() (tea.Model, tea.Cmd) {
	if a.systemReader == nil {
		a.statusHint = "This build has no way to read the services; use aimux status in a terminal"
		return a, nil
	}
	model, _ := a.navigateTo(viewSystem, "System")
	return model, tea.Batch(a.readSystem, a.readSystemHealth())
}

// profilesMsg is one reading of the profiles, for the Profiles view.
type profilesMsg []controller.ProfileInfo

// readProfiles reads the builtins and the owner's profile files, off the UI thread.
func (a App) readProfiles() tea.Msg {
	home, _ := os.UserHomeDir()
	return profilesMsg(controller.ListProfiles(profileDir(home)))
}

// openProfiles opens the Profiles view and starts a reading; the view keeps its last one until it arrives.
func (a App) openProfiles() (tea.Model, tea.Cmd) {
	model, _ := a.navigateTo(viewProfiles, "Profiles")
	return model, a.readProfiles
}

// waterfallMsg is one reading of a session's calls from the ledger, for the Timeline view.
type waterfallMsg struct {
	at      time.Time // when the read began: a read that began earlier never replaces a later one
	session string
	act     controller.Waterfall
	err     string
}

// readWaterfall reads a session's calls off the UI thread: the ledger's index is brought up to date and asked,
// a few milliseconds, and the answer comes back as a message.
func (a App) readWaterfall(session string) tea.Cmd {
	dir := filepath.Join(aimuxConfigDir(), "ledger")
	sandbox := a.waterfallSandbox
	return func() tea.Msg {
		began := time.Now()
		act, err := controller.SessionWaterfall(dir, session)
		switch {
		case errors.Is(err, controller.ErrNoSession):
			return waterfallMsg{at: began, session: session, err: controller.TimelineNoRecord(sandbox)}
		case err != nil:
			return waterfallMsg{at: began, session: session, err: "The ledger could not be read: " + err.Error()}
		}
		return waterfallMsg{at: began, session: session, act: act}
	}
}

// openWaterfall opens the Timeline view on an agent's session: every model call and tool call on a clock.
func (a App) openWaterfall(ag *agent.Agent) (tea.Model, tea.Cmd) {
	if ag == nil {
		return a, nil
	}
	if note := controller.TimelineUnavailable(ag.SessionID, ag.SandboxName); note != "" {
		a.statusHint = note
		return a, nil
	}
	a.waterfallView = views.NewWaterfallView()
	a.waterfallOf, a.waterfallAt, a.waterfallSandbox = ag.SessionID, time.Time{}, ag.SandboxName
	model, _ := a.navigateTo(viewWaterfall, "Timeline ["+ag.Name+"]")
	return model, a.readWaterfall(ag.SessionID)
}

// openTraceAtSelectedCall goes from the call under the Timeline's cursor to the same moment in the session's
// trace: the turn that call falls in. The two share a clock and nothing else, so the turn is found by time.
func (a App) openTraceAtSelectedCall() (tea.Model, tea.Cmd) {
	sel := a.waterfallView.Selected()
	if sel == nil {
		return a, nil
	}
	var ag *agent.Agent
	for i := range a.instances {
		if a.instances[i].SessionID == a.waterfallOf {
			ag = &a.instances[i]
		}
	}
	if ag == nil {
		a.statusHint = "This session is no longer in the list, so its trace cannot be opened from here"
		return a, nil
	}
	sessionFile := ag.SessionFile
	if sessionFile == "" {
		if p := a.providerFor(ag.ProviderName); p != nil {
			sessionFile = p.FindSessionFile(*ag)
		}
	}
	model, cmd := a.openLogsForAgent(ag, sessionFile)
	if opened, ok := model.(App); ok && opened.logsView != nil && !opened.logsView.SelectTurnAt(sel.Start) {
		opened.statusHint = "The trace has no turns yet"
		return opened, cmd
	}
	return model, cmd
}

func (a App) openHealth() (tea.Model, tea.Cmd) {
	// Count active agents per provider from current instances.
	counts := make(map[string]int)
	for _, ag := range a.instances {
		counts[ag.ProviderName]++
	}

	health := provider.GatherHealthWithRemote(a.providers, counts, provider.RemoteHealthConfig{
		Backend: a.cfg.Remote.Backend,
		Gateway: a.cfg.Remote.Gateway,
	})
	a.healthView.SetHealth(health)
	a.healthView.SetSize(a.width, a.height)
	return a.navigateTo(viewHealth, "Health")
}

func (a App) openLauncher() (tea.Model, tea.Cmd) {
	// Build recent dirs list from all enabled providers.
	type dirEntry struct {
		path     string
		lastUsed time.Time
		provider string
	}
	byPath := make(map[string]*dirEntry)

	for _, p := range a.providers {
		for _, rd := range p.RecentDirs(20) {
			if existing, ok := byPath[rd.Path]; ok {
				existing.provider = "both"
				if rd.LastUsed.After(existing.lastUsed) {
					existing.lastUsed = rd.LastUsed
				}
			} else {
				byPath[rd.Path] = &dirEntry{
					path:     rd.Path,
					lastUsed: rd.LastUsed,
					provider: p.Name(),
				}
			}
		}
	}

	// Sort by most recent first
	sorted := make([]*dirEntry, 0, len(byPath))
	for _, de := range byPath {
		sorted = append(sorted, de)
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].lastUsed.After(sorted[j].lastUsed)
	})
	if len(sorted) > 20 {
		sorted = sorted[:20]
	}

	var entries []views.RecentDirEntry
	for _, de := range sorted {
		display := filepath.Base(de.path)
		if display == "" || display == "." {
			display = de.path
		}
		age := ""
		if !de.lastUsed.IsZero() {
			age = formatDurationShort(time.Since(de.lastUsed))
		}
		entries = append(entries, views.RecentDirEntry{
			Path:     de.path,
			Display:  display,
			Provider: de.provider,
			Age:      age,
		})
	}

	// Build provider options from CLI agent providers only.
	// K8s is a runtime (where agents run), not a provider (which agent).
	providerOpts := make(map[string]views.ProviderOptions)
	for _, p := range a.providers {
		if p.Name() == "k8s" {
			continue
		}
		sa := p.SpawnArgs()
		providerOpts[p.Name()] = views.ProviderOptions{
			Models: sa.Models,
			Modes:  sa.Modes,
		}
	}

	var agentEntries []views.AgentConfigEntry
	for _, ac := range a.cfg.AgentConfigs {
		agentEntries = append(agentEntries, views.AgentConfigEntry{
			Name:    ac.Name,
			Runtime: ac.Runtime,
			Model:   ac.Model,
			Prompt:  ac.Prompt,
		})
	}

	envNames := controller.EnvironmentNames(a.cfg.Environments)
	envHealth := make(map[string]string, len(envNames))
	for _, name := range envNames {
		ec := a.cfg.Environments[name]
		switch ec.Type {
		case "local":
			envHealth[name] = "ready"
		case "openshell":
			if a.composeEngine != nil {
				envHealth[name] = "ready"
			} else {
				envHealth[name] = "unreachable"
			}
		default:
			envHealth[name] = "configured"
		}
	}

	a.launcherView = views.NewLauncherView(entries, providerOpts, a.cfg.OTELReceiver.Enabled, views.LauncherConfig{
		DefaultRuntime:        a.cfg.Runtime,
		DefaultExecution:      a.cfg.Execution,
		DefaultShell:          a.cfg.ResolveShell(),
		DefaultSessionManager: a.cfg.SessionManager,
		SessionManagers:       controller.SessionManagers(),
		Profiles:              launchableProfiles(),
		SandboxProfiles:       attachableProfiles(),
		SandboxEnvironments:   sandboxEnvironments(a.cfg.Environments, envNames),
		DefaultMode:           provider.CanonicalMode(a.cfg.DefaultMode),
		RemoteAvailable:       a.composeEngine != nil,
		Environments:          envNames,
		EnvironmentHealth:     envHealth,
		AgentConfigs:          agentEntries,
	})
	if len(a.cfg.QuickLaunch.Directories) > 0 {
		a.launcherView.SetQuickDirs(a.cfg.QuickLaunch.Directories)
	}
	a.launcherView.SetSize(a.width, a.height)
	a.launcherActive = true
	return a, nil
}

// NOTE: The former NewPicker overlay (openNewPicker, handleNewSession, handleNewTask,
// dismissPicker, pickerError, buildRecentDirs) has been removed. The :new command now
// opens the Launcher directly. The NewPicker view file (views/newpicker.go) is kept
// for reference but is no longer wired.
//
// Capabilities that existed in the NewPicker but are NOT yet in the Launcher:
//   - Task mode: fire-and-forget prompt execution (local + remote via K8s)
//   - Remote (pod) session launch via K8sEnvironment.SpawnSession
//   - K8s health status bar display
// These should be added as new Launcher states/axes in a future pass.

func formatDurationShort(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func (a App) providerFor(name string) provider.Provider {
	for _, p := range a.providers {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

func (a App) environmentFor(ag *agent.Agent) environment.Environment {
	if ag == nil {
		return nil
	}
	for _, env := range a.environments {
		if ag.Location == "remote" && env.Type() == "openshell" {
			return env
		}
		if ag.Location == "" && env.Type() == "local" {
			return env
		}
	}
	return nil
}

func (a App) k8sEnvironment() *environment.K8sEnvironment {
	for _, env := range a.environments {
		if k8s, ok := env.(*environment.K8sEnvironment); ok {
			return k8s
		}
	}
	return nil
}

func (a App) promptKill() (tea.Model, tea.Cmd) {
	selected := a.agentsView.Selected()
	if selected == nil {
		a.statusHint = "No agent selected"
		return a, nil
	}
	a.killConfirm = true
	a.killTarget = selected

	action := controller.DetermineKillAction(*selected)
	switch action.Type {
	case controller.KillSandbox:
		a.statusHint = fmt.Sprintf("Delete sandbox %s? y:confirm  n:cancel", action.SandboxName)
	case controller.KillPod:
		a.statusHint = fmt.Sprintf("Delete pod %s? y:confirm  n:cancel", action.PodName)
	case controller.KillRemoveOnly:
		a.statusHint = fmt.Sprintf("Remove %s? y:remove  d:remove+delete trace  n:cancel", selected.ShortProject())
	default:
		a.statusHint = fmt.Sprintf("Kill %s (PID %d)? y:confirm  n:cancel", selected.ShortProject(), selected.PID)
	}
	a.killPrompt = a.statusHint
	return a, nil
}

// handleKillConfirm processes the y/n/d response to the kill confirmation.

func (a App) handleKillConfirm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	target := a.killTarget
	a.killConfirm = false
	a.killTarget = nil

	if target == nil {
		return a, nil
	}

	action := controller.DetermineKillAction(*target)

	switch msg.String() {
	case "y", "Y":
		switch action.Type {
		case controller.KillSandbox:
			a.hideAgent(target)
			a.statusHint = fmt.Sprintf("Deleting sandbox %s...", action.SandboxName)
			go func() {
				if err := controller.ExecuteKillSandbox(action, a.composeEngine); err != nil {
					debuglog.Log("tui: sandbox delete failed: %v", err)
				}
			}()
			return a.returnToAgentsIfZoomed()
		case controller.KillPod:
			a.hideAgent(target)
			a.statusHint = fmt.Sprintf("Deleting pod %s...", action.PodName)
			go func() {
				if k8s := a.k8sEnvironment(); k8s != nil {
					if err := k8s.Kill(*target); err != nil {
						debuglog.Log("k8s kill pod %q failed: %v", action.PodName, err)
					}
				}
			}()
			return a.returnToAgentsIfZoomed()
		case controller.KillRemoveOnly:
			a.hideAgent(target)
			a.statusHint = fmt.Sprintf("Removed %s from view", target.ShortProject())
		default:
			env := a.environmentFor(target)
			if env != nil {
				if err := env.Kill(*target); err != nil {
					a.statusHint = fmt.Sprintf("Kill failed: %v", err)
				} else {
					a.hideAgent(target)
					a.statusHint = fmt.Sprintf("Killed %s (PID %d)", target.ShortProject(), target.PID)
				}
			} else {
				err := provider.KillLocalAgent(*target)
				if err != nil {
					a.statusHint = fmt.Sprintf("Kill failed: %v", err)
				} else {
					a.hideAgent(target)
					a.statusHint = fmt.Sprintf("Killed %s (PID %d)", target.ShortProject(), target.PID)
				}
			}
		}
		return a.returnToAgentsIfZoomed()
	case "d", "D":
		a.hideAgent(target)
		if target.SessionFile != "" {
			if err := os.Remove(target.SessionFile); err != nil {
				a.statusHint = fmt.Sprintf("Removed from view, but failed to delete trace: %v", err)
			} else {
				a.statusHint = fmt.Sprintf("Removed %s and deleted trace file", target.ShortProject())
			}
		} else {
			a.statusHint = fmt.Sprintf("Removed %s (no trace file to delete)", target.ShortProject())
		}
		return a.returnToAgentsIfZoomed()
	default:
		a.statusHint = "Cancelled"
		return a, nil
	}
}

// hideAgent adds an agent to the hidden set so it doesn't appear in the list.

func (a *App) hideAgent(ag *agent.Agent) {
	key := ag.SessionID
	if key == "" && ag.SandboxName != "" {
		key = "sandbox-" + ag.SandboxName
	}
	if key == "" && ag.SessionFile != "" {
		key = ag.SessionFile
	}
	if key == "" {
		key = fmt.Sprintf("pid-%d", ag.PID)
	}
	a.hiddenAgents[key] = true
}

// maybeNotify fires a macOS notification for an agent that changed state.
// The decision logic lives in controller.ShouldNotify; this method only
// delivers the notification via the platform-specific notify package.

func (a *App) maybeNotify(inst agent.Agent) {
	name := inst.ShortProject()
	if name == "" {
		name = inst.ProviderName
	}
	n := controller.ShouldNotify(inst.Status, name, a.cfg.Notifications)
	if n == nil {
		return
	}
	if n.Sound {
		notify.SendWithSound(n.Title, n.Message)
	} else {
		notify.Send(n.Title, n.Message)
	}
}

// openLogsForAgent opens the trace viewer for a specific agent and session file.
// Used for non-Claude providers where embedding a PTY isn't possible.

func (a App) navigateTo(v viewType, label string) (tea.Model, tea.Cmd) {
	a.ctrl.Nav.NavigateTo(controller.ViewType(v), label)
	a.currentView = v
	a.breadcrumbs = a.ctrl.Nav.Breadcrumbs
	a.headerView.SetCrumbs(a.breadcrumbs)
	return a, nil
}

// SetPluginExecutor wires the plugin executor into the TUI for rendering plugin tabs.

func (a *App) SetPluginExecutor(exec *plugin.Executor) {
	a.pluginExec = exec
}

// SetSessionSearch wires the sessions view's content search (internal/search).
func (a *App) SetSessionSearch(fn func(query, dir string) ([]history.ContentMatch, error)) {
	a.sessionsView.SetContentSearch(fn)
}

// openPlugins opens the plugin picker or goes directly to a single plugin.

func (a App) openPlugins() (tea.Model, tea.Cmd) {
	if a.pluginExec == nil {
		a.statusHint = "No plugins configured"
		return a, nil
	}
	plugins := a.pluginExec.Plugins()
	if len(plugins) == 0 {
		a.statusHint = "No plugins available"
		return a, nil
	}

	views.SortPlugins(plugins)

	if len(plugins) == 1 {
		return a.openPlugin(plugins[0])
	}

	a.pluginPicker = views.NewPluginPickerView(plugins)
	a.pluginPickerMode = true
	a.statusHint = "Select a plugin"
	return a, nil
}

// openPlugin opens a specific plugin, executes its command, and navigates to its view.

func (a App) openPlugin(p plugin.Plugin) (tea.Model, tea.Cmd) {
	data, err := a.pluginExec.Execute(p.Name)
	if err != nil {
		a.statusHint = fmt.Sprintf("Plugin error: %v", err)
		return a, nil
	}
	a.pluginView = views.NewPluginTUIView(p)
	a.pluginView.SetData(data)
	a.pluginPickerMode = false
	return a.navigateTo(viewPlugin, p.Tab)
}

// refreshPlugin re-executes the current plugin's command and updates the view.

func (a App) refreshPlugin() (tea.Model, tea.Cmd) {
	if a.pluginView == nil || a.pluginExec == nil {
		return a, nil
	}
	data, err := a.pluginExec.Execute(a.pluginView.Manifest().Name)
	if err != nil {
		a.statusHint = fmt.Sprintf("Refresh error: %v", err)
		return a, nil
	}
	a.pluginView.SetData(data)
	a.statusHint = "Refreshed"
	return a, nil
}

// openSessions discovers past sessions and navigates to the sessions browser.

func (a App) openSessions() (tea.Model, tea.Cmd) {
	agentDir := ""
	if sel := a.agentsView.Selected(); sel != nil {
		agentDir = sel.WorkingDir
	}
	dir := controller.DefaultSessionDir(agentDir, a.launchDir)
	a.sessionsView.SetCurrentDir(dir)

	// Set up trace parser (use Claude's parser as default)
	for _, p := range a.providers {
		if p.Name() == "claude" {
			a.sessionsView.SetTraceParser(p.ParseTrace)
			break
		}
	}

	a.sessionsView.SetHourlyRate(a.cfg.ROI.HourlyRate)
	a.startResumeMode(a.sessionsView)

	load := a.loadSessions(dir)
	m, cmd := a.navigateTo(viewSessions, "Sessions")
	return m, tea.Batch(cmd, load)
}

// sessionsLoadedMsg carries a history scan made off the UI goroutine (it
// reads thousands of transcripts' metadata: 0.3 to 1.8 s).
type sessionsLoadedMsg struct {
	seq      uint64
	sessions []history.Session
	tags     []string
}

// loadSessions starts a scan of the sessions in dir ("" for all) and
// returns the command running it; a newer load makes this one's result
// stale. The list keeps what it shows until the result arrives.
func (a *App) loadSessions(dir string) tea.Cmd {
	a.sessionsLoadSeq++
	seq := a.sessionsLoadSeq
	a.sessionsLoadPending, a.sessionsLoadDir = true, dir
	a.statusHint = "Loading sessions..."
	return func() tea.Msg {
		sessions, _ := history.Discover(history.DiscoverOpts{Dir: dir}, "")
		return sessionsLoadedMsg{seq: seq, sessions: sessions, tags: history.CollectTags("")}
	}
}

// rescanSessionsAfter restarts a pending sessions scan after msg changed a
// session on disk (delete, star, tags, annotation, note, ROI): the running
// scan may have read the list before the change and would undo it on
// screen. Nil when msg changes nothing or no scan is pending.
func (a *App) rescanSessionsAfter(msg tea.Msg) tea.Cmd {
	switch msg.(type) {
	case views.SessionDeleteMsg, views.SessionBulkDeleteMsg, views.SessionStarMsg,
		views.SessionTagMsg, views.SessionAnnotateMsg, views.SessionNoteMsg, views.SessionROIMsg:
	default:
		return nil
	}
	if !a.sessionsLoadPending {
		return nil
	}
	hint := a.statusHint // keep the mutation's own message ("Session deleted")
	cmd := a.loadSessions(a.sessionsLoadDir)
	a.statusHint = hint
	return cmd
}

// applySessions shows a scan's result unless a newer load started since.
func (a *App) applySessions(msg sessionsLoadedMsg) {
	if msg.seq != a.sessionsLoadSeq {
		return
	}
	a.sessionsLoadPending = false
	a.cachedSessions = msg.sessions
	a.sessionsView.SetSessions(msg.sessions)
	a.sessionsView.SetTagVocab(msg.tags)
	if a.statusHint == "Loading sessions..." {
		a.statusHint = ""
	}
}

func (a App) openStarred() (tea.Model, tea.Cmd) {
	for _, p := range a.providers {
		if p.Name() == "claude" {
			a.starredView.SetTraceParser(p.ParseTrace)
			break
		}
	}

	allSessions := a.cachedSessions
	if len(allSessions) == 0 {
		allSessions, _ = history.Discover(history.DiscoverOpts{}, "")
		a.cachedSessions = allSessions
	}
	var starred []history.Session
	for _, s := range allSessions {
		if s.Starred {
			starred = append(starred, s)
		}
	}
	a.starredView.SetSessions(starred)
	a.starredView.SetShowAll(true)
	a.startResumeMode(a.starredView)
	return a.navigateTo(viewStarred, "Starred")
}

// startResumeMode gives a sessions list (the sessions view or Starred) the
// owner's default mode the first time it opens, so its badge shows the mode
// Enter resumes with; a mode set on the list stays.
func (a *App) startResumeMode(list *views.SessionsView) {
	if list.ResumeMode() == "" {
		list.SetResumeMode(controller.ResolveMode("", a.cfg.DefaultMode))
	}
}

func (a App) navigateBack() (tea.Model, tea.Cmd) {
	a.ctrl.Nav.NavigateBack()
	a.currentView = viewType(a.ctrl.Nav.CurrentView)
	a.breadcrumbs = a.ctrl.Nav.Breadcrumbs
	a.headerView.SetCrumbs(a.breadcrumbs)
	return a, nil
}

func (a *App) resizeViews() {
	a.layout.SetSize(a.width, a.height)
	// A terminal too narrow for the preview hides it: its focus and an open
	// diff go, so keys reach the list.
	if !a.previewShown() {
		a.previewFocused = false
		if a.previewPane != nil {
			a.previewPane.CloseDiff()
		}
	}
	a.headerView.SetWidth(a.width)

	headerHeight := a.headerView.Height()
	contentHeight := a.layout.ContentHeight(headerHeight)

	leftW, rightW := a.layout.SplitVertical(35)

	a.agentsView.SetSize(leftW, contentHeight)
	a.previewPane.SetSize(rightW, contentHeight)
	a.costsView.SetSize(a.width, contentHeight)
	a.teamsView.SetSize(a.width, contentHeight)
	a.tasksView.SetSize(a.width, contentHeight)
	a.helpView.SetSize(a.width, contentHeight)
	if a.logsView != nil {
		a.logsView.SetSize(a.width, contentHeight)
	}
	if a.sessionView != nil {
		a.sessionView.SetSize(a.width, a.height)
	}
}

// --- View rendering ---

func otelEnvForCmd(cmd *exec.Cmd, shellPrefix string) []string {
	env := os.Environ()
	if cmd.Env != nil {
		env = cmd.Env
	}
	// Parse "KEY=value KEY2=value2 " shell-style prefix into individual vars
	for _, part := range strings.Fields(shellPrefix) {
		if strings.Contains(part, "=") {
			env = append(env, part)
		}
	}
	return env
}

// copySessionID copies the selected agent's session ID (as a resume command) to the clipboard.

func (a App) copySessionID() (tea.Model, tea.Cmd) {
	sel := a.agentsView.Selected()
	if sel == nil || sel.SessionID == "" {
		a.statusHint = "No session ID available"
		return a, nil
	}
	if refusal := a.resumeRefusal(sel.SessionID); refusal != "" { // the clipboard keeps what it had
		a.statusHint = refusal
		return a, nil
	}
	cmd := clipboard.ResumeCommand(sel.SessionID, sel.WorkingDir)
	if err := clipboard.Copy(cmd); err != nil {
		a.statusHint = fmt.Sprintf("Copy failed: %v", err)
		return a, nil
	}
	a.statusHint = fmt.Sprintf("Copied: %s", cmd)
	return a, nil
}

// copySessionIDFromSessions copies the session selected in a sessions list
// (the sessions view or the Starred list) to the clipboard, as a resume command.

func (a App) copySessionIDFromSessions(list *views.SessionsView) (tea.Model, tea.Cmd) {
	sel := list.SelectedSession()
	if sel == nil || sel.ID == "" {
		a.statusHint = "No session ID available"
		return a, nil
	}
	if refusal := a.resumeRefusal(sel.ID); refusal != "" { // the clipboard keeps what it had
		a.statusHint = refusal
		return a, nil
	}
	cmd := clipboard.ResumeCommand(sel.ID, sel.ResumeDir())
	if err := clipboard.Copy(cmd); err != nil {
		a.statusHint = fmt.Sprintf("Copy failed: %v", err)
		return a, nil
	}
	a.statusHint = fmt.Sprintf("Copied: %s", cmd)
	return a, nil
}

// starFromTrace toggles star on a session identified by its file path.
// Used from both the standalone trace view (viewLogs) and the split-mode trace pane.

func (a App) starFromTrace(filePath string) (tea.Model, tea.Cmd) {
	if filePath == "" {
		a.statusHint = "No session file available"
		return a, nil
	}
	starred, err := controller.ToggleStar(filePath)
	if err != nil {
		a.statusHint = fmt.Sprintf("Star toggle failed: %v", err)
		return a, nil
	}
	a.cachedSessions = nil
	if starred {
		a.statusHint = "Session pinned ★"
	} else {
		a.statusHint = "Session unpinned"
	}
	return a, nil
}

// copySessionIDFromTrace copies the session ID from the currently viewed trace.
// Works in both standalone trace view and split-mode trace pane.

func (a App) copySessionIDFromTrace() (tea.Model, tea.Cmd) {
	var ag *agent.Agent
	if a.sessionView != nil && a.sessionView.Agent() != nil {
		ag = a.sessionView.Agent()
	} else {
		ag = a.agentForLogsView()
	}
	if ag == nil || ag.SessionID == "" {
		a.statusHint = "No session ID available"
		return a, nil
	}
	if refusal := a.resumeRefusal(ag.SessionID); refusal != "" { // the clipboard keeps what it had
		a.statusHint = refusal
		return a, nil
	}
	cmd := clipboard.ResumeCommand(ag.SessionID, ag.WorkingDir)
	if err := clipboard.Copy(cmd); err != nil {
		a.statusHint = fmt.Sprintf("Copy failed: %v", err)
		return a, nil
	}
	a.statusHint = fmt.Sprintf("Copied: %s", cmd)
	return a, nil
}

// agentForLogsView finds the agent matching the current logsView by session file path.

func aimuxConfigDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".aimux")
	}
	return ".aimux"
}

// launchableProfiles is the profiles the launcher offers: the ones that start on this machine.
func launchableProfiles() []controller.ProfileInfo {
	home, _ := os.UserHomeDir()
	var out []controller.ProfileInfo
	for _, p := range controller.ListProfiles(profileDir(home)) {
		if p.Launchable {
			out = append(out, p)
		}
	}
	return out
}

// attachableProfiles is the profiles the launcher offers with an openshell environment: the ones a terminal
// session can start in a sandbox.
func attachableProfiles() []controller.ProfileInfo {
	home, _ := os.UserHomeDir()
	var out []controller.ProfileInfo
	for _, p := range controller.ListProfiles(profileDir(home)) {
		if p.Attachable {
			out = append(out, p)
		}
	}
	return out
}

// sandboxEnvironments is the environments among names a sandbox profile's session starts in: openshell ones on
// OpenShell's own gateway (no gateway of their own), which is the one the session command uses.
func sandboxEnvironments(envs map[string]config.EnvironmentConfig, names []string) []string {
	var out []string
	for _, n := range names {
		if envs[n].Type == "openshell" && envs[n].Gateway == "" {
			out = append(out, n)
		}
	}
	return out
}

// SetSandboxCommand gives the TUI the command that starts and owns a session of a sandbox profile (aimux claude
// --profile <name>). Without it, the launcher's sandbox profiles are refused with what to use instead.
func (a *App) SetSandboxCommand(command func(profile, mode string, dryRun bool) []string) {
	a.sandboxCommand = command
}

// SetSandboxEntrance gives the TUI how to tell whether the model proxy's sandbox entrance is on: when it is, an
// openshell launch without a profile is refused, since that sandbox would hold credentials of its own.
func (a *App) SetSandboxEntrance(on func() bool) {
	a.sandboxEntrance = on
}
