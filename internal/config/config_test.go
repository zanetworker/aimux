package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefault(t *testing.T) {
	cfg := Default()

	if cfg.RefreshInterval != "2s" {
		t.Errorf("RefreshInterval = %q, want %q", cfg.RefreshInterval, "2s")
	}
	if cfg.Runtime != "local" {
		t.Errorf("Runtime = %q, want %q", cfg.Runtime, "local")
	}

	for _, name := range SupportedProviders {
		pc, ok := cfg.Providers[name]
		if !ok {
			t.Errorf("provider %q missing from defaults", name)
			continue
		}
		if !pc.Enabled {
			t.Errorf("provider %q should be enabled by default", name)
		}
	}
	if got, want := len(cfg.Providers), len(SupportedProviders); got != want {
		t.Errorf("default providers count = %d, want %d (SupportedProviders): %v", got, want, cfg.Providers)
	}
}

func TestDefaultPath(t *testing.T) {
	p := DefaultPath()
	if p == "" {
		t.Skip("cannot determine home directory")
	}
	if filepath.Base(p) != "config.yaml" {
		t.Errorf("DefaultPath() = %q, want filename config.yaml", p)
	}
}

func TestLoad_MissingFile(t *testing.T) {
	cfg, err := Load("/nonexistent/path/config.yaml")
	if err != nil {
		t.Fatalf("Load(missing file) error = %v, want nil", err)
	}
	// Should return defaults
	if cfg.RefreshInterval != "2s" {
		t.Errorf("RefreshInterval = %q, want default %q", cfg.RefreshInterval, "2s")
	}
}

func TestLoad_EmptyPath(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load('') error = %v, want nil", err)
	}
	if cfg.RefreshInterval != "2s" {
		t.Errorf("RefreshInterval = %q, want default %q", cfg.RefreshInterval, "2s")
	}
}

func TestLoad_OverridesDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `
refresh_interval: "5s"
runtime: "iterm"
providers:
  codex:
    enabled: false
  claude:
    enabled: true
    binary: /opt/bin/claude
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	if cfg.RefreshInterval != "5s" {
		t.Errorf("RefreshInterval = %q, want %q", cfg.RefreshInterval, "5s")
	}
	if cfg.Runtime != "iterm" {
		t.Errorf("Runtime = %q, want %q", cfg.Runtime, "iterm")
	}

	// Codex disabled
	if cfg.Providers["codex"].Enabled {
		t.Error("codex should be disabled")
	}

	// Claude enabled with custom binary
	claude := cfg.Providers["claude"]
	if !claude.Enabled {
		t.Error("claude should be enabled")
	}
	if claude.Binary != "/opt/bin/claude" {
		t.Errorf("claude.Binary = %q, want %q", claude.Binary, "/opt/bin/claude")
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	if err := os.WriteFile(cfgPath, []byte("{{invalid yaml"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(cfgPath)
	if err == nil {
		t.Error("Load(invalid yaml) should return error")
	}
}

func TestRemoteConfig(t *testing.T) {
	yamlContent := `
remote:
  backend: openshell
  gateway: "https://gateway.example.com"
  image: "quay.io/azaalouk/agent-worker:latest"
  warm_pool: 3
