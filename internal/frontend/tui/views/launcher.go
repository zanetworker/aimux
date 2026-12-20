package views

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/zanetworker/aimux/internal/history"

	"github.com/zanetworker/aimux/internal/controller"
)

// --- Styles ---

var (
	launcherBoxBorderStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#5F87FF"))
	launcherTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#5F87FF"))
	launcherLabelStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#9CA3AF"))
	launcherSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#E5E7EB")).
				Background(lipgloss.Color("#1E3A5F")).
				Bold(true)
	launcherOptionStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#9CA3AF"))
	launcherActiveTabStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#111827")).
				Background(lipgloss.Color("#5F87FF")).
				Bold(true).
				Padding(0, 1)
	launcherInactiveTabStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("#9CA3AF")).
					Padding(0, 1)
	launcherPathStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#06B6D4"))
	launcherDimStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#6B7280"))
	launcherHintStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#6B7280"))
)

// --- Messages ---

// LaunchMsg is emitted when the user confirms the launch configuration.
type LaunchMsg struct {
	Provider       string
	Dir            string
	Model          string
	Mode           string // permission mode: "default", "bypass", "plan", etc.
	Runtime        string // "local" or "container" — derived from Environment when set
	Execution      string // "local" or "hybrid"
	Shell          string // e.g. "/bin/zsh"
	SessionManager string // "tmux" or "iterm"
	OTELEnabled    bool
	Environment    string // named environment from config (e.g. "local", "sandbox")
	AgentConfig    string // named agent config (from agents.yaml), empty for raw provider
	Profile        string // the profile to start from (one that runs on this machine); empty for none
	// ModeChosen: the owner moved Permissions in the launcher; false: Mode is where the launcher started it.
	ModeChosen bool
}

// LaunchResumeMsg is emitted when the user picks a session to resume from the launcher.
type LaunchResumeMsg struct {
	SessionID string
	Dir       string
	FilePath  string
}

// LaunchCancelMsg is emitted when the user cancels the launcher.
type LaunchCancelMsg struct{}

// --- Types ---

// RecentDirEntry is a directory entry for the recent dirs list.
type RecentDirEntry struct {
	Path     string
	Display  string // shortened display name
	Provider string
	Age      string // "2m ago", "1h ago"
}

type launcherState int

const (
	statePickProvider launcherState = iota
	statePickDirectory
	statePickResume
	statePickOptions
)

// LauncherView renders the agent launcher overlay.
type LauncherView struct {
	state  launcherState
	width  int
	height int

	// Provider selection
	providers      []string
	providerCursor int

	// Directory selection
	recentDirs  []RecentDirEntry
	dirCursor   int
	quickDirs   []string // configured quick launch directories
	quickCursor int      // cursor position in quickDirs
	quickMode   bool     // true when on Quick tab
	browseMode  bool     // true when on Browse tab (false = Recent or Quick)
	browsePath  string   // current browse directory
	browseItems []browseEntry
	filterText  string

	// Options selection
	models           []string
	modelCursor      int
	modes            []string
	modeCursor       int
	runtimes         []string
	runtimeCursor    int
	executions       []string
	executionCursor  int
	shells           []string
	shellCursor      int
	sessionMgrs      []string
	sessionMgrCursor int
	// The profile choice: "none" first, then the profiles that start on this machine.
	profiles          []controller.ProfileInfo // on this machine
	sandboxProfiles   []controller.ProfileInfo // in a sandbox environment
	sandboxEnvs       []string
	profileCursor     int  // 0: none
	modeChosen        bool // the owner moved the Permissions choice, so a profile no longer sets it
	defaultModeCursor int  // where Permissions starts: the owner's default mode
	otelEnabled       bool // toggle for OTEL tracing on spawned session
	otelAvailable     bool // true if OTEL receiver is running
	optionField       int  // 0=model, 1=permissions, 2=environment (or runtime), 3=execution, 4=shell, 5=session, 6=otel
	providerOpts      map[string]ProviderOptions
	defaultMode       string // configured default mode (persists across provider switches)

	// Environment selection (replaces Runtime when >1 environment configured)
	environments []string          // named environments from config
	envHealth    map[string]string // env name → health status
	envCursor    int

	// Named agent configs (from agents.yaml)
	agentConfigs []AgentConfigEntry // named configs shown above raw providers
	// Resume step
	resumeSessions []history.Session // recent sessions for selected directory
	resumeCursor   int               // 0 = "New session", 1+ = sessions
}

// AgentConfigEntry is a named agent config displayed in the launcher.
type AgentConfigEntry struct {
	Name    string
	Runtime string
	Model   string
	Prompt  string
}

// ProviderOptions holds the models and modes for a specific provider.
type ProviderOptions struct {
	Models []string
	Modes  []string
}

type browseEntry struct {
	name  string
	isDir bool
}

