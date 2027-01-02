package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SupportedProviders is the canonical list of provider names aimux recognises.
// Add a new entry here when onboarding a new provider — tests and validation
// derive from this list automatically.
var SupportedProviders = []string{"claude", "codex"}

// Config holds the aimux configuration.
type Config struct {
	Providers        map[string]ProviderConfig    `yaml:"providers"`
	RefreshInterval  string                       `yaml:"refresh_interval"`
	Runtime          string                       `yaml:"runtime"`            // WHERE: "local" or "container" (default: local)
	Execution        string                       `yaml:"execution"`          // WHERE tools run: "local" or "hybrid" (default: local)
	Shell            string                       `yaml:"shell"`              // WHICH shell: e.g. "/bin/zsh" (default: $SHELL)
	SessionManager   string                       `yaml:"session_manager"`    // SESSION: "tmux" or "iterm" (default: tmux)
	DefaultMode      string                       `yaml:"default_mode"`       // PERMISSIONS: "default", "bypass", "plan", "acceptEdits", "dontAsk"
	Export           ExportConfig                 `yaml:"export"`             // OTEL export settings
	OTELReceiver     OTELReceiverConfig           `yaml:"otel"`               // OTEL receiver settings
	Resume           ResumeConfig                 `yaml:"resume"`             // resume defaults
	Sessions         SessionsConfig               `yaml:"sessions"`           // session history settings
	Notifications    NotificationsConfig          `yaml:"notifications"`      // macOS notification settings
	Kubernetes       K8sProviderConfig            `yaml:"kubernetes"`         // Kubernetes provider settings
	Remote           RemoteConfig                 `yaml:"remote"`             // Remote backend (OpenShell or K8s)
	RemoteAccess     RemoteAccessConfig           `yaml:"remote_access"`      // API for clients on other devices
	QuickLaunch      QuickLaunchConfig            `yaml:"quick_launch"`       // quick launch directories
	Tasks            TasksConfig                  `yaml:"tasks"`              // Google Tasks integration
	Jobs             JobsConfig                   `yaml:"jobs"`               // recurring jobs aimux lists
	AutoArchiveAfter string                       `yaml:"auto_archive_after"` // idle duration before auto-archiving (e.g. "1h", "30m")
	Badges           []BadgeRule                  `yaml:"badges"`             // project file badge rules
	Runtimes         map[string]RuntimeConfig     `yaml:"runtimes"`           // named runtime environments
	ROI              ROIConfig                    `yaml:"roi"`                // per-session ROI settings
	Coordination     CoordinationConfig           `yaml:"coordination"`       // coordination backend settings
	Environments     map[string]EnvironmentConfig `yaml:"environments"`       // named environments for agent execution
	AgentConfigs     []AgentConfig                `yaml:"-"`                  // loaded from agents.yaml, not config.yaml
}

// K8sProviderConfig holds connection settings for the Kubernetes agent provider.
// Agents are discovered via Redis heartbeats rather than local process scanning.
//
// K8s is considered enabled when RedisURL is set (Enabled field is kept for
// backward compatibility but RedisURL is the real gate).
type K8sProviderConfig struct {
	Enabled      bool         `yaml:"enabled"`
	RedisURL     string       `yaml:"redis_url"`     // e.g. "redis://:pass@localhost:6380"
	TeamID       string       `yaml:"team_id"`       // Redis team key prefix, e.g. "my-team"
	Namespace    string       `yaml:"namespace"`     // K8s namespace, e.g. "agents"
	Kubeconfig   string       `yaml:"kubeconfig"`    // path to kubeconfig; empty = KUBECONFIG env or in-cluster
	OTELEndpoint string       `yaml:"otel_endpoint"` // e.g. "http://<elb>:4318" — OTel Collector for remote agent traces
	MaxAgents    int          `yaml:"max_agents"`
	MaxCostUSD   float64      `yaml:"max_cost_usd"`
	MCP          K8sMCPConfig `yaml:"mcp"`
}

// K8sMCPConfig holds settings for auto-registering the MCP server.
type K8sMCPConfig struct {
	AutoRegister bool `yaml:"auto_register"`
}

// IsActive returns true when K8s is configured and usable.
// Requires both enabled flag and a Redis URL.
func (c K8sProviderConfig) IsActive() bool {
	return c.Enabled && c.RedisURL != ""
}

