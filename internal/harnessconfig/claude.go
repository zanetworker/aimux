package harnessconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// MCPConfigPlaceholder stands in for the MCP config file path in Argv; the
// in-sandbox wrapper swaps it for a 0600 temp file holding the config.
const MCPConfigPlaceholder = "wingman-mcp-config-file"

// nameRE is the only shape allowed for server and tool names: anything else
// (`*`, `,`, spaces, empty) could widen --allowedTools.
var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type claudeCode struct{}

func (claudeCode) Name() string     { return "claude-code" }
func (claudeCode) Provider() string { return "claude" }

// CleanArgs: no user, project or local settings (so no skills or hooks of the owner's), and only the MCP servers
// of --mcp-config, of which there is none. Settings sources and MCP discovery are separate in Claude Code, so
// one flag without the other still loads a project's .mcp.json.
func (claudeCode) CleanArgs() []string {
	return []string{"--setting-sources", "", "--strict-mcp-config"}
}

func (claudeCode) SessionArgs(id string) []string { return []string{"--session-id", id} }

func (claudeCode) Config(c Capabilities, l Launch) (Spec, error) {
	switch l.Mode {
	case ModeHeadless:
		return claudePrint(c, l)
	case ModeInteractive:
		return claudeACP(c)
	}
	return Spec{}, fmt.Errorf("unknown mode %q", l.Mode)
}

// uuidRE is the shape Claude Code requires for --session-id.
var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Files needs no flag: the OpenShell policy enforces the paths.
func claudePrint(c Capabilities, l Launch) (Spec, error) {
	if l.SessionID != "" && (l.ResumeID != "" || !uuidRE.MatchString(l.SessionID)) {
		return Spec{}, fmt.Errorf("session id %q: must be a UUID and not combined with a resume", l.SessionID)
	}
	servers := grantedServers(c.Grant)
	allowed, err := allowedTools(c.Grant, servers)
	if err != nil {
		return Spec{}, err
	}
	tools := ""
	if c.Web {
		// claude -p denies a tool in --tools unless --allowedTools names it too.
		tools = "WebSearch,WebFetch"
		allowed = joinSorted("WebFetch", "WebSearch", allowed)
	}
	a := []string{"claude", "-p"}
	if l.StreamJSONInput {
		a = append(a, "--input-format", "stream-json")
	}
	a = append(a, "--output-format", "stream-json", "--verbose",
		"--tools", tools, "--strict-mcp-config", "--mcp-config", MCPConfigPlaceholder)
	if allowed != "" {
		a = append(a, "--allowedTools", allowed)
	}
	if !c.InheritUser {
		a = append(a, "--setting-sources", "")
	}
	if c.Model != "" {
		a = append(a, "--model", c.Model)
	}
	if l.ResumeID != "" {
		a = append(a, "--resume", l.ResumeID)
	}
	if l.SessionID != "" {
		a = append(a, "--session-id", l.SessionID)
	}
	return Spec{
		Argv:      a,
		MCPConfig: func(baseURL, token string) string { return mcpConfig(baseURL, token, servers) },
		Env:       map[string]string{"DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1"},
	}, nil
}

