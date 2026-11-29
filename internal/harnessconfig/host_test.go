package harnessconfig

import (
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
	if !names["claude-code"] || !names["codex"] || !names["gemini-cli"] {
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

// A capability is claimed one at a time. Codex and Gemini claim neither yet; when one does, its flags get a
// test here, checked against the real CLI.
func TestHostsWithoutCapabilities(t *testing.T) {
	for _, name := range []string{"codex", "gemini-cli"} {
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