// RemoteConfig holds settings for the remote agent backend.
// RemoteAccessConfig configures `aimux remote serve`, the API that phones and
// other devices reach through `tailscale serve`.

type RemoteAccessConfig struct {
	Port            int        `yaml:"port"`             // on 127.0.0.1 (default 7382)
	AllowedLogins   []string   `yaml:"allowed_logins"`   // Tailscale logins admitted; empty admits nobody
	Hostnames       []string   `yaml:"hostnames"`        // trusted Host names (this machine's tailnet names); default: detected from tailscale
	Adapter         string     `yaml:"adapter"`          // ACP adapter command for Claude sessions
	MaxRuns         int        `yaml:"max_runs"`         // live adapters at once (default 2)
	ApprovalTimeout string     `yaml:"approval_timeout"` // unanswered approvals are denied after this (default 10m)
	Push            PushConfig `yaml:"push"`             // notify phones of approvals; off unless configured

	TerminalInput TerminalInputConfig `yaml:"terminal_input"` // type phone messages into terminal sessions; off unless enabled
	Links         LinksConfig         `yaml:"links"`          // where clients link Jira keys in replies

	// DeviceLogin requires a paired device and Face ID on top of the tailnet
	// check; nil (unset) means on. Read it with DeviceLoginOn.
	DeviceLogin *bool `yaml:"device_login"`
	// StepUpLegacy applies the step-up of host profiles (a device login in
	// the last 60 seconds, from a Secure Enclave device) to new sessions
	// started without a profile too. Off: those are as before profiles.
	StepUpLegacy bool `yaml:"step_up_legacy"`
}

// DeviceLoginOn reports whether the remote API requires device login: true
// unless remote_access.device_login is set to false.
func (c RemoteAccessConfig) DeviceLoginOn() bool {
	return c.DeviceLogin == nil || *c.DeviceLogin
}

// LinksConfig tells clients which Jira keys to link. Nothing is linked
// unless jira_base is set; only keys of a listed project become links, so
// "UTF-8" never does.
type LinksConfig struct {
	JiraBase     string   `yaml:"jira_base"`     // e.g. https://issues.example.com
	JiraProjects []string `yaml:"jira_projects"` // project keys, e.g. [WID, OPS]
}

// TerminalInputConfig controls typing phone messages into Claude Code sessions
// open in a terminal. Everything is off by default.
type TerminalInputConfig struct {
	Enabled         bool `yaml:"enabled"`
	AllowWhileInUse bool `yaml:"allow_while_in_use"` // skip the 120 s Mac-idle check
	// AllowSlashCommands lets a message start with "/" (a Claude Code slash
	// command such as /clear). A leading "!" (bash mode) is always refused.
	AllowSlashCommands bool `yaml:"allow_slash_commands"`
	// KeepDrafts keeps a draft left in the input box: a message is refused
	// (draft_in_box) instead of replacing it. Claude Code's grey suggestion
	// is never a draft and is always typed over.
	KeepDrafts bool `yaml:"keep_drafts"`
}

// PushConfig turns on approval notifications; each sender is on when its
// topic is set.
type PushConfig struct {
	Ntfy NtfyConfig `yaml:"ntfy"`
	APNs APNsConfig `yaml:"apns"`
}

// NtfyConfig publishes approvals to an ntfy topic.
type NtfyConfig struct {
	Server   string `yaml:"server"`    // default https://ntfy.sh
	Topic    string `yaml:"topic"`     // anyone who knows it can read it on a public server
	TokenEnv string `yaml:"token_env"` // environment variable holding an access token; optional
	ClickURL string `yaml:"click_url"` // web client opened by a tap (default https://<tailnet name>:8443/app/)
}

// APNsConfig sends approvals to the aimux iPhone app through Apple.
type APNsConfig struct {
	KeyFile string `yaml:"key_file"` // token signing key (.p8) from the Apple Developer account
	KeyID   string `yaml:"key_id"`
	TeamID  string `yaml:"team_id"`
	Topic   string `yaml:"topic"` // the app's bundle id
}