// LauncherConfig holds defaults for the launcher's six axes.
type LauncherConfig struct {
	DefaultRuntime        string   // "local" or "container"
	DefaultExecution      string   // "local" or "hybrid"
	DefaultShell          string   // e.g. "/bin/zsh"
	DefaultSessionManager string   // "tmux" or "iterm"
	SessionManagers       []string // what to offer (controller.SessionManagers); empty: tmux alone
	// Profiles are the profiles that start on this machine (controller.ListProfiles, the launchable ones); the
	// launcher offers "none" and these.
	Profiles []controller.ProfileInfo
	// SandboxProfiles are the profiles a terminal session can start in a sandbox (controller.ListProfiles, the
	// attachable ones); the launcher offers them instead of Profiles when a SandboxEnvironments one is chosen.
	SandboxProfiles []controller.ProfileInfo
	// SandboxEnvironments are the environments that start a session in a sandbox (runtime "remote").
	SandboxEnvironments []string
	DefaultMode         string             // "default", "bypass", "plan", "acceptEdits", "dontAsk"
	RemoteAvailable     bool               // true when OpenShell backend is configured and reachable
	Environments        []string           // named environments from config (sorted, "local" first)
	EnvironmentHealth   map[string]string  // env name → status ("ready", "unreachable", etc.)
	AgentConfigs        []AgentConfigEntry // named agent configs from agents.yaml
}

// NewLauncherView creates a new launcher overlay. providerOpts maps provider
// names to their available models and modes. otelAvailable is true if the
// OTEL receiver is running (shows toggle in options).
func NewLauncherView(recentDirs []RecentDirEntry, providerOpts map[string]ProviderOptions, otelAvailable bool, lCfg LauncherConfig) *LauncherView {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/"
	}

	providers := make([]string, 0, len(providerOpts))
	for name := range providerOpts {
		providers = append(providers, name)
	}
	sort.Strings(providers)

	var models, modes []string
	if len(providers) > 0 {
		opts := providerOpts[providers[0]]
		models = opts.Models
		modes = opts.Modes
	}
	if len(models) == 0 {
		models = []string{"default"}
	}
	if len(modes) == 0 {
		modes = []string{"default"}
	}

	runtimes := []string{"local", "container"}
	if lCfg.RemoteAvailable {
		runtimes = append(runtimes, "remote")
	}
	runtimeCursor := 0
	for i, r := range runtimes {
		if r == lCfg.DefaultRuntime {
			runtimeCursor = i
			break
		}
	}

	executions := []string{"local", "hybrid"}
	executionCursor := 0
	for i, e := range executions {
		if e == lCfg.DefaultExecution {
			executionCursor = i
			break
		}
	}

	defaultShell := lCfg.DefaultShell
	if defaultShell == "" {
		if sh := os.Getenv("SHELL"); sh != "" {
			defaultShell = sh
		} else {
			defaultShell = "/bin/sh"
		}
	}
	shells := []string{defaultShell}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if candidate != defaultShell {
			shells = append(shells, candidate)
		}
	}

	sessionMgrs := lCfg.SessionManagers
	if len(sessionMgrs) == 0 {
		sessionMgrs = []string{"tmux"}
	}
	sessionMgrCursor := 0
	for i, s := range sessionMgrs {
		if s == lCfg.DefaultSessionManager {
			sessionMgrCursor = i
			break
		}
	}

	modeCursor := 0
	if lCfg.DefaultMode != "" {
		for i, m := range modes {
			if m == lCfg.DefaultMode {
				modeCursor = i
				break
			}
		}
	}

	environments := lCfg.Environments
	if len(environments) == 0 {
		environments = []string{"local"}
	}

	return &LauncherView{
		state:             statePickProvider,
		providers:         providers,
		recentDirs:        recentDirs,
		browsePath:        home,
		models:            models,
		modes:             modes,
		modeCursor:        modeCursor,
		runtimes:          runtimes,
		runtimeCursor:     runtimeCursor,
		executions:        executions,
		executionCursor:   executionCursor,
		shells:            shells,
		shellCursor:       0,
		sessionMgrs:       sessionMgrs,
		sessionMgrCursor:  sessionMgrCursor,
		profiles:          lCfg.Profiles,
		sandboxProfiles:   lCfg.SandboxProfiles,
		sandboxEnvs:       lCfg.SandboxEnvironments,
		defaultModeCursor: modeCursor,
		otelAvailable:     otelAvailable,
		otelEnabled:       otelAvailable,
		providerOpts:      providerOpts,
		defaultMode:       lCfg.DefaultMode,
		environments:      environments,
		envHealth:         lCfg.EnvironmentHealth,
		agentConfigs:      lCfg.AgentConfigs,
	}
}

// SkipToDirectory pre-selects a provider and jumps directly to the directory
// step, skipping the provider selection screen. Used by the :new picker flow.
func (l *LauncherView) SkipToDirectory(providerName string) {
	for i, p := range l.providers {
		if p == providerName {
			l.providerCursor = i
			break
		}
	}
	l.state = statePickDirectory
}

// SetSize sets the available dimensions for the overlay.
func (l *LauncherView) SetSize(w, h int) {
	l.width = w
	l.height = h
}