// joinSorted merges two names with an already comma-joined list into one sorted list.
func joinSorted(a, b, list string) string {
	names := []string{a, b}
	if list != "" {
		names = append(names, strings.Split(list, ",")...)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// grantedServers is g's server names; none for a nil grant.
func grantedServers(g ToolGrantView) []string {
	if g == nil {
		return nil
	}
	return g.Servers()
}

// allowedTools lists exact mcp__<server>__<tool> names for servers in g, sorted.
func allowedTools(g ToolGrantView, servers []string) (string, error) {
	var names []string
	for _, srv := range servers {
		if !nameRE.MatchString(srv) {
			return "", fmt.Errorf("invalid MCP server name %q", srv)
		}
		for _, t := range g.Tools(srv) {
			if !nameRE.MatchString(t) {
				return "", fmt.Errorf("invalid tool name %q on server %q", t, srv)
			}
			names = append(names, "mcp__"+srv+"__"+t)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ","), nil
}

func claudeACP(c Capabilities) (Spec, error) {
	if len(grantedServers(c.Grant)) > 0 {
		return Spec{}, fmt.Errorf("acp mode with tools is not supported yet")
	}
	opts := map[string]any{"tools": []any{}, "mcpServers": map[string]any{}, "strictMcpConfig": true}
	if !c.InheritUser {
		opts["settingSources"] = []any{}
	}
	if c.Model != "" {
		opts["model"] = c.Model
	}
	return Spec{ACPMeta: map[string]any{"claudeCode": map[string]any{"options": opts}}}, nil
}

// mcpConfig returns single-line mcpServers JSON, one http entry per server.
func mcpConfig(baseURL, token string, servers []string) string {
	type entry struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	m := map[string]entry{}
	for _, s := range servers {
		m[s] = entry{"http", strings.TrimRight(baseURL, "/") + "/mcp/" + s, map[string]string{"Authorization": "Bearer " + token}}
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": m})
	return string(b)
}

// Claude Code's own command line, as far as a launch has to understand it.
var (
	// claudeOwnsSession: the caller has already decided which session this is.
	claudeOwnsSession = map[string]bool{
		"-c": true, "--continue": true, "-r": true, "--resume": true,
		"--session-id": true, "--from-pr": true, "--teleport": true,
	}
	// claudeNoSession: a run that starts no session in this terminal, because it prints and exits or
	// hands over to the Claude Desktop app.
	claudeNoSession = map[string]bool{
		"-v": true, "--version": true, "-h": true, "--help": true, "--desktop": true,
	}
	// claudeSetsPermission: the caller has already said how much the session may do. --restricted is a
	// choice of its own, which Claude Code refuses together with bypass; a --settings file of the caller's
	// may hold permissions.defaultMode, which an added flag would override whatever their order.
	claudeSetsPermission = map[string]bool{
		"--permission-mode": true, "--dangerously-skip-permissions": true,
		"--restricted": true, "--settings": true,
		// Bypass made available, not turned on: adding the flag would turn it on.
		"--allow-dangerously-skip-permissions": true,
	}
	// claudeSubcommands are Claude Code's own commands, none of which starts a session.
	claudeSubcommands = map[string]bool{
		"agents": true, "attach": true, "auth": true, "auto-mode": true, "doctor": true,
		"gateway": true, "import": true, "install": true, "logs": true, "mcp": true,
		"plugin": true, "plugins": true, "purge": true, "respawn": true, "rm": true,
		"setup-token": true, "stop": true, "kill": true, "ultrareview": true,
		"update": true, "upgrade": true,
	}
)

// StartsNewSession: a run of Claude Code's own is one aimux adds nothing to, whether its subcommand comes
// first or after the global options a caller or a wrapper of theirs wrote (claude --verbose mcp help).
func (claudeCode) StartsNewSession(args []string) bool {
	if anyFlag(args, claudeOwnsSession) || anyFlag(args, claudeNoSession) {
		return false
	}
	return !anyWord(args, claudeSubcommands)
}

func (claudeCode) SetsPermission(args []string) bool { return anyFlag(args, claudeSetsPermission) }

// PickerArgs: Claude Code reads a model picker from a settings document.
func (claudeCode) PickerArgs(path string) []string { return []string{"--settings", path} }

// WithoutPickerArgs drops --settings <path> and --settings=<path> where ours(path), up to a --; every other
// argument, the owner's own settings files and inline settings documents included, stays as it was. A value
// that opens a JSON object is an inline document, never a file, and is not asked about.
func (claudeCode) WithoutPickerArgs(args []string, ours func(path string) bool) []string {
	drop := func(v string) bool { return !strings.HasPrefix(strings.TrimSpace(v), "{") && ours(v) }
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return append(out, args[i:]...)
		case a == "--settings" && i+1 < len(args) && drop(args[i+1]):
			i++
			continue
		case strings.HasPrefix(a, "--settings=") && drop(strings.TrimPrefix(a, "--settings=")):
			continue
		}
		out = append(out, a)
	}
	return out
}

// TerminalArgs: Claude Code in a terminal, held to the profile as a print-mode turn is (claudePrint), with no MCP
// server from any configuration. Granted MCP tools need the tool gateway's session token in an MCP config, which
// a terminal session does not get yet, so a grant with servers is refused rather than started without them.
func (claudeCode) TerminalArgs(c Capabilities, sessionID string) ([]string, error) {
	if !uuidRE.MatchString(sessionID) {
		return nil, fmt.Errorf("session id %q: must be a UUID", sessionID)
	}
	if servers := grantedServers(c.Grant); len(servers) > 0 {
		return nil, fmt.Errorf("%w: a terminal session with MCP tools (%s)", ErrHarnessNotSupported, strings.Join(servers, ", "))
	}
	tools, allowed := "", ""
	if c.Web {
		tools, allowed = "WebSearch,WebFetch", "WebFetch,WebSearch"
	}
	a := []string{"--session-id", sessionID, "--tools", tools}
	if allowed != "" {
		a = append(a, "--allowedTools", allowed)
	}
	a = append(a, "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`)
	if !c.InheritUser {
		a = append(a, "--setting-sources", "")
	}
	if c.Model != "" {
		a = append(a, "--model", c.Model)
	}
	return a, nil
}

// claudeTerminalPermission are the permission flags a sandbox session passes on to Claude Code; --permission-mode
// takes a value. --settings and --restricted are not among them: they name or change settings, not the mode.
var claudeTerminalPermission = map[string]bool{
	"--permission-mode": true, "--dangerously-skip-permissions": true, "--allow-dangerously-skip-permissions": true,
}

// TerminalPermission: Claude Code's permission flags, in the order given, and every other argument as rest.
func (claudeCode) TerminalPermission(args []string) (permission, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		if !claudeTerminalPermission[name] {
			rest = append(rest, args[i])
			continue
		}
		if name != "--permission-mode" {
			if hasValue {
				return nil, nil, fmt.Errorf("%s takes no value", name)
			}
			permission = append(permission, args[i])
			continue
		}
		if !hasValue {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return nil, nil, fmt.Errorf("--permission-mode needs a mode")
			}
			i++
			value = args[i]
			permission = append(permission, name, value)
		} else {
			permission = append(permission, args[i])
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return nil, nil, fmt.Errorf("--permission-mode needs a mode")
		}
	}
	// Bypass asked for: its one-time warning (default answer: exit) is accepted through flag settings, which a
	// clean profile (--setting-sources "") still reads. Asking for bypass is the acceptance.
	for i, a := range permission {
		if a == "--dangerously-skip-permissions" || a == "--permission-mode=bypassPermissions" ||
			(a == "--permission-mode" && i+1 < len(permission) && permission[i+1] == "bypassPermissions") {
			permission = append(permission, "--settings", `{"skipDangerousModePermissionPrompt":true}`)
			break
		}
	}
	return permission, rest, nil
}

// TerminalPrepare: a fresh sandbox has no ~/.claude.json, so Claude Code would ask for a theme, show its security
// notes, then ask whether to trust the folder (its default answer exits). This writes the state those screens
// leave behind: onboarding done and the working folder trusted. A state already there is left as it is; a folder
// name JSON cannot hold as is is skipped.
func (claudeCode) TerminalPrepare() string {
	return `if [ ! -e "$HOME/.claude.json" ]; then case "$PWD" in *'"'*|*'\'*) ;; *) ` +
		`printf '{"hasCompletedOnboarding":true,"theme":"dark","projects":{"%s":{"hasTrustDialogAccepted":true}}}\n' "$PWD" > "$HOME/.claude.json";; esac; fi`
}

// SetupRoots is ~/.claude and every folder Claude Code's plugins install from that exists.
func (claudeCode) SetupRoots(home string) []string {
	roots := []string{filepath.Join(home, ".claude")}
	data, err := os.ReadFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json")) // #nosec G304 -- Claude Code's own file
	if err != nil {
		return roots
	}
	var file struct {
		Plugins map[string][]struct {
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	if json.Unmarshal(data, &file) != nil {
		return roots
	}
	names := make([]string, 0, len(file.Plugins))
	for name := range file.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	for _, name := range names {
		for _, entry := range file.Plugins[name] {
			p := filepath.Clean(entry.InstallPath)
			if entry.InstallPath == "" || seen[p] {
				continue
			}
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				roots, seen[p] = append(roots, p), true
			}
		}
	}
	return roots
}
