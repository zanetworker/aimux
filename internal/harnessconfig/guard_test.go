package harnessconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// guardSettings runs GuardArgs and returns the permission mode and the decoded --settings document.
func guardSettings(t *testing.T, g Guard) (mode string, settings map[string]any) {
	t.Helper()
	h, ok := HostFor("claude-code")
	if !ok {
		t.Fatal("claude-code host missing")
	}
	gd, ok := h.(Guarded)
	if !ok {
		t.Fatal("claude-code does not implement Guarded")
	}
	args, err := gd.GuardArgs(g)
	if err != nil {
		t.Fatalf("GuardArgs: %v", err)
	}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--permission-mode":
			mode = args[i+1]
		case "--settings":
			if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
				t.Fatalf("--settings is not JSON: %v", err)
			}
		}
	}
	if settings == nil {
		t.Fatalf("no --settings in %v", args)
	}
	return mode, settings
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func guard() Guard {
	return Guard{Worktree: "/Users/x/aimux-worktrees/aimux/task-347", Hosts: []string{"proxy.golang.org", "sum.golang.org"},
		DenyFiles: []string{"~/.ssh", "~/.aws"}, DenyEnv: []string{"GITHUB_TOKEN", "GH_TOKEN"}}
}

func TestGuardArgs_NothingOutsideThePreApprovedRules(t *testing.T) {
	mode, _ := guardSettings(t, guard())
	if mode != "dontAsk" {
		t.Fatalf("permission mode = %q; want dontAsk, so anything not allowed is refused without a prompt", mode)
	}
}

