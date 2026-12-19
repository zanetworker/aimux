package harnessconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Guard is what an unattended task session may touch: one worktree to read and change, a few network hosts,
// and nothing that publishes or holds credentials.
type Guard struct {
	Worktree  string   // absolute path of the task's worktree; the session starts in it
	Hosts     []string // network hosts shell commands may reach (the model, package registries)
	DenyFiles []string // credential files and folders neither tools nor commands may read (~ allowed)
	DenyEnv   []string // environment variables commands may not see
	// SettingsFile, when set, receives the settings (owner-only) and the arguments name it, so a long list of
	// denied paths cannot outgrow the command line.
	SettingsFile string
}

// Guarded is a Host that can start an unattended task session limited by a Guard. A harness that is not
// Guarded is never started for unattended work: running it unguarded would give an agent the owner's powers.
type Guarded interface {
	// GuardArgs returns the arguments that start the harness under g. They limit the session; they are not a
	// security boundary (a sandbox is), which is why unattended work also needs trusted input.
	GuardArgs(g Guard) ([]string, error)
}

// Headless is a Host that can run one prompt, read from its standard input, without a terminal and exit when
// the turn is done: how a runner starts a task's session. The prompt goes on stdin, not the command line, where
// any process on the machine could read it.
type Headless interface {
	// HeadlessArgs runs one turn; model, when not empty, is the model the session uses.
	HeadlessArgs(model string) []string
	// HeadlessEnv names the environment variables the harness itself needs (its login, its model, its provider and
	// endpoint), exactly or as a pattern with *. A runner passes these and a few basics, nothing else.
	HeadlessEnv() []string
}

// HeadlessArgs runs the prompt on stdin in print mode: one turn, no terminal, then exit, on model when named.
func (claudeCode) HeadlessArgs(model string) []string {
	if model == "" {
		return []string{"-p"}
	}
	return []string{"-p", "--model", model}
}

// HeadlessEnv is Claude Code's own configuration, by exact name: its login (key, proxy key and URL, OAuth
// token), its model choices and its cloud provider switches. Other ANTHROPIC_ or CLAUDE_ variables are not passed.
func (claudeCode) HeadlessEnv() []string {
	return []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS",
		"ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_VERTEX_PROJECT_ID", "CLOUD_ML_REGION", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_FOUNDRY",
		"ANTHROPIC_VERTEX_BASE_URL", "ANTHROPIC_BEDROCK_BASE_URL", "ANTHROPIC_FOUNDRY_BASE_URL", "ANTHROPIC_FOUNDRY_RESOURCE",
		"ANTHROPIC_FOUNDRY_API_KEY", "CLAUDE_CODE_SKIP_VERTEX_AUTH", "CLAUDE_CODE_SKIP_BEDROCK_AUTH", "CLAUDE_CODE_SUBAGENT_MODEL",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS", "CLAUDE_CODE_MAX_OUTPUT_TOKENS",
		// Every provider switch and endpoint, by pattern, so a provider added later is not dropped and
		// the session never falls back to another provider than the one the owner chose.
		"CLAUDE_CODE_USE_*", "ANTHROPIC_*_BASE_URL",
		// Provider keys one by one: a pattern would also pass ANTHROPIC_ADMIN_API_KEY, which no session needs.
		"ANTHROPIC_AWS_API_KEY"}
}

// patternChars are read as wildcards in a permission rule path.
const patternChars = "*?["

func (g Guard) check() error {
	wt := g.Worktree
	switch {
	case wt == "":
		return fmt.Errorf("guard: no worktree")
	case !filepath.IsAbs(wt):
		return fmt.Errorf("guard: worktree %q is not an absolute path", wt)
	case filepath.Clean(wt) != wt || wt == "/":
		return fmt.Errorf("guard: worktree %q must be a clean path below /", wt)
	case strings.ContainsAny(wt, patternChars):
		// Claude Code does not enforce its shell-read block when the start folder holds one of these.
		return fmt.Errorf("guard: worktree %q holds one of %s", wt, patternChars)
	}
	for _, f := range g.DenyFiles {
		if strings.ContainsAny(f, patternChars) {
			// A rule would read them as a pattern and miss the file itself.
			return fmt.Errorf("guard: credential path %q holds one of %s", f, patternChars)
		}
	}
	return nil
}

// GuardArgs starts Claude Code clean (CleanArgs) in dontAsk mode with settings that allow reading and editing only the worktree,
// keep every shell command in Claude Code's Bash sandbox with no unsandboxed retry, limit the network to g.Hosts,
// hide g.DenyFiles and g.DenyEnv, and deny publishing (git push, gh). Claude Code's Read, Edit and Write tools run
// outside the Bash sandbox, so the permission rules cover them; an absolute path in a rule needs a leading //.
func (claudeCode) GuardArgs(g Guard) ([]string, error) {
	if err := g.check(); err != nil {
		return nil, err
	}
	wt := "/" + g.Worktree // "//abs/path": absolute in a permission rule
	deny := []string{"Bash(git push *)", "Bash(git push)", "Bash(gh *)", "Bash(gh)"}
	files := []map[string]string{} // never null: Claude Code rejects it and drops the whole document
	for _, f := range g.DenyFiles {
		f = strings.TrimSuffix(f, "/")
		rule := f
		if filepath.IsAbs(f) {
			rule = "/" + f // one leading / would be relative to the session's folder
		}
		// The path itself (a file) and what is inside it (a folder): a rule ending /** covers only the second.
		deny = append(deny, "Read("+rule+")", "Read("+rule+"/**)", "Edit("+rule+")", "Edit("+rule+"/**)")
		files = append(files, map[string]string{"path": f, "mode": "deny"})
	}
	env := []map[string]string{}
	for _, name := range g.DenyEnv {
		env = append(env, map[string]string{"name": name, "mode": "deny"})
	}
	settings := map[string]any{
		"permissions": map[string]any{
			"allow": []string{"Read(" + wt + "/**)", "Edit(" + wt + "/**)", "Bash"},
			"deny":  deny,
			// Sandboxed commands may otherwise read most of the owner's files; this keeps them to the worktree.
			"blockReadsOutsideWorkingDirectories": true,
		},
		"sandbox": map[string]any{
			"enabled":                  true,
			"autoAllowBashIfSandboxed": true,
			"allowUnsandboxedCommands": false,
			"failIfUnavailable":        true,
			"network":                  map[string]any{"allowedDomains": nonNil(g.Hosts), "strictAllowlist": true},
			"credentials":              map[string]any{"files": files, "envVars": env},
		},
	}
	doc, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	setting := string(doc)
	if g.SettingsFile != "" {
		if err := os.WriteFile(g.SettingsFile, doc, 0o600); err != nil {
			return nil, fmt.Errorf("guard: settings file: %w", err)
		}
		// WriteFile sets the mode only when it creates the file: an existing one is made owner-only too.
		if err := os.Chmod(g.SettingsFile, 0o600); err != nil {
			return nil, fmt.Errorf("guard: settings file: %w", err)
		}
		setting = g.SettingsFile
	}
	// A clean start too: none of the owner's settings, hooks or MCP servers, which would otherwise run in every
	// agent turn (his Stop hooks, his push gates) and widen what the session can reach.
	return append(claudeCode{}.CleanArgs(), "--permission-mode", "dontAsk", "--settings", setting), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