type RemoteConfig struct {
	Backend  string `yaml:"backend"`   // "openshell" or "k8s"
	Gateway  string `yaml:"gateway"`   // OpenShell gateway URL
	Image    string `yaml:"image"`     // default sandbox image
	WarmPool int    `yaml:"warm_pool"` // number of pre-created sandboxes
}

// ResumeConfig holds defaults for the resume command.
type ResumeConfig struct {
	SkipPermissions bool `yaml:"skip_permissions"` // always pass --dangerously-skip-permissions
}

// SessionsConfig holds settings for the session history feature.
type SessionsConfig struct {
	AutoTitle  bool   `yaml:"auto_title"`  // generate titles via LLM on discovery
	TitleModel string `yaml:"title_model"` // "haiku" (default), "sonnet", "opus"
	APIKey     string `yaml:"api_key"`     // API key for title generation (overrides env vars)
	// NamingDailyLimit caps automatic titles and descriptions per local day
	// (sessions sent to the model); "Update summary" is not limited.
	NamingDailyLimit int `yaml:"naming_daily_limit"`
}

// NotificationsConfig controls macOS notification behavior.
type NotificationsConfig struct {
	Enabled   bool `yaml:"enabled"`    // master switch (default: true)
	OnWaiting bool `yaml:"on_waiting"` // agent needs permission (default: true)
	OnError   bool `yaml:"on_error"`   // agent crashed (default: true)
	OnIdle    bool `yaml:"on_idle"`    // agent finished turn (default: false)
	OnDone    bool `yaml:"on_done"`    // agent finished (default: true)
	Sound     bool `yaml:"sound"`      // play macOS sound (default: false)
	Bell      bool `yaml:"bell"`       // terminal bell on attention events (default: true)
	Desktop   bool `yaml:"desktop"`    // macOS notification center (default: true)
}

// ExportConfig holds settings for exporting traces via OTLP/HTTP.
type ExportConfig struct {
	Endpoint string            `yaml:"endpoint"`          // OTLP/HTTP endpoint, e.g., "localhost:5001"
	Insecure bool              `yaml:"insecure"`          // true for HTTP (no TLS), default true
	Headers  map[string]string `yaml:"headers,omitempty"` // extra HTTP headers for the export endpoint

	// Backend-specific settings
	MLflow MLflowConfig `yaml:"mlflow,omitempty"` // MLflow-specific config
}

// MLflowConfig holds MLflow-specific export settings.
type MLflowConfig struct {
	ExperimentID string `yaml:"experiment_id"` // MLflow experiment ID
}

// OTELReceiverConfig holds settings for the embedded OTLP/HTTP receiver.
type OTELReceiverConfig struct {
	Enabled bool `yaml:"enabled"` // false by default
	Port    int  `yaml:"port"`    // default 4318
}

// ProviderConfig controls a single provider's behaviour.
type ProviderConfig struct {
	Enabled bool   `yaml:"enabled"`
	Binary  string `yaml:"binary,omitempty"`
}

// QuickLaunchConfig holds directories for quick agent launch.
type QuickLaunchConfig struct {
	Directories []string `yaml:"directories"`
}

// BadgeRule maps a project file path to a badge display.
type BadgeRule struct {
	Path     string `yaml:"path"`
	JSONPath string `yaml:"json_path"`
	Label    string `yaml:"label"`
	Color    string `yaml:"color"`
}

// RuntimeConfig holds settings for a named runtime environment.
type RuntimeConfig struct {
	Type    string `yaml:"type"`              // "local", "container", "openshell"
	Engine  string `yaml:"engine,omitempty"`  // container engine: "podman" or "docker"
	Image   string `yaml:"image,omitempty"`   // container image
	Sandbox bool   `yaml:"sandbox,omitempty"` // enable sandbox policy (openshell)
}

// ROIConfig holds settings for per-session ROI calculation.
type ROIConfig struct {
	HourlyRate float64 `yaml:"hourly_rate"` // developer hourly rate in USD (default: 150)
}

// CoordinationConfig holds settings for the multi-agent coordination backend.
type CoordinationConfig struct {
	RedisURL string `yaml:"redis_url"`
	TeamID   string `yaml:"team_id"`
}