// SetQuickDirs sets the quick launch directories.
func (l *LauncherView) SetQuickDirs(dirs []string) {
	l.quickDirs = dirs
	// Default to Quick tab if we have quick dirs
	if len(dirs) > 0 {
		l.quickMode = true
		l.browseMode = false
	}
}

// Update handles key messages and returns a tea.Cmd if the launcher emits
// a LaunchMsg or LaunchCancelMsg.
func (l *LauncherView) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		key := msg.String()

		// Esc cancels at any step
		if key == "esc" {
			return func() tea.Msg { return LaunchCancelMsg{} }
		}

		switch l.state {
		case statePickProvider:
			return l.updateProvider(key)
		case statePickDirectory:
			return l.updateDirectory(key)
		case statePickResume:
			return l.updateResume(key)
		case statePickOptions:
			return l.updateOptions(key)
		}
	}
	return nil
}

func (l *LauncherView) totalProviderItems() int {
	return len(l.agentConfigs) + len(l.providers)
}

func (l *LauncherView) selectedIsConfig() bool {
	return l.providerCursor < len(l.agentConfigs)
}

func (l *LauncherView) selectedProviderName() string {
	if l.selectedIsConfig() {
		return l.agentConfigs[l.providerCursor].Runtime
	}
	return l.providers[l.providerCursor-len(l.agentConfigs)]
}

func (l *LauncherView) selectedConfigName() string {
	if l.selectedIsConfig() {
		return l.agentConfigs[l.providerCursor].Name
	}
	return ""
}

func (l *LauncherView) updateProvider(key string) tea.Cmd {
	maxIdx := l.totalProviderItems() - 1
	switch key {
	case "j", "down":
		if l.providerCursor < maxIdx {
			l.providerCursor++
		}
	case "k", "up":
		if l.providerCursor > 0 {
			l.providerCursor--
		}
	case "enter":
		providerName := l.selectedProviderName()
		if opts, ok := l.providerOpts[providerName]; ok {
			l.models = opts.Models
			l.modes = opts.Modes
		}
		l.modelCursor = 0
		l.modeCursor = 0

		// If a named config specifies a model, pre-select it
		if l.selectedIsConfig() {
			configModel := l.agentConfigs[l.providerCursor].Model
			if configModel != "" {
				for i, m := range l.models {
					if m == configModel {
						l.modelCursor = i
						break
					}
				}
			}
		}

		if l.defaultMode != "" {
			for i, m := range l.modes {
				if m == l.defaultMode {
					l.modeCursor = i
					break
				}
			}
		}
		l.state = statePickDirectory
		if l.browseMode {
			l.loadBrowseDir()
		}
	}
	return nil
}

func (l *LauncherView) updateDirectory(key string) tea.Cmd {
	switch key {
	case "tab":
		// Cycle: Quick → Recent → Browse → Quick
		if len(l.quickDirs) > 0 {
			// Three-tab mode
			if l.quickMode {
				// Quick → Recent
				l.quickMode = false
				l.browseMode = false
			} else if !l.browseMode {
				// Recent → Browse
				l.browseMode = true
				l.loadBrowseDir()
			} else {
				// Browse → Quick
				l.browseMode = false
				l.quickMode = true
			}
		} else {
			// Two-tab mode (no Quick dirs)
			l.browseMode = !l.browseMode
			if l.browseMode {
				l.loadBrowseDir()
			}
		}
		l.dirCursor = 0
		l.quickCursor = 0
		l.filterText = ""
	case "j", "down":
		if l.quickMode {
			if l.quickCursor < len(l.quickDirs)-1 {
				l.quickCursor++
			}
		} else {
			max := l.dirListLen() - 1
			if l.dirCursor < max {
				l.dirCursor++
			}
		}
	case "k", "up":
		if l.quickMode {
			if l.quickCursor > 0 {
				l.quickCursor--
			}
		} else {
			if l.dirCursor > 0 {
				l.dirCursor--
			}
		}
	case "enter":
		if l.quickMode {
			// Quick mode: select directory and advance
			if l.quickCursor < len(l.quickDirs) {
				l.advanceFromDir()
			}
		} else if l.browseMode {
			return l.handleBrowseEnter()
		} else {
			// Recent mode: select directory and advance
			if l.dirCursor < len(l.filteredRecent()) {
				l.advanceFromDir()
			}
		}
	case "s":
		// Select the current browse directory as the project dir
		if l.browseMode {
			l.advanceFromDir()
			return nil
		}
	case "backspace":
		if l.browseMode && l.filterText == "" {
			// Go up one directory
			l.browsePath = filepath.Dir(l.browsePath)
			l.dirCursor = 0
			l.loadBrowseDir()
		} else if len(l.filterText) > 0 {
			l.filterText = l.filterText[:len(l.filterText)-1]
		}
	default:
		if len(key) == 1 && key >= " " {
			l.filterText += key
			l.dirCursor = 0
		}
	}
	return nil
}

