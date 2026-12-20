package harnessconfig

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// Every harness is one registration, found by its name and by the provider that launches it.
func TestHosts(t *testing.T) {
	names := map[string]bool{}
	providers := map[string]bool{}
	for _, h := range Hosts() {
		if h.Name() == "" || h.Provider() == "" || names[h.Name()] || providers[h.Provider()] {
			t.Errorf("host %q (provider %q) is empty or registered twice", h.Name(), h.Provider())
		}
		names[h.Name()], providers[h.Provider()] = true, true
		if byName, ok := HostFor(h.Name()); !ok || byName != h {
			t.Errorf("HostFor(%q) = %v %v", h.Name(), byName, ok)
		}
		if byProvider, ok := HostForProvider(h.Provider()); !ok || byProvider != h {
			t.Errorf("HostForProvider(%q) = %v %v", h.Provider(), byProvider, ok)
		}
	}
	if !names["claude-code"] || !names["codex"] {
		t.Errorf("hosts %v", names)
	}
	if _, ok := HostFor("nope"); ok {
		t.Error("an unknown harness was found")
	}
	if _, ok := HostForProvider(""); ok {
		t.Error("an empty provider was found")
	}
}

// A clean start drops the owner's settings and every ambient MCP server: both flags, since Claude Code finds
// MCP servers apart from its settings sources.
func TestClaudeCode_HostCapabilities(t *testing.T) {
	h, _ := HostFor("claude-code")
	clean, ok := h.(CleanStarter)
	if !ok || !slices.Equal(clean.CleanArgs(), []string{"--setting-sources", "", "--strict-mcp-config"}) {
		t.Errorf("clean start: %v", ok)
	}
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	if sess, ok := h.(SessionStarter); !ok || !slices.Equal(sess.SessionArgs(id), []string{"--session-id", id}) {
		t.Errorf("session id at start: %v", ok)
	}
}

// A capability is claimed one at a time. Codex claims neither yet; when it does, its flags get a test here,
// checked against the real CLI.
func TestHostsWithoutCapabilities(t *testing.T) {
	for _, name := range []string{"codex"} {
		h, ok := HostFor(name)
		if !ok {
			t.Fatalf("%s is not registered", name)
		}
		if _, clean := h.(CleanStarter); clean {
			t.Errorf("%s claims a clean start; add its test", name)
		}
		if _, sess := h.(SessionStarter); sess {
			t.Errorf("%s claims a session id at start; add its test", name)
		}
	}
}

type grant map[string][]string

func (g grant) Servers() []string {
	var s []string
	for k := range g {
		s = append(s, k)
	}
	return s
}
func (g grant) Tools(server string) []string { return g[server] }

// A terminal session in a sandbox starts with what the profile allows and nothing more: the profile's web tools
// only, no MCP server from any configuration, none of the owner's settings, its model, under the session id.
func TestClaudeCode_TerminalArgs(t *testing.T) {
	a, _ := For("claude-code")
	term, ok := a.(TerminalStarter)
	if !ok {
		t.Fatal("Claude Code cannot start a terminal session")
	}
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	got, err := term.TerminalArgs(Capabilities{Web: true, Model: "claude-opus-5-5"}, id)
	want := []string{"--session-id", id, "--tools", "WebSearch,WebFetch", "--allowedTools", "WebFetch,WebSearch",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--setting-sources", "", "--model", "claude-opus-5-5"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("web profile: %q %v", got, err)
	}
	// No web: no tools at all.
	if got, _ := term.TerminalArgs(Capabilities{}, id); !slices.Contains(got, "--tools") || got[slices.Index(got, "--tools")+1] != "" || slices.Contains(got, "--allowedTools") {
		t.Errorf("no web: %q", got)
	}
	// The owner's settings, when the profile loads them: no --setting-sources.
	if got, _ := term.TerminalArgs(Capabilities{InheritUser: true}, id); slices.Contains(got, "--setting-sources") {
		t.Errorf("inherit: %q", got)
	}
	// MCP tools need the gateway's session token, which a terminal session does not get yet: refused.
	if _, err := term.TerminalArgs(Capabilities{Grant: grant{"jira": {"search"}}}, id); !errors.Is(err, ErrHarnessNotSupported) {
		t.Errorf("tool sets: %v", err)
	}
	if _, err := term.TerminalArgs(Capabilities{}, "not-a-uuid"); err == nil {
		t.Error("a bad session id was taken")
	}
}