func TestGuardArgs_StartsCleanWithoutTheOwnersHooksOrServers(t *testing.T) {
	h, _ := HostFor("claude-code")
	args, err := h.(Guarded).GuardArgs(guard())
	if err != nil {
		t.Fatalf("GuardArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	for _, want := range h.(CleanStarter).CleanArgs() {
		if !slices.Contains(args, want) {
			t.Fatalf("args %q miss the clean start %q: the owner's hooks would run in every agent turn", joined, want)
		}
	}
}

func TestGuardArgs_EditsOnlyInsideTheWorktree(t *testing.T) {
	_, s := guardSettings(t, guard())
	perms := s["permissions"].(map[string]any)
	allow := strs(perms["allow"])
	// An absolute path needs a leading // in a permission rule; a single / is relative to the cwd.
	for _, want := range []string{"Edit(//Users/x/aimux-worktrees/aimux/task-347/**)", "Read(//Users/x/aimux-worktrees/aimux/task-347/**)"} {
		if !slices.Contains(allow, want) {
			t.Fatalf("allow = %v; want %q", allow, want)
		}
	}
	for _, r := range allow {
		if strings.HasPrefix(r, "Edit(") && !strings.Contains(r, "task-347") {
			t.Fatalf("allow has an edit rule outside the worktree: %q", r)
		}
	}
}

func TestGuardArgs_CannotPublishOrReadCredentials(t *testing.T) {
	_, s := guardSettings(t, guard())
	deny := strs(s["permissions"].(map[string]any)["deny"])
	for _, want := range []string{"Bash(git push *)", "Bash(git push)", "Bash(gh *)", "Bash(gh)", "Read(~/.ssh/**)", "Read(~/.aws/**)", "Edit(~/.ssh/**)"} {
		if !slices.Contains(deny, want) {
			t.Fatalf("deny = %v; want %q", deny, want)
		}
	}
}

func TestGuardArgs_ShellCommandsStayInTheSandbox(t *testing.T) {
	_, s := guardSettings(t, guard())
	sb := s["sandbox"].(map[string]any)
	for key, want := range map[string]bool{"enabled": true, "allowUnsandboxedCommands": false, "failIfUnavailable": true, "autoAllowBashIfSandboxed": true} {
		if got, _ := sb[key].(bool); got != want {
			t.Fatalf("sandbox.%s = %v, want %v", key, sb[key], want)
		}
	}
	net := sb["network"].(map[string]any)
	if strict, _ := net["strictAllowlist"].(bool); !strict {
		t.Fatalf("sandbox.network.strictAllowlist = %v, want true", net["strictAllowlist"])
	}
	if got := strs(net["allowedDomains"]); !slices.Equal(got, []string{"proxy.golang.org", "sum.golang.org"}) {
		t.Fatalf("allowedDomains = %v", got)
	}
	creds := sb["credentials"].(map[string]any)
	if files := creds["files"].([]any); len(files) != 2 || files[0].(map[string]any)["mode"] != "deny" {
		t.Fatalf("credentials.files = %v; want both denied", files)
	}
	if env := creds["envVars"].([]any); len(env) != 2 || env[1].(map[string]any)["name"] != "GH_TOKEN" {
		t.Fatalf("credentials.envVars = %v", env)
	}
}

func TestGuardArgs_RefusesAWorktreeItCannotPin(t *testing.T) {
	h, _ := HostFor("claude-code")
	gd := h.(Guarded)
	for _, wt := range []string{"", "relative/task-347", "/", "/Users/x/../task"} {
		g := guard()
		g.Worktree = wt
		if _, err := gd.GuardArgs(g); err == nil {
			t.Errorf("worktree %q: want an error", wt)
		}
	}
}

func TestGuarded_CodexDoesNotClaimIt(t *testing.T) {
	h, ok := HostFor("codex")
	if !ok {
		t.Fatal("codex host missing")
	}
	if _, ok := h.(Guarded); ok {
		t.Fatal("codex claims Guarded; an unguarded harness must not run unattended tasks")
	}
}

func TestGuardArgs_DeniesAbsoluteCredentialPathsAndTheFileItself(t *testing.T) {
	g := guard()
	g.DenyFiles = []string{"/Users/x/aimux-worktrees/aimux/task-347/.env", "~/.aws/"}
	_, s := guardSettings(t, g)
	deny := strs(s["permissions"].(map[string]any)["deny"])
	// An absolute path needs // in a rule (one / is relative to the session's folder), and a rule ending /** covers
	// only what is inside a folder, so the path itself is denied too.
	for _, want := range []string{
		"Read(//Users/x/aimux-worktrees/aimux/task-347/.env)", "Read(//Users/x/aimux-worktrees/aimux/task-347/.env/**)",
		"Edit(//Users/x/aimux-worktrees/aimux/task-347/.env)", "Edit(//Users/x/aimux-worktrees/aimux/task-347/.env/**)",
		"Read(~/.aws)", "Read(~/.aws/**)", "Edit(~/.aws)", "Edit(~/.aws/**)",
	} {
		if !slices.Contains(deny, want) {
			t.Errorf("deny = %v; want %q", deny, want)
		}
	}
	for _, rule := range deny {
		if strings.HasPrefix(rule, "Read(/U") || strings.HasPrefix(rule, "Edit(/U") {
			t.Errorf("rule %q has a single leading slash, which Claude Code reads as relative", rule)
		}
	}
}

func TestGuardArgs_ShellCommandsCannotReadOutsideTheWorktree(t *testing.T) {
	_, s := guardSettings(t, guard())
	perms := s["permissions"].(map[string]any)
	if block, _ := perms["blockReadsOutsideWorkingDirectories"].(bool); !block {
		t.Fatalf("permissions.blockReadsOutsideWorkingDirectories = %v, want true: without it a sandboxed command reads the owner's home folder", perms["blockReadsOutsideWorkingDirectories"])
	}
}

func TestGuardArgs_RefusesPathsWithPatternCharacters(t *testing.T) {
	h, _ := HostFor("claude-code")
	for _, wt := range []string{"/Users/x/tasks[1]/task-1", "/Users/x/t*/task-1", "/Users/x/t?/task-1"} {
		g := guard()
		g.Worktree = wt
		if _, err := h.(Guarded).GuardArgs(g); err == nil {
			t.Errorf("worktree %q accepted; Claude Code does not enforce its shell-read block there", wt)
		}
	}
	g := guard()
	g.DenyFiles = []string{"/Users/x/secrets[prod].env"}
	if _, err := h.(Guarded).GuardArgs(g); err == nil {
		t.Error("a credential path with [ ] accepted; its rule would be a pattern that misses the file")
	}
}

func TestGuardArgs_NoCredentialsListedStillSendsArrays(t *testing.T) {
	g := guard()
	g.DenyFiles, g.DenyEnv = nil, nil
	_, s := guardSettings(t, g)
	creds := s["sandbox"].(map[string]any)["credentials"].(map[string]any)
	for _, key := range []string{"files", "envVars"} {
		if _, ok := creds[key].([]any); !ok {
			t.Errorf("credentials.%s = %v; want [] (Claude Code rejects null and drops the whole settings document)", key, creds[key])
		}
	}
}

func TestHeadless_ClaudeRunsOnePromptAndExits(t *testing.T) {
	h, _ := HostFor("claude-code")
	hl, ok := h.(Headless)
	if !ok {
		t.Fatal("claude-code does not implement Headless")
	}
	if got := hl.HeadlessArgs(""); !slices.Equal(got, []string{"-p"}) {
		t.Fatalf("HeadlessArgs() = %v", got)
	}
	if got := hl.HeadlessArgs("vertex:claude-opus-5-5"); !slices.Equal(got, []string{"-p", "--model", "vertex:claude-opus-5-5"}) {
		t.Fatalf("HeadlessArgs(model) = %v", got)
	}
}

func TestHeadless_CodexDoesNotClaimIt(t *testing.T) {
	h, ok := HostFor("codex")
	if !ok {
		t.Skip("no codex host")
	}
	if _, ok := h.(Headless); ok {
		t.Fatal("codex claims Headless; it is not Guarded, so it must not run tasks")
	}
}

func TestHeadless_ClaudeNamesTheVariablesItNeeds(t *testing.T) {
	h, _ := HostFor("claude-code")
	got := h.(Headless).HeadlessEnv()
	if slices.Contains(got, "ANTHROPIC_*_API_KEY") || slices.Contains(got, "ANTHROPIC_ADMIN_API_KEY") {
		t.Error("an administration key would reach the session; provider keys are listed one by one")
	}
	for _, routing := range []string{"CLAUDE_CODE_USE_*", "ANTHROPIC_*_BASE_URL", "ANTHROPIC_FOUNDRY_API_KEY", "ANTHROPIC_AWS_API_KEY"} {
		if !slices.Contains(got, routing) {
			t.Errorf("HeadlessEnv drops %s: a session routed through it would go to another provider", routing)
		}
	}
	if !slices.Contains(got, "ANTHROPIC_BASE_URL") || !slices.Contains(got, "CLAUDE_CODE_OAUTH_TOKEN") || slices.ContainsFunc(got, func(n string) bool { return strings.HasSuffix(n, "_") }) {
		t.Fatalf("HeadlessEnv = %v", got)
	}
}

func TestGuardArgs_SettingsFileKeepsTheArgumentsShort(t *testing.T) {
	h, _ := HostFor("claude-code")
	g := guard()
	g.SettingsFile = filepath.Join(t.TempDir(), "guard.json")
	args, err := h.(Guarded).GuardArgs(g)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(args, "--settings")
	if i < 0 || args[i+1] != g.SettingsFile {
		t.Fatalf("args = %v; want --settings %s", args, g.SettingsFile)
	}
	info, err := os.Stat(g.SettingsFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file: %v, mode %v; want 0600", err, info)
	}
	raw, _ := os.ReadFile(g.SettingsFile)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc["sandbox"] == nil {
		t.Fatalf("settings file = %s (%v)", raw, err)
	}
}

func TestGuardArgs_AnExistingSettingsFileIsMadeOwnerOnly(t *testing.T) {
	h, _ := HostFor("claude-code")
	g := guard()
	g.SettingsFile = filepath.Join(t.TempDir(), "guard.json")
	if err := os.WriteFile(g.SettingsFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(g.SettingsFile, 0o666); err != nil { // #nosec G302 -- the loose mode under test
		t.Fatal(err)
	}
	if _, err := h.(Guarded).GuardArgs(g); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(g.SettingsFile); info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file mode = %v, want 0600", info.Mode().Perm())
	}
}