func (l *LauncherView) handleBrowseEnter() tea.Cmd {
	items := l.filteredBrowse()
	if l.dirCursor >= len(items) {
		return nil
	}
	entry := items[l.dirCursor]
	if entry.name == "." {
		// Select this directory
		l.advanceFromDir()
		return nil
	}
	if entry.name == ".." {
		l.browsePath = filepath.Dir(l.browsePath)
		l.dirCursor = 0
		l.filterText = ""
		l.loadBrowseDir()
		return nil
	}
	fullPath := filepath.Join(l.browsePath, entry.name)
	if entry.isDir {
		l.browsePath = fullPath
		l.dirCursor = 0
		l.filterText = ""
		l.loadBrowseDir()
	}
	return nil
}

func (l *LauncherView) hasMultipleEnvironments() bool {
	return len(l.environments) > 1
}

// optionProfile is the Profile row among the options: after every other row, whichever of those are shown.
const optionProfile = 7

// offeredProfiles is what the Profile row offers for the environment chosen: sandbox profiles in a sandbox
// environment, host profiles otherwise.
func (l *LauncherView) offeredProfiles() []controller.ProfileInfo {
	if l.hasMultipleEnvironments() && slices.Contains(l.sandboxEnvs, l.environments[l.envCursor]) {
		return l.sandboxProfiles
	}
	return l.profiles
}

// selectedProfile is the profile chosen, and false for none.
func (l *LauncherView) selectedProfile() (controller.ProfileInfo, bool) {
	offered := l.offeredProfiles()
	if l.profileCursor < 1 || l.profileCursor > len(offered) {
		return controller.ProfileInfo{}, false
	}
	return offered[l.profileCursor-1], true
}

// modeForProfile puts Permissions where the chosen profile starts, unless the owner set them by hand: the
// owner's default for a profile that loads the owner's setup (and for none), the agent's own for one that
// starts clean, which a global default must not reach.
func (l *LauncherView) modeForProfile() {
	if l.modeChosen {
		return
	}
	l.modeCursor = l.defaultModeCursor
	if p, ok := l.selectedProfile(); ok && !p.OwnerDefaults {
		for i, m := range l.modes {
			if m == "default" {
				l.modeCursor = i
			}
		}
	}
}

func (l *LauncherView) updateOptions(key string) tea.Cmd {
	// 0=model, 1=permissions, 2=environment (or runtime), 3=execution, 4=shell, 5=session, 6=otel
	maxField := 5
	if l.otelAvailable {
		maxField = 6
	}
	switch key {
	case "j", "down":
		if l.optionField < maxField {
			l.optionField++
		} else if l.optionField == maxField && len(l.offeredProfiles()) > 0 {
			l.optionField = optionProfile
		}
	case "k", "up":
		if l.optionField == optionProfile {
			l.optionField = maxField
		} else if l.optionField > 0 {
			l.optionField--
		}
	case "l", "right":
		switch l.optionField {
		case 0:
			if l.modelCursor < len(l.models)-1 {
				l.modelCursor++
			}
		case 1:
			if l.modeCursor < len(l.modes)-1 {
				l.modeCursor++
			}
			l.modeChosen = true
		case optionProfile:
			if l.profileCursor < len(l.offeredProfiles()) {
				l.profileCursor++
				l.modeForProfile()
			}
		case 2:
			if l.hasMultipleEnvironments() {
				if l.envCursor < len(l.environments)-1 {
					l.envCursor++
					l.profileCursor = 0 // another environment offers other profiles
					l.modeForProfile()
				}
			} else {
				if l.runtimeCursor < len(l.runtimes)-1 {
					l.runtimeCursor++
				}
			}
		case 3:
			if l.executionCursor < len(l.executions)-1 {
				l.executionCursor++
			}
		case 4:
			if l.shellCursor < len(l.shells)-1 {
				l.shellCursor++
			}
		case 5:
			if l.sessionMgrCursor < len(l.sessionMgrs)-1 {
				l.sessionMgrCursor++
			}
		case 6:
			l.otelEnabled = !l.otelEnabled
		}
	case "h", "left":
		switch l.optionField {
		case 0:
			if l.modelCursor > 0 {
				l.modelCursor--
			}
		case 1:
			if l.modeCursor > 0 {
				l.modeCursor--
			}
			l.modeChosen = true
		case optionProfile:
			if l.profileCursor > 0 {
				l.profileCursor--
				l.modeForProfile()
			}
		case 2:
			if l.hasMultipleEnvironments() {
				if l.envCursor > 0 {
					l.envCursor--
					l.profileCursor = 0 // another environment offers other profiles
					l.modeForProfile()
				}
			} else {
				if l.runtimeCursor > 0 {
					l.runtimeCursor--
				}
			}
		case 3:
			if l.executionCursor > 0 {
				l.executionCursor--
			}
		case 4:
			if l.shellCursor > 0 {
				l.shellCursor--
			}
		case 5:
			if l.sessionMgrCursor > 0 {
				l.sessionMgrCursor--
			}
		case 6:
			l.otelEnabled = !l.otelEnabled
		}
	case " ":
		if l.optionField == 6 {
			l.otelEnabled = !l.otelEnabled
		}
	case "enter":
		return l.emitLaunch()
	}
	return nil
}

