package harnessconfig

import (
	"slices"
	"testing"
)

// A clean start drops the owner's settings and every ambient MCP server: both flags, since Claude Code finds
// MCP servers apart from its settings sources.
func TestClaudeCleanArgs(t *testing.T) {
	a, err := For("claude-code")
	if err != nil {
		t.Fatal(err)
	}
	host, ok := a.(HostAdapter)
	if !ok {
		t.Fatal("the Claude Code adapter cannot start on the host")
	}
	if got := host.CleanArgs(); !slices.Equal(got, []string{"--setting-sources", "", "--strict-mcp-config"}) {
		t.Errorf("args %q", got)
	}
	if got := host.SessionArgs("3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"); !slices.Equal(got, []string{"--session-id", "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"}) {
		t.Errorf("session args %q", got)
	}
	if _, err := For("codex"); err == nil {
		t.Error("codex has an adapter; its clean start needs a test")
	}
}