`
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmpFile, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Remote.Backend != "openshell" {
		t.Errorf("backend: got %q, want 'openshell'", cfg.Remote.Backend)
	}
	if cfg.Remote.Gateway != "https://gateway.example.com" {
		t.Errorf("gateway: got %q", cfg.Remote.Gateway)
	}
	if cfg.Remote.Image != "quay.io/azaalouk/agent-worker:latest" {
		t.Errorf("image: got %q", cfg.Remote.Image)
	}
	if cfg.Remote.WarmPool != 3 {
		t.Errorf("warm_pool: got %d, want 3", cfg.Remote.WarmPool)
	}
}

func TestRemoteConfig_NotSet(t *testing.T) {
	cfg := Default()
	if cfg.Remote.Backend != "" {
		t.Errorf("expected empty backend by default, got %q", cfg.Remote.Backend)
	}
}

func TestIsProviderEnabled(t *testing.T) {
	cfg := Default()

	// Known enabled providers
	if !cfg.IsProviderEnabled("claude") {
		t.Error("claude should be enabled")
	}

	// Disable codex
	cfg.Providers["codex"] = ProviderConfig{Enabled: false}
	if cfg.IsProviderEnabled("codex") {
		t.Error("codex should be disabled")
	}

	// Unknown provider defaults to enabled
	if !cfg.IsProviderEnabled("unknown-provider") {
		t.Error("unknown provider should default to enabled")
	}
}

func TestOTELEndpoint_Disabled(t *testing.T) {
	cfg := Default()
	if ep := cfg.OTELEndpoint(); ep != "" {
		t.Errorf("OTELEndpoint when disabled = %q, want empty", ep)
	}
}

func TestOTELEndpoint_Enabled(t *testing.T) {
	cfg := Default()
	cfg.OTELReceiver.Enabled = true
	cfg.OTELReceiver.Port = 4318

	ep := cfg.OTELEndpoint()
	if ep != "http://localhost:4318" {
		t.Errorf("OTELEndpoint = %q, want http://localhost:4318", ep)
	}
}

func TestOTELReceiverPort_Default(t *testing.T) {
	cfg := Default()
	if port := cfg.OTELReceiverPort(); port != 4318 {
		t.Errorf("OTELReceiverPort default = %d, want 4318", port)
	}
}

func TestOTELReceiverPort_Custom(t *testing.T) {
	cfg := Default()
	cfg.OTELReceiver.Port = 9999
	if port := cfg.OTELReceiverPort(); port != 9999 {
		t.Errorf("OTELReceiverPort custom = %d, want 9999", port)
	}
}

func TestNotificationsConfigDefaults(t *testing.T) {
	cfg := Default()
	if !cfg.Notifications.Enabled {
		t.Error("Notifications.Enabled should default to true")
	}
	if !cfg.Notifications.OnWaiting {
		t.Error("Notifications.OnWaiting should default to true")
	}
	if !cfg.Notifications.OnError {
		t.Error("Notifications.OnError should default to true")
	}
	if cfg.Notifications.OnIdle {
		t.Error("Notifications.OnIdle should default to false")
	}
	if cfg.Notifications.Sound {
		t.Error("Notifications.Sound should default to false")
	}
}

func TestDefaultNotificationConfig(t *testing.T) {
	cfg := Default()
	if !cfg.Notifications.Bell {
		t.Error("expected Bell default true")
	}
	if !cfg.Notifications.Desktop {
		t.Error("expected Desktop default true")
	}
	if !cfg.Notifications.OnDone {
		t.Error("expected OnDone default true")
	}
}

func TestNotificationsConfigFromFile(t *testing.T) {
	yamlContent := `
notifications:
  enabled: true
  on_waiting: true
  on_error: true
  on_idle: true
  sound: true
`
	tmp := t.TempDir()
	path := filepath.Join(tmp, "config.yaml")
	_ = os.WriteFile(path, []byte(yamlContent), 0600)

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Notifications.OnIdle {
		t.Error("Notifications.OnIdle should be true from file")
	}
	if !cfg.Notifications.Sound {
		t.Error("Notifications.Sound should be true from file")
	}
}

func TestLoad_PartialProviders(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `
providers:
  codex:
    enabled: false
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	// Codex disabled
	if cfg.IsProviderEnabled("codex") {
		t.Error("codex should be disabled")
	}

	// Claude should remain from defaults
	if !cfg.IsProviderEnabled("claude") {
		t.Error("claude should still be enabled from defaults")
	}
}