// advanceFromDir transitions from directory selection to the resume step.
// Looks up recent sessions for the selected directory; if none exist,
// skips straight to options (new session).
func (l *LauncherView) advanceFromDir() {
	dir := l.selectedDir()
	provider := ""
	if l.providerCursor < len(l.providers) {
		provider = l.selectedProviderName()
	}

	// Only Claude supports resume for now
	if provider != "claude" || dir == "" {
		l.state = statePickOptions
		return
	}

	sessions, _ := history.Discover(history.DiscoverOpts{Dir: dir, Limit: 5}, "")
	// Filter out near-empty sessions
	var meaningful []history.Session
	for _, s := range sessions {
		if s.TurnCount > 5 || s.CostUSD > 0 {
			meaningful = append(meaningful, s)
		}
	}

	if len(meaningful) == 0 {
		l.state = statePickOptions
		return
	}

	l.resumeSessions = meaningful
	l.resumeCursor = 0 // "New session" is default
	l.state = statePickResume
}

func (l *LauncherView) updateResume(key string) tea.Cmd {
	maxIdx := len(l.resumeSessions) // 0 = new session, 1..N = resume options
	switch key {
	case "j", "down":
		if l.resumeCursor < maxIdx {
			l.resumeCursor++
		}
	case "k", "up":
		if l.resumeCursor > 0 {
			l.resumeCursor--
		}
	case "esc":
		l.state = statePickDirectory
		l.resumeCursor = 0
	case "enter":
		if l.resumeCursor == 0 {
			// New session
			l.state = statePickOptions
			return nil
		}
		// Resume selected session
		s := l.resumeSessions[l.resumeCursor-1]
		return func() tea.Msg {
			return LaunchResumeMsg{
				SessionID: s.ID,
				Dir:       s.ResumeDir(),
				FilePath:  s.FilePath,
			}
		}
	}
	return nil
}

func (l *LauncherView) emitLaunch() tea.Cmd {
	dir := l.selectedDir()
	if dir == "" {
		return nil
	}

	model := l.models[l.modelCursor]
	if model == "default" {
		model = ""
	}
	mode := l.modes[l.modeCursor]
	if mode == "default" {
		mode = ""
	}

	runtime := l.runtimes[l.runtimeCursor]
	envName := ""
	if l.hasMultipleEnvironments() {
		envName = l.environments[l.envCursor]
	}

	msg := LaunchMsg{
		Provider:       l.selectedProviderName(),
		Dir:            dir,
		Model:          model,
		Mode:           mode,
		Runtime:        runtime,
		Execution:      l.executions[l.executionCursor],
		Shell:          l.shells[l.shellCursor],
		SessionManager: l.sessionMgrs[l.sessionMgrCursor],
		OTELEnabled:    l.otelEnabled,
		Environment:    envName,
		AgentConfig:    l.selectedConfigName(),
	}
	msg.ModeChosen = l.modeChosen
	if p, ok := l.selectedProfile(); ok {
		msg.Profile = p.Name
	}
	return func() tea.Msg { return msg }
}

func (l *LauncherView) selectedDir() string {
	if l.quickMode {
		if l.quickCursor < len(l.quickDirs) {
			return l.quickDirs[l.quickCursor]
		}
		return ""
	}
	if l.browseMode {
		return l.browsePath
	}
	filtered := l.filteredRecent()
	if l.dirCursor < len(filtered) {
		return filtered[l.dirCursor].Path
	}
	return ""
}

// --- View rendering ---

// View renders the launcher overlay as a full-screen replacement.
func (l *LauncherView) View() string {
	var content string
	switch l.state {
	case statePickProvider:
		content = l.viewProvider()
	case statePickDirectory:
		content = l.viewDirectory()
	case statePickResume:
		content = l.viewResume()
	case statePickOptions:
		content = l.viewOptions()
	}

	// Render content lines with left padding for centering
	contentLines := strings.Split(content, "\n")
	maxContentW := 0
	for _, line := range contentLines {
		if w := lipgloss.Width(line); w > maxContentW {
			maxContentW = w
		}
	}

	leftPad := (l.width - maxContentW) / 2
	if leftPad < 2 {
		leftPad = 2
	}
	topPad := (l.height - len(contentLines)) / 3
	if topPad < 1 {
		topPad = 1
	}

	var b strings.Builder

	// Top padding (blank lines fill screen above the content)
	for i := 0; i < topPad; i++ {
		b.WriteString(strings.Repeat(" ", l.width) + "\n")
	}

	// Top border
	borderW := maxContentW + 4
	pad := strings.Repeat(" ", leftPad-1)
	b.WriteString(pad + launcherBoxBorderStyle.Render("┌"+strings.Repeat("─", borderW)+"┐") + "\n")

	// Content lines with border
	for _, line := range contentLines {
		lineW := lipgloss.Width(line)
		rightFill := maxContentW - lineW + 2
		if rightFill < 0 {
			rightFill = 0
		}
		b.WriteString(pad + launcherBoxBorderStyle.Render("│") + "  " + line + strings.Repeat(" ", rightFill) + launcherBoxBorderStyle.Render("│") + "\n")
	}

	// Bottom border
	b.WriteString(pad + launcherBoxBorderStyle.Render("└"+strings.Repeat("─", borderW)+"┘") + "\n")

	// Fill remaining height
	rendered := topPad + len(contentLines) + 2 // +2 for top/bottom borders
	for i := rendered; i < l.height; i++ {
		b.WriteString(strings.Repeat(" ", l.width) + "\n")
	}

	return b.String()
}