// EnvironmentConfig holds settings for a named environment where agents can execute.
type EnvironmentConfig struct {
	Type       string `yaml:"type"`    // "local", "openshell", "k8s"
	Gateway    string `yaml:"gateway"` // OpenShell gateway URL
	Insecure   bool   `yaml:"insecure"`
	Image      string `yaml:"image"`
	RedisURL   string `yaml:"redis_url"` // K8s only
	Namespace  string `yaml:"namespace"`
	Kubeconfig string `yaml:"kubeconfig"`
}

// JobsConfig says which recurring jobs aimux lists.
type JobsConfig struct {
	Launchd LaunchdJobsConfig `yaml:"launchd"`
	// RemoteRun names the jobs a paired phone may run, pause and resume, by name or label; none by default.
	RemoteRun []string `yaml:"remote_run"`
	// Openshell are the jobs that run in an OpenShell sandbox; `aimux jobs apply` gives them to launchd.
	Openshell []OpenshellJobConfig `yaml:"openshell"`
}

// OpenshellJobConfig is a recurring command that runs in a new OpenShell sandbox each time.
type OpenshellJobConfig struct {
	Name      string   `yaml:"name"`
	Gateway   string   `yaml:"gateway"`   // an `openshell gateway list` name
	Workspace string   `yaml:"workspace"` // the gateway's "default" one when empty
	Image     string   `yaml:"image"`     // needs /bin/sh and tar
	Schedule  string   `yaml:"schedule"`  // "Sun,Wed 01:00", "daily 07:30,13:30"
	Command   []string `yaml:"command"`   // leaves its results in $AIMUX_OUT
	Policy    string   `yaml:"policy"`    // a sandbox policy file; ~/ is the home folder
	Providers []string `yaml:"providers"` // OpenShell credential providers
	Inputs    []string `yaml:"inputs"`    // files and folders each run gets a copy of in $AIMUX_IN; ~/ is the home folder
	After     []string `yaml:"after"`     // runs on this computer in the folder with the results; ~/ at the start of a word is the home folder
	Timeout   string   `yaml:"timeout"`   // how long to wait for a run, "3h" by default
}

// LaunchdJobsConfig narrows the launchd jobs listed and can say more about their runs than an exit code. Both are optional.
type LaunchdJobsConfig struct {
	LabelPrefixes []string `yaml:"label_prefixes"` // e.g. ["com.me."]; none lists every job
	HealthCommand []string `yaml:"health_command"` // prints {"jobs": [...]}; ~/ at the start of a word is the home folder
}

// TasksConfig holds settings for Google Tasks integration.
type TasksConfig struct {
	Backend        string `yaml:"backend"`         // "auto", "mcp", or "api"
	MCPEndpoint    string `yaml:"mcp_endpoint"`    // MCP server endpoint URL
	DefaultList    string `yaml:"default_list"`    // default task list ID
	PromptTemplate string `yaml:"prompt_template"` // template for agent prompts
}

// Default returns the configuration used when no config file is present.
// All known providers are enabled. The Kubernetes provider is disabled by
// default because it requires a Redis URL and team ID to be useful.
// A default "local" environment is always created.
func Default() Config {
	return Config{
		Providers: func() map[string]ProviderConfig {
			m := make(map[string]ProviderConfig, len(SupportedProviders))
			for _, name := range SupportedProviders {
				m[name] = ProviderConfig{Enabled: true}
			}
			return m
		}(),
		RefreshInterval: "2s",
		Runtime:         "local",
		SessionManager:  "tmux",
		Sessions: SessionsConfig{
			TitleModel:       "haiku",
			NamingDailyLimit: 20,
		},
		Notifications: NotificationsConfig{
			Enabled:   true,
			OnWaiting: true,
			OnError:   true,
			OnIdle:    false,
			OnDone:    true,
			Sound:     false,
			Bell:      true,
			Desktop:   true,
		},
		Kubernetes: K8sProviderConfig{
			Enabled:   false,
			Namespace: "agents",
		},
		ROI: ROIConfig{
			HourlyRate: 150.0,
		},
		Tasks: TasksConfig{
			Backend:        "auto",
			PromptTemplate: "Work on the following task: {title}\n\nDetails: {notes}\n\nAdditional instructions: {user_prompt}\n\nWhen done, summarize what you did.",
		},
		Environments: map[string]EnvironmentConfig{
			"local": {Type: "local"},
		},
	}
}