func TestLoadQuickLaunchDirectories(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `
quick_launch:
  directories:
    - /home/user/projects/foo
    - /home/user/projects/bar
    - /opt/workspace
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	want := []string{
		"/home/user/projects/foo",
		"/home/user/projects/bar",
		"/opt/workspace",
	}

	if len(cfg.QuickLaunch.Directories) != len(want) {
		t.Fatalf("QuickLaunch.Directories len = %d, want %d", len(cfg.QuickLaunch.Directories), len(want))
	}

	for i, dir := range cfg.QuickLaunch.Directories {
		if dir != want[i] {
			t.Errorf("QuickLaunch.Directories[%d] = %q, want %q", i, dir, want[i])
		}
	}
}

func TestLoadTasksConfig(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `
tasks:
  backend: mcp
  mcp_endpoint: http://localhost:3000
  default_list: my-task-list-123
  prompt_template: "Custom task: {title}. Notes: {notes}. User: {user_prompt}. Go!"
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	if cfg.Tasks.Backend != "mcp" {
		t.Errorf("Tasks.Backend = %q, want %q", cfg.Tasks.Backend, "mcp")
	}
	if cfg.Tasks.MCPEndpoint != "http://localhost:3000" {
		t.Errorf("Tasks.MCPEndpoint = %q, want %q", cfg.Tasks.MCPEndpoint, "http://localhost:3000")
	}
	if cfg.Tasks.DefaultList != "my-task-list-123" {
		t.Errorf("Tasks.DefaultList = %q, want %q", cfg.Tasks.DefaultList, "my-task-list-123")
	}
	wantTemplate := "Custom task: {title}. Notes: {notes}. User: {user_prompt}. Go!"
	if cfg.Tasks.PromptTemplate != wantTemplate {
		t.Errorf("Tasks.PromptTemplate = %q, want %q", cfg.Tasks.PromptTemplate, wantTemplate)
	}
}

func TestDefaultPromptTemplate(t *testing.T) {
	cfg := Default()

	if cfg.Tasks.Backend != "auto" {
		t.Errorf("Tasks.Backend default = %q, want %q", cfg.Tasks.Backend, "auto")
	}

	if cfg.Tasks.PromptTemplate == "" {
		t.Error("Tasks.PromptTemplate should have a non-empty default")
	}

	// Verify template contains expected placeholders
	wantTemplate := "Work on the following task: {title}\n\nDetails: {notes}\n\nAdditional instructions: {user_prompt}\n\nWhen done, summarize what you did."
	if cfg.Tasks.PromptTemplate != wantTemplate {
		t.Errorf("Tasks.PromptTemplate = %q, want %q", cfg.Tasks.PromptTemplate, wantTemplate)
	}
}