func (l *LauncherView) viewProvider() string {
	var b strings.Builder
	b.WriteString(launcherTitleStyle.Render("Launch Agent"))
	b.WriteString("\n\n")

	idx := 0

	if len(l.agentConfigs) > 0 {
		b.WriteString(launcherLabelStyle.Render("Configured:"))
		b.WriteString("\n")
		for _, ac := range l.agentConfigs {
			cursor := "  "
			style := launcherOptionStyle
			if idx == l.providerCursor {
				cursor = "▸ "
				style = launcherSelectedStyle
			}
			label := style.Render(ac.Name)
			if ac.Model != "" {
				label += "  " + launcherDimStyle.Render(ac.Runtime+"/"+ac.Model)
			} else {
				label += "  " + launcherDimStyle.Render(ac.Runtime)
			}
			b.WriteString(cursor + label + "\n")
			idx++
		}
		b.WriteString("\n")
		b.WriteString(launcherLabelStyle.Render("Quick Launch:"))
		b.WriteString("\n")
	} else {
		b.WriteString(launcherLabelStyle.Render("Provider:"))
		b.WriteString("\n")
	}

	for _, p := range l.providers {
		cursor := "  "
		style := launcherOptionStyle
		if idx == l.providerCursor {
			cursor = "▸ "
			style = launcherSelectedStyle
		}
		b.WriteString(cursor + style.Render(p) + "\n")
		idx++
	}

	b.WriteString("\n")
	b.WriteString(launcherHintStyle.Render("j/k:select  Enter:next  Esc:cancel"))
	return b.String()
}

func (l *LauncherView) viewDirectory() string {
	var b strings.Builder
	b.WriteString(launcherTitleStyle.Render("Launch Agent"))
	b.WriteString("  ")
	b.WriteString(launcherLabelStyle.Render(l.selectedProviderName()))
	b.WriteString("\n\n")

	// Tabs (Quick, Recent, Browse or just Recent, Browse)
	if len(l.quickDirs) > 0 {
		// Three-tab mode
		quickTab := launcherInactiveTabStyle.Render("Quick")
		recentTab := launcherInactiveTabStyle.Render("Recent")
		browseTab := launcherInactiveTabStyle.Render("Browse")
		if l.quickMode {
			quickTab = launcherActiveTabStyle.Render("Quick")
		} else if !l.browseMode {
			recentTab = launcherActiveTabStyle.Render("Recent")
		} else {
			browseTab = launcherActiveTabStyle.Render("Browse")
		}
		b.WriteString(launcherLabelStyle.Render("Directory: ") + quickTab + " " + recentTab + " " + browseTab)
	} else {
		// Two-tab mode (no Quick dirs)
		recentTab := launcherInactiveTabStyle.Render("Recent")
		browseTab := launcherInactiveTabStyle.Render("Browse")
		if !l.browseMode {
			recentTab = launcherActiveTabStyle.Render("Recent")
		} else {
			browseTab = launcherActiveTabStyle.Render("Browse")
		}
		b.WriteString(launcherLabelStyle.Render("Directory: ") + recentTab + " " + browseTab)
	}
	b.WriteString("\n\n")

	if l.quickMode {
		b.WriteString(l.viewQuick())
	} else if l.browseMode {
		b.WriteString(l.viewBrowse())
	} else {
		b.WriteString(l.viewRecent())
	}

	b.WriteString("\n")
	if l.filterText != "" {
		b.WriteString(launcherPathStyle.Render("/" + l.filterText))
		b.WriteString("\n")
	}

	hints := "j/k:select  Enter:pick  Tab:next  Esc:cancel"
	if l.browseMode {
		hints = "j/k:nav  Enter:open  .:select  Backspace:up  Tab:next  Esc:cancel"
	}
	b.WriteString(launcherHintStyle.Render(hints))
	return b.String()
}

func (l *LauncherView) viewQuick() string {
	var b strings.Builder

	if len(l.quickDirs) == 0 {
		b.WriteString(launcherDimStyle.Render("  No quick launch directories configured.\n"))
		b.WriteString(launcherDimStyle.Render("  Press Tab to browse recent.\n"))
		return b.String()
	}

	for i, dir := range l.quickDirs {
		cursor := "  "
		style := launcherOptionStyle
		if i == l.quickCursor {
			cursor = "▸ "
			style = launcherSelectedStyle
		}

		// Extract basename for display
		basename := filepath.Base(dir)
		// Truncate full path if too long
		displayPath := dir
		maxPathLen := 50
		if len(displayPath) > maxPathLen {
			displayPath = "..." + displayPath[len(displayPath)-(maxPathLen-3):]
		}

		line := style.Render(basename)
		line += "  " + launcherDimStyle.Render(displayPath)
		b.WriteString(cursor + line + "\n")
	}
	return b.String()
}

