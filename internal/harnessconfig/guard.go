package harnessconfig

import (
	"encoding/json"
	"fmt"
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
}

// Guarded is a Host that can start an unattended task session limited by a Guard. A harness that is not
// Guarded is never started for unattended work: running it unguarded would give an agent the owner's powers.
type Guarded interface {
	// GuardArgs returns the arguments that start the harness under g. They limit the session; they are not a
	// security boundary (a sandbox is), which is why unattended work also needs trusted input.
	GuardArgs(g Guard) ([]string, error)
}

func (g Guard) check() error {
	wt := g.Worktree
	switch {
	case wt == "":
		return fmt.Errorf("guard: no worktree")
	case !filepath.IsAbs(wt):
		return fmt.Errorf("guard: worktree %q is not an absolute path", wt)
	case filepath.Clean(wt) != wt || wt == "/":
		return fmt.Errorf("guard: worktree %q must be a clean path below /", wt)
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
	var files []map[string]string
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
	var env []map[string]string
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
	// A clean start too: none of the owner's settings, hooks or MCP servers, which would otherwise run in every
	// agent turn (his Stop hooks, his push gates) and widen what the session can reach.
	return append(claudeCode{}.CleanArgs(), "--permission-mode", "dontAsk", "--settings", string(doc)), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