// DefaultPath returns the default config file path:
// ~/.aimux/config.yaml
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".aimux", "config.yaml")
}

// Load reads a YAML config file and merges it with the defaults.
// If the file does not exist, Default() is returned with no error.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path) // #nosec G304 -- path from user config
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}

	var fileCfg Config
	if err := yaml.Unmarshal(data, &fileCfg); err != nil {
		return cfg, err
	}

	// Merge: file values override defaults
	if fileCfg.RefreshInterval != "" {
		cfg.RefreshInterval = fileCfg.RefreshInterval
	}
	if fileCfg.Runtime != "" {
		cfg.Runtime = fileCfg.Runtime
	}
	if fileCfg.SessionManager != "" {
		cfg.SessionManager = fileCfg.SessionManager
	}
	if fileCfg.DefaultMode != "" {
		cfg.DefaultMode = fileCfg.DefaultMode
	}
	if fileCfg.Shell != "" {
		cfg.Shell = fileCfg.Shell
	}
	if fileCfg.Export.Endpoint != "" {
		cfg.Export = fileCfg.Export
	}
	if fileCfg.OTELReceiver.Enabled {
		cfg.OTELReceiver = fileCfg.OTELReceiver
	}
	if fileCfg.Providers != nil {
		for name, pc := range fileCfg.Providers {
			cfg.Providers[name] = pc
		}
	}
	if fileCfg.Sessions.TitleModel != "" {
		cfg.Sessions.TitleModel = fileCfg.Sessions.TitleModel
	}
	if fileCfg.Sessions.AutoTitle {
		cfg.Sessions.AutoTitle = fileCfg.Sessions.AutoTitle
	}
	if fileCfg.Sessions.APIKey != "" {
		cfg.Sessions.APIKey = fileCfg.Sessions.APIKey
	}
	if fileCfg.Sessions.NamingDailyLimit > 0 {
		cfg.Sessions.NamingDailyLimit = fileCfg.Sessions.NamingDailyLimit
	}
	// If the notifications section is present at all, take its values wholesale.
	// Since YAML bool false and "not present" are indistinguishable, a user who
	// sets e.g. notifications: { enabled: false } will also get on_waiting: false
	// etc. This is acceptable — if the section is present, the user is explicitly
	// configuring it.
	// The notifications section is decoded on top of the defaults, so it changes only what it names: a section
	// of all-false values (enabled: false alone) is not taken as absent, and one field set leaves the others at
	// their defaults.
	var sections map[string]yaml.Node
	if yaml.Unmarshal(data, &sections) == nil {
		if node, ok := sections["notifications"]; ok {
			n := cfg.Notifications
			if err := node.Decode(&n); err == nil {
				cfg.Notifications = n
			}
		}
	}
	if fileCfg.Kubernetes.Enabled {
		cfg.Kubernetes = fileCfg.Kubernetes
	}
	if fileCfg.Remote.Backend != "" {
		cfg.Remote = fileCfg.Remote
	}
	cfg.RemoteAccess = fileCfg.RemoteAccess // no defaults to keep; unset means nobody is admitted
	if u, err := url.Parse(cfg.RemoteAccess.Links.JiraBase); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		cfg.RemoteAccess.Links.JiraBase = "" // a link must open a web page; no base, no Jira links
	}
	if len(fileCfg.QuickLaunch.Directories) > 0 {
		cfg.QuickLaunch = fileCfg.QuickLaunch
	}
	if fileCfg.Tasks.Backend != "" || fileCfg.Tasks.DefaultList != "" || fileCfg.Tasks.PromptTemplate != "" {
		cfg.Tasks = fileCfg.Tasks
	}
	cfg.Jobs = fileCfg.Jobs // no defaults to keep; unset lists every launchd job
	if fileCfg.AutoArchiveAfter != "" {
		cfg.AutoArchiveAfter = fileCfg.AutoArchiveAfter
	}
	if len(fileCfg.Badges) > 0 {
		cfg.Badges = fileCfg.Badges
	}
	if len(fileCfg.Runtimes) > 0 {
		if cfg.Runtimes == nil {
			cfg.Runtimes = make(map[string]RuntimeConfig)
		}
		for name, rc := range fileCfg.Runtimes {
			cfg.Runtimes[name] = rc
		}
	}
	if fileCfg.Coordination.RedisURL != "" {
		cfg.Coordination = fileCfg.Coordination
	}

	// Backward compat: if Environments is still just the default and legacy Remote.Backend is set,
	// auto-create an environment entry.
	if len(fileCfg.Environments) > 0 {
		if cfg.Environments == nil {
			cfg.Environments = make(map[string]EnvironmentConfig)
		}
		for name, ec := range fileCfg.Environments {
			cfg.Environments[name] = ec
		}
	}
	if fileCfg.Remote.Backend == "openshell" && len(cfg.Environments) == 1 && cfg.Environments["local"].Type == "local" {
		cfg.Environments["openshell"] = EnvironmentConfig{
			Type:    "openshell",
			Gateway: fileCfg.Remote.Gateway,
			Image:   fileCfg.Remote.Image,
		}
	}
	if fileCfg.Remote.Backend == "k8s" && len(cfg.Environments) == 1 && cfg.Environments["local"].Type == "local" {
		cfg.Environments["k8s"] = EnvironmentConfig{
			Type:       "k8s",
			RedisURL:   fileCfg.Kubernetes.RedisURL,
			Namespace:  fileCfg.Kubernetes.Namespace,
			Kubeconfig: fileCfg.Kubernetes.Kubeconfig,
		}
	}

	// Load agents.yaml from the same directory as config.yaml
	if path != "" {
		agentsPath := filepath.Join(filepath.Dir(path), "agents.yaml")
		agents, _ := LoadAgents(agentsPath)
		cfg.AgentConfigs = agents
	}

	return cfg, nil
}