func (l *LauncherView) viewRecent() string {
	var b strings.Builder
	filtered := l.filteredRecent()

	if len(filtered) == 0 {
		b.WriteString(launcherDimStyle.Render("  No recent directories found.\n"))
		b.WriteString(launcherDimStyle.Render("  Press Tab to browse.\n"))
		return b.String()
	}

	maxVisible := 10
	start := 0
	if l.dirCursor >= maxVisible {
		start = l.dirCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(filtered) {
		end = len(filtered)
	}

	for i := start; i < end; i++ {
		d := filtered[i]
		cursor := "  "
		style := launcherOptionStyle
		if i == l.dirCursor {
			cursor = "▸ "
			style = launcherSelectedStyle
		}

		line := style.Render(d.Display)
		if d.Age != "" {
			line += "  " + launcherDimStyle.Render(d.Age)
		}
		b.WriteString(cursor + line + "\n")
	}
	return b.String()
}

func (l *LauncherView) viewBrowse() string {
	var b strings.Builder

	// Show current path
	b.WriteString(launcherPathStyle.Render(l.browsePath))
	b.WriteString("\n\n")

	items := l.filteredBrowse()
	if len(items) == 0 {
		b.WriteString(launcherDimStyle.Render("  Empty directory\n"))
		return b.String()
	}

	maxVisible := 10
	start := 0
	if l.dirCursor >= maxVisible {
		start = l.dirCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(items) {
		end = len(items)
	}

	for i := start; i < end; i++ {
		entry := items[i]
		cursor := "  "
		style := launcherOptionStyle
		if i == l.dirCursor {
			cursor = "▸ "
			style = launcherSelectedStyle
		}

		var label string
		if entry.name == "." {
			label = "✓ SELECT THIS DIRECTORY"
		} else if entry.isDir {
			label = "📁 " + entry.name
		} else {
			label = "  " + entry.name
		}
		b.WriteString(cursor + style.Render(label) + "\n")
	}
	return b.String()
}

func (l *LauncherView) viewResume() string {
	dir := l.selectedDir()
	shortDir := dir
	if len(shortDir) > 40 {
		shortDir = "..." + shortDir[len(shortDir)-37:]
	}
	provider := l.selectedProviderName()

	var lines []string
	lines = append(lines, launcherTitleStyle.Render(fmt.Sprintf("  Launch %s in %s", provider, shortDir)))
	lines = append(lines, "")

	// "New session" option
	marker := "  ○ "
	style := launcherOptionStyle
	if l.resumeCursor == 0 {
		marker = "  ● "
		style = launcherSelectedStyle
	}
	lines = append(lines, style.Render(marker+"New session"))
	lines = append(lines, "")

	// Recent sessions to resume
	for i, s := range l.resumeSessions {
		marker = "  ○ "
		style = launcherOptionStyle
		if l.resumeCursor == i+1 {
			marker = "  ● "
			style = launcherSelectedStyle
		}

		prompt := history.ShownTitle(s)
		if prompt == "" {
			prompt = "(no prompt)"
		}
		if len(prompt) > 50 {
			prompt = prompt[:47] + "..."
		}
		age := formatAge(s.LastActive)
		label := fmt.Sprintf("Resume: %s  (%s)", prompt, age)
		lines = append(lines, style.Render(marker+label))
	}

	lines = append(lines, "")
	lines = append(lines, launcherHintStyle.Render("  ↑↓ select  Enter launch  Esc back"))

	return strings.Join(lines, "\n")
}

func (l *LauncherView) viewOptions() string {
	var b strings.Builder
	b.WriteString(launcherTitleStyle.Render("Launch Agent"))
	b.WriteString("  ")
	b.WriteString(launcherLabelStyle.Render(l.selectedProviderName()))
	b.WriteString("\n")

	dir := l.selectedDir()
	if len(dir) > 40 {
		dir = "..." + dir[len(dir)-37:]
	}
	b.WriteString(launcherPathStyle.Render(dir))
	b.WriteString("\n\n")

	b.WriteString(l.renderOptionRow("Model:", l.models, l.modelCursor, l.optionField == 0))
	b.WriteString(l.renderOptionRow("Permissions:", l.modes, l.modeCursor, l.optionField == 1))
	if l.hasMultipleEnvironments() {
		b.WriteString(l.renderEnvRow(l.optionField == 2))
	} else {
		b.WriteString(l.renderOptionRow("Runtime:", l.runtimes, l.runtimeCursor, l.optionField == 2))
	}
	b.WriteString(l.renderOptionRow("Execution:", l.executions, l.executionCursor, l.optionField == 3))
	b.WriteString(l.renderOptionRow("Shell:", l.shells, l.shellCursor, l.optionField == 4))
	b.WriteString(l.renderOptionRow("Session:", l.sessionMgrs, l.sessionMgrCursor, l.optionField == 5))

	if l.otelAvailable {
		otelLabel := launcherLabelStyle.Render(fmt.Sprintf("%-13s", "Tracing:"))
		warnStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))
		var otelValue string
		if l.otelEnabled {
			onText := "ON"
			warn := warnStyle.Render(" (no assistant responses in trace view)")
			if l.optionField == 6 {
				otelValue = launcherSelectedStyle.Render(" "+onText+" ") + warn
			} else {
				otelValue = launcherOptionStyle.Render(onText) + warn
			}
		} else {
			if l.optionField == 6 {
				otelValue = launcherSelectedStyle.Render(" OFF ")
			} else {
				otelValue = launcherOptionStyle.Render("OFF")
			}
		}
		b.WriteString(otelLabel + otelValue + "\n")
	}

	// The profile to start from: none, or one that starts on this machine, with what it means under the row.
	if offered := l.offeredProfiles(); len(offered) > 0 {
		names := []string{"none"}
		for _, p := range offered {
			names = append(names, plain(p.Name))
		}
		b.WriteString(l.renderOptionRow("Profile:", names, l.profileCursor, l.optionField == optionProfile))
		if p, ok := l.selectedProfile(); ok && p.Note != "" {
			b.WriteString(launcherHintStyle.Render(fmt.Sprintf("%-13s%s", "", p.Note)) + "\n")
		}
	}

	b.WriteString("\n")
	b.WriteString(launcherHintStyle.Render("j/k:field  h/l:option  Space:toggle  Enter:launch  Esc:cancel"))
	return b.String()
}

