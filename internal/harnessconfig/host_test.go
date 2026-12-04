package harnessconfig

import (
	"errors"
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