// ResolveShell returns the shell to use for spawning agents in tmux sessions.
// Priority: config shell > $SHELL env var > /bin/sh (POSIX fallback).
func (c Config) ResolveShell() string {
	if c.Shell != "" {
		return c.Shell
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/sh"
}

// ShellRCPrefix returns a shell command prefix that sources the user's RC file.
// This ensures shell functions and env vars are available when running commands
// via login shell (zsh -lc alone doesn't source .zshrc for non-interactive shells).
func ShellRCPrefix(shell string) string {
	base := filepath.Base(shell)
	switch {
	case strings.Contains(base, "zsh"):
		return "source ~/.zshrc 2>/dev/null; "
	case strings.Contains(base, "bash"):
		return "source ~/.bashrc 2>/dev/null; "
	case strings.Contains(base, "fish"):
		return "source ~/.config/fish/config.fish 2>/dev/null; "
	default:
		return ""
	}
}

// OTELReceiverPort returns the configured OTEL receiver port, defaulting to 4318.
func (c Config) OTELReceiverPort() int {
	if c.OTELReceiver.Port > 0 {
		return c.OTELReceiver.Port
	}
	return 4318
}

// OTELEndpoint returns the OTEL receiver endpoint URL, or "" if disabled.
func (c Config) OTELEndpoint() string {
	if !c.OTELReceiver.Enabled {
		return ""
	}
	return fmt.Sprintf("http://localhost:%d", c.OTELReceiverPort())
}

// ModeFlags returns the CLI flags for a given permission mode.
// Used by provider.SpawnCommand, controller.ResumeCommand, and CLI spawn.
func ModeFlags(mode string) []string {
	switch mode {
	case "bypass":
		return []string{"--dangerously-skip-permissions"}
	case "plan":
		return []string{"--permission-mode", "plan"}
	case "acceptEdits":
		return []string{"--permission-mode", "acceptEdits"}
	case "dontAsk":
		return []string{"--permission-mode", "dontAsk"}
	default:
		return nil
	}
}

// IsProviderEnabled returns true if the named provider is enabled in the config.
// Unknown providers (not in the map) are enabled by default.
func (c Config) IsProviderEnabled(name string) bool {
	pc, ok := c.Providers[name]
	if !ok {
		return true // unknown providers enabled by default
	}
	return pc.Enabled
}

// ArchiveThreshold returns the parsed auto-archive duration. Returns 0 if
// the field is empty, unparseable, or explicitly set to "0".
func (c Config) ArchiveThreshold() time.Duration {
	if c.AutoArchiveAfter == "" {
		return 0
	}
	d, err := time.ParseDuration(c.AutoArchiveAfter)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}