// TerminalPermission takes Claude Code's permission flags out of a sandbox session's arguments (they go on to
// Claude Code in the sandbox) and leaves every other argument for the caller to refuse.
func TestClaudeCode_TerminalPermission(t *testing.T) {
	cases := []struct {
		args, perm, rest []string
		err              bool
	}{
		{nil, nil, nil, false},
		{[]string{"--permission-mode", "default"}, []string{"--permission-mode", "default"}, nil, false},
		{[]string{"--permission-mode=plan"}, []string{"--permission-mode=plan"}, nil, false},
		// Bypass asked for: its one-time warning is accepted through flag settings, which a clean profile still reads.
		{[]string{"--dangerously-skip-permissions"}, []string{"--dangerously-skip-permissions", "--settings", `{"skipDangerousModePermissionPrompt":true}`}, nil, false},
		{[]string{"--allow-dangerously-skip-permissions", "--permission-mode", "bypassPermissions", "-c"},
			[]string{"--allow-dangerously-skip-permissions", "--permission-mode", "bypassPermissions", "--settings", `{"skipDangerousModePermissionPrompt":true}`}, []string{"-c"}, false},
		// --settings names a file on this machine, which the sandbox does not have: not a permission it passes on.
		{[]string{"--settings", "/x.json"}, nil, []string{"--settings", "/x.json"}, false},
		{[]string{"--permission-mode"}, nil, nil, true},
		{[]string{"--permission-mode="}, nil, nil, true},
		// An option where the mode should be is a missing mode, not the mode.
		{[]string{"--permission-mode", "-c"}, nil, nil, true},
		{[]string{"--permission-mode=-c"}, nil, nil, true},
		// The skip-permissions switches take no value.
		{[]string{"--dangerously-skip-permissions=false"}, nil, nil, true},
		{[]string{"--allow-dangerously-skip-permissions=1"}, nil, nil, true},
	}
	ts := claudeCode{}
	for _, c := range cases {
		perm, rest, err := ts.TerminalPermission(c.args)
		if (err != nil) != c.err || !slices.Equal(perm, c.perm) || !slices.Equal(rest, c.rest) {
			t.Errorf("%q: perm %q rest %q err %v", c.args, perm, rest, err)
		}
	}
}

// TerminalPrepare writes Claude Code's first-run state in a fresh sandbox (onboarding done, the working folder
// trusted), so a session opens at its prompt; a state already there is left alone.
func TestClaudeCode_TerminalPrepare(t *testing.T) {
	run := func(home, dir string) map[string]any {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", claudeCode{}.TerminalPrepare()) // #nosec G204 -- the script under test
		cmd.Dir, cmd.Env = dir, []string{"HOME=" + home, "PWD=" + dir, "PATH=/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		b, err := os.ReadFile(filepath.Join(home, ".claude.json")) // #nosec G304 -- a test temp folder
		if err != nil {
			t.Fatal(err)
		}
		var state map[string]any
		if err := json.Unmarshal(b, &state); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return state
	}
	home, dir := t.TempDir(), t.TempDir()
	dir, _ = filepath.EvalSymlinks(dir)
	state := run(home, dir)
	trusted, _ := state["projects"].(map[string]any)[dir].(map[string]any)
	if state["hasCompletedOnboarding"] != true || trusted["hasTrustDialogAccepted"] != true {
		t.Errorf("state %v", state)
	}
	// Already there: left alone.
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mine":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if state := run(home, dir); state["mine"] != true || state["hasCompletedOnboarding"] != nil {
		t.Errorf("an existing state was replaced: %v", state)
	}
}

// Claude Code's setup lives in ~/.claude and in the folders its plugins install from; a plugin folder that is gone
// is left out, and a home with no plugin file gives ~/.claude alone.
func TestClaudeCode_SetupRoots(t *testing.T) {
	home := t.TempDir()
	plugin := filepath.Join(t.TempDir(), "writing-tools")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}
	h, _ := HostFor("claude-code")
	r, ok := h.(SetupRooter)
	if !ok {
		t.Fatal("Claude Code's host does not say where its setup lives")
	}
	if got := r.SetupRoots(home); len(got) != 1 || got[0] != filepath.Join(home, ".claude") {
		t.Errorf("no plugin file: %v", got)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude", "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := `{"version":2,"plugins":{"w@m":[{"scope":"user","installPath":"` + plugin + `"}],"gone@m":[{"installPath":"/no/such/folder"}]}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	got := r.SetupRoots(home)
	if len(got) != 2 || got[0] != filepath.Join(home, ".claude") || got[1] != plugin {
		t.Errorf("roots %v, want ~/.claude and the existing plugin folder", got)
	}
}