func (l *LauncherView) renderOptionRow(label string, options []string, cursor int, active bool) string {
	row := launcherLabelStyle.Render(fmt.Sprintf("%-13s", label))
	for i, opt := range options {
		if i == cursor {
			if active {
				row += launcherSelectedStyle.Render(" [" + opt + "] ")
			} else {
				row += lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB")).Render(" [" + opt + "] ")
			}
		} else {
			row += launcherOptionStyle.Render("  " + opt + "  ")
		}
	}
	return row + "\n"
}

func (l *LauncherView) renderEnvRow(active bool) string {
	readyStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E"))
	downStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))

	row := launcherLabelStyle.Render(fmt.Sprintf("%-13s", "Environment:"))
	for i, env := range l.environments {
		label := env
		if l.envHealth != nil {
			if status, ok := l.envHealth[env]; ok {
				if status == "ready" {
					label = env + " " + readyStyle.Render("●")
				} else {
					label = env + " " + downStyle.Render("●")
				}
			}
		}
		if i == l.envCursor {
			if active {
				row += launcherSelectedStyle.Render(" [" + label + "] ")
			} else {
				row += lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB")).Render(" [" + label + "] ")
			}
		} else {
			row += launcherOptionStyle.Render("  " + label + "  ")
		}
	}
	return row + "\n"
}

// --- Helpers ---

func (l *LauncherView) dirListLen() int {
	if l.browseMode {
		return len(l.filteredBrowse())
	}
	return len(l.filteredRecent())
}

func (l *LauncherView) filteredRecent() []RecentDirEntry {
	if l.filterText == "" {
		return l.recentDirs
	}
	needle := strings.ToLower(l.filterText)
	var result []RecentDirEntry
	for _, d := range l.recentDirs {
		if strings.Contains(strings.ToLower(d.Display), needle) ||
			strings.Contains(strings.ToLower(d.Path), needle) {
			result = append(result, d)
		}
	}
	return result
}

func (l *LauncherView) filteredBrowse() []browseEntry {
	if l.filterText == "" {
		return l.browseItems
	}
	needle := strings.ToLower(l.filterText)
	var result []browseEntry
	for _, e := range l.browseItems {
		if strings.Contains(strings.ToLower(e.name), needle) {
			result = append(result, e)
		}
	}
	return result
}

func (l *LauncherView) loadBrowseDir() {
	l.browseItems = nil

	// "." means select this directory
	l.browseItems = append(l.browseItems, browseEntry{name: ".", isDir: true})

	// ".." to go up
	if l.browsePath != "/" {
		l.browseItems = append(l.browseItems, browseEntry{name: "..", isDir: true})
	}

	entries, err := os.ReadDir(l.browsePath)
	if err != nil {
		return
	}

	// Sort: directories first, then alphabetical
	sort.Slice(entries, func(i, j int) bool {
		iDir := entries[i].IsDir()
		jDir := entries[j].IsDir()
		if iDir != jDir {
			return iDir
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})

	for _, e := range entries {
		// Skip hidden files/dirs
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		l.browseItems = append(l.browseItems, browseEntry{
			name:  e.Name(),
			isDir: e.IsDir(),
		})
	}
}