func TestArchiveThreshold(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  time.Duration
	}{
		{"one hour", "1h", 1 * time.Hour},
		{"thirty minutes", "30m", 30 * time.Minute},
		{"empty string", "", 0},
		{"invalid string", "invalid", 0},
		{"zero duration", "0", 0},
		{"negative duration", "-5m", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{AutoArchiveAfter: tt.input}
			got := cfg.ArchiveThreshold()
			if got != tt.want {
				t.Errorf("ArchiveThreshold(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestLoadBadgesConfig(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `
badges:
  - path: "package.json"
    json_path: "name"
    label: "pkg"
  - path: ".python-version"
    label: "py"
    color: "#3776AB"
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	if len(cfg.Badges) != 2 {
		t.Fatalf("expected 2 badges, got %d", len(cfg.Badges))
	}
	if cfg.Badges[0].Path != "package.json" {
		t.Errorf("Badges[0].Path = %q, want %q", cfg.Badges[0].Path, "package.json")
	}
	if cfg.Badges[0].JSONPath != "name" {
		t.Errorf("Badges[0].JSONPath = %q, want %q", cfg.Badges[0].JSONPath, "name")
	}
	if cfg.Badges[0].Label != "pkg" {
		t.Errorf("Badges[0].Label = %q, want %q", cfg.Badges[0].Label, "pkg")
	}
	if cfg.Badges[1].Color != "#3776AB" {
		t.Errorf("Badges[1].Color = %q, want %q", cfg.Badges[1].Color, "#3776AB")
	}
}

func TestLoadRuntimes(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `
runtimes:
  sandbox:
    type: openshell
    sandbox: true
  dev-container:
    type: container
    engine: podman
    image: quay.io/aimux/agent:latest
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	if len(cfg.Runtimes) != 2 {
		t.Fatalf("Runtimes len = %d, want 2", len(cfg.Runtimes))
	}

	sandbox, ok := cfg.Runtimes["sandbox"]
	if !ok {
		t.Fatal("missing 'sandbox' runtime")
	}
	if sandbox.Type != "openshell" {
		t.Errorf("sandbox.Type = %q, want %q", sandbox.Type, "openshell")
	}
	if !sandbox.Sandbox {
		t.Error("sandbox.Sandbox should be true")
	}

	dev, ok := cfg.Runtimes["dev-container"]
	if !ok {
		t.Fatal("missing 'dev-container' runtime")
	}
	if dev.Type != "container" {
		t.Errorf("dev-container.Type = %q, want %q", dev.Type, "container")
	}
	if dev.Engine != "podman" {
		t.Errorf("dev-container.Engine = %q, want %q", dev.Engine, "podman")
	}
	if dev.Image != "quay.io/aimux/agent:latest" {
		t.Errorf("dev-container.Image = %q, want %q", dev.Image, "quay.io/aimux/agent:latest")
	}
}

func TestLoadRuntimes_Empty(t *testing.T) {
	cfg := Default()
	if cfg.Runtimes != nil {
		t.Errorf("Default().Runtimes = %v, want nil", cfg.Runtimes)
	}
}

func TestArchiveThreshold_FromFile(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")

	yaml := `auto_archive_after: "2h"`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}

	want := 2 * time.Hour
	if got := cfg.ArchiveThreshold(); got != want {
		t.Errorf("ArchiveThreshold from file = %v, want %v", got, want)
	}
}

func TestSessionManagerDefault(t *testing.T) {
	cfg := Default()
	if cfg.SessionManager != "tmux" {
		t.Errorf("SessionManager = %q, want tmux", cfg.SessionManager)
	}
}

func TestK8sConfigMCPFields(t *testing.T) {
	yamlContent := `
kubernetes:
  enabled: true
  redis_url: "redis://:pass@host:6379"
  team_id: "my-team"
  namespace: "agents"
  max_agents: 10
  max_cost_usd: 50
  mcp:
    auto_register: true
`
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	_ = os.WriteFile(tmpFile, []byte(yamlContent), 0o600)

	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Kubernetes.MaxAgents != 10 {
		t.Errorf("expected max_agents 10, got %d", cfg.Kubernetes.MaxAgents)
	}
	if cfg.Kubernetes.MaxCostUSD != 50 {
		t.Errorf("expected max_cost_usd 50, got %f", cfg.Kubernetes.MaxCostUSD)
	}
	if !cfg.Kubernetes.MCP.AutoRegister {
		t.Error("expected mcp.auto_register to be true")
	}
}

func TestSessionManagerFromFile(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "config.yaml")
	_ = os.WriteFile(path, []byte("session_manager: zellij\n"), 0o600)

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionManager != "zellij" {
		t.Errorf("SessionManager = %q, want zellij", cfg.SessionManager)
	}
}

// default_mode in the file is the mode a launch starts in when none is asked for. It was read and then dropped:
// the merge over the defaults left it out.
func TestDefaultModeFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	_ = os.WriteFile(path, []byte("default_mode: bypass\n"), 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultMode != "bypass" {
		t.Errorf("DefaultMode = %q, want bypass", cfg.DefaultMode)
	}
	// Not in the file: none, so each harness starts in its own default.
	_ = os.WriteFile(path, []byte("shell: /bin/zsh\n"), 0o600)
	if cfg, err := Load(path); err != nil || cfg.DefaultMode != "" {
		t.Errorf("with no default_mode: %q %v", cfg.DefaultMode, err)
	}
}

func TestModeFlags(t *testing.T) {
	tests := []struct {
		mode string
		want []string
	}{
		{"bypass", []string{"--dangerously-skip-permissions"}},
		{"plan", []string{"--permission-mode", "plan"}},
		{"acceptEdits", []string{"--permission-mode", "acceptEdits"}},
		{"dontAsk", []string{"--permission-mode", "dontAsk"}},
		{"default", nil},
		{"", nil},
	}
	for _, tt := range tests {
		got := ModeFlags(tt.mode)
		if len(got) != len(tt.want) {
			t.Errorf("ModeFlags(%q) = %v, want %v", tt.mode, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("ModeFlags(%q)[%d] = %q, want %q", tt.mode, i, got[i], tt.want[i])
			}
		}
	}
}

func TestRemoteAccessConfig(t *testing.T) {
	yamlContent := `
remote_access:
  port: 7400
  allowed_logins:
    - me@example.com
  adapter: "claude-agent-acp"
  max_runs: 3
  approval_timeout: 5m
`
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmpFile, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	ra := cfg.RemoteAccess
	if ra.Port != 7400 || len(ra.AllowedLogins) != 1 || ra.AllowedLogins[0] != "me@example.com" ||
		ra.Adapter != "claude-agent-acp" || ra.MaxRuns != 3 || ra.ApprovalTimeout != "5m" {
		t.Fatalf("remote_access = %+v", ra)
	}
}

func TestRemoteAccessConfig_DefaultsAllowNobody(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.RemoteAccess.AllowedLogins) != 0 {
		t.Fatalf("default allowlist %v, want empty (nobody admitted until configured)", cfg.RemoteAccess.AllowedLogins)
	}
}

func TestRemoteAccessConfig_Push(t *testing.T) {
	yamlContent := `
remote_access:
  push:
    ntfy:
      server: https://ntfy.example.com
      topic: aimux-k3x9
      token_env: AIMUX_NTFY_TOKEN
      click_url: https://mac.ts.net:8443/app/
    apns:
      key_file: ~/.aimux/AuthKey_ABC.p8
      key_id: ABC
      team_id: TEAM
      topic: me.example.aimux
`
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmpFile, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	n, a := cfg.RemoteAccess.Push.Ntfy, cfg.RemoteAccess.Push.APNs
	if n.Server != "https://ntfy.example.com" || n.Topic != "aimux-k3x9" || n.TokenEnv != "AIMUX_NTFY_TOKEN" || n.ClickURL != "https://mac.ts.net:8443/app/" {
		t.Fatalf("ntfy = %+v", n)
	}
	if a.KeyFile != "~/.aimux/AuthKey_ABC.p8" || a.KeyID != "ABC" || a.TeamID != "TEAM" || a.Topic != "me.example.aimux" {
		t.Fatalf("apns = %+v", a)
	}
}

func TestRemoteAccessConfig_TerminalInput(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	yamlContent := "remote_access:\n  terminal_input:\n    enabled: true\n    allow_while_in_use: true\n"
	if err := os.WriteFile(tmpFile, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(tmpFile)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if ti := cfg.RemoteAccess.TerminalInput; !ti.Enabled || !ti.AllowWhileInUse {
		t.Fatalf("terminal_input = %+v, want both true", ti)
	}

	def, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if ti := def.RemoteAccess.TerminalInput; ti.Enabled || ti.AllowWhileInUse {
		t.Fatalf("default terminal_input = %+v, want disabled", ti)
	}
}

func TestTerminalInputAllowSlashCommands(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmpFile, []byte("remote_access:\n  terminal_input:\n    enabled: true\n    allow_slash_commands: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(tmpFile)
	if err != nil || !cfg.RemoteAccess.TerminalInput.AllowSlashCommands {
		t.Fatalf("allow_slash_commands not read: %+v %v", cfg.RemoteAccess.TerminalInput, err)
	}
	def, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil || def.RemoteAccess.TerminalInput.AllowSlashCommands {
		t.Fatalf("allow_slash_commands must default to false: %+v %v", def.RemoteAccess.TerminalInput, err)
	}
}

func TestRemoteAccessConfig_Links(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	yml := "remote_access:\n  links:\n    jira_base: https://jira.example.com\n    jira_projects: [WID, OPS]\n"
	if err := os.WriteFile(path, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	l := cfg.RemoteAccess.Links
	if l.JiraBase != "https://jira.example.com" || len(l.JiraProjects) != 2 || l.JiraProjects[1] != "OPS" {
		t.Fatalf("links = %+v", l)
	}
}

func TestRemoteAccessConfig_JiraBaseMustBeHTTP(t *testing.T) {
	for base, keep := range map[string]bool{"https://jira.example.com": true, "http://jira.local": true,
		"javascript:alert(1)": false, "ftp://x.example.com": false, "jira.example.com": false, "": false} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		yml := "remote_access:\n  links:\n    jira_base: \"" + base + "\"\n    jira_projects: [WID]\n"
		if err := os.WriteFile(path, []byte(yml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.RemoteAccess.Links.JiraBase; (got != "") != keep {
			t.Errorf("jira_base %q kept as %q, keep=%v", base, got, keep)
		}
	}
}

func TestRemoteAccessConfig_DeviceLogin(t *testing.T) {
	for _, tt := range []struct {
		yaml string
		want bool
	}{
		{"remote_access:\n  port: 7400\n", true}, // unset: on by default
		{"remote_access:\n  device_login: false\n", false},
		{"remote_access:\n  device_login: true\n", true},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tt.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.RemoteAccess.DeviceLoginOn(); got != tt.want {
			t.Errorf("%q: DeviceLoginOn() = %v, want %v", tt.yaml, got, tt.want)
		}
	}
	if !(RemoteAccessConfig{}).DeviceLoginOn() {
		t.Error("the zero RemoteAccessConfig must have device login on")
	}
}

func TestRemoteAccessConfig_StepUpLegacy(t *testing.T) {
	for yaml, want := range map[string]bool{
		"remote_access:\n  port: 7400\n":            false, // unset: requests without a profile are as before
		"remote_access:\n  step_up_legacy: true\n":  true,
		"remote_access:\n  step_up_legacy: false\n": false,
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RemoteAccess.StepUpLegacy != want {
			t.Errorf("%q: StepUpLegacy = %v, want %v", yaml, cfg.RemoteAccess.StepUpLegacy, want)
		}
	}
}

func TestRemoteAccessConfig_DeviceLoginNotABool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("remote_access:\n  device_login: sometimes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("device_login: sometimes loaded without an error")
	}
}

func TestNamingDailyLimit_DefaultAndOverride(t *testing.T) {
	if got := Default().Sessions.NamingDailyLimit; got != 20 {
		t.Errorf("default NamingDailyLimit = %d, want 20", got)
	}
	dir := t.TempDir()
	for _, tc := range []struct {
		yaml string
		want int
	}{
		{"sessions:\n  naming_daily_limit: 5\n", 5},
		{"sessions:\n  title_model: sonnet\n", 20},
		{"sessions:\n  naming_daily_limit: 0\n", 20}, // zero cannot be told from unset; auto_title switches naming off
	} {
		p := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Sessions.NamingDailyLimit != tc.want {
			t.Errorf("%q: NamingDailyLimit = %d, want %d", tc.yaml, cfg.Sessions.NamingDailyLimit, tc.want)
		}
	}
}

// The notifications section changes only what it names: enabled: false alone turns them off, and one field
// set leaves the others at their defaults.
func TestLoad_NotificationsOnTopOfDefaults(t *testing.T) {
	load := func(yamlText string) NotificationsConfig {
		t.Helper()
		p := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(p, []byte(yamlText), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		return c.Notifications
	}
	def := Default().Notifications
	if n := load("notifications:\n  enabled: false\n"); n.Enabled || n.OnWaiting != def.OnWaiting || n.Bell != def.Bell {
		t.Errorf("enabled: false alone = %+v", n)
	}
	if n := load("notifications:\n  sound: true\n"); !n.Sound || !n.Enabled || n.OnWaiting != def.OnWaiting || n.Desktop != def.Desktop {
		t.Errorf("sound: true alone = %+v; want sound on and the rest at their defaults", n)
	}
	if n := load("shell: /bin/zsh\n"); n != def {
		t.Errorf("no section = %+v, want the defaults", n)
	}
}
