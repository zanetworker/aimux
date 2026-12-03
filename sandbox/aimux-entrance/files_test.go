package aimuxentrance

import (
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// The login profile carries Claude Code's own setup-token and declares no endpoints: a sandbox policy binds it to
// the model proxy's sandbox entrance, and OpenShell refuses that binding for a profile with endpoints of its own.
func TestClaudeLoginProfile(t *testing.T) {
	var p struct {
		ID          string `yaml:"id"`
		Credentials []struct {
			EnvVars    []string `yaml:"env_vars"`
			AuthStyle  string   `yaml:"auth_style"`
			HeaderName string   `yaml:"header_name"`
		} `yaml:"credentials"`
		Endpoints []any    `yaml:"endpoints"`
		Binaries  []string `yaml:"binaries"`
	}
	if err := yaml.Unmarshal(ClaudeLoginProfile, &p); err != nil {
		t.Fatal(err)
	}
	if p.ID != ClaudeLoginProfileID {
		t.Errorf("id %q, want %q", p.ID, ClaudeLoginProfileID)
	}
	if len(p.Endpoints) != 0 {
		t.Errorf("the profile declares %d endpoints; it must declare none", len(p.Endpoints))
	}
	if len(p.Credentials) != 1 || !slices.Equal(p.Credentials[0].EnvVars, []string{"CLAUDE_CODE_OAUTH_TOKEN"}) ||
		p.Credentials[0].AuthStyle != "bearer" || p.Credentials[0].HeaderName != "authorization" {
		t.Errorf("credentials %+v, want Claude Code's setup-token as a Bearer authorization", p.Credentials)
	}
	if !slices.Contains(p.Binaries, "/usr/lib/node_modules/@anthropic-ai/claude-code/bin/claude.exe") {
		t.Errorf("binaries %v lack Claude Code", p.Binaries)
	}
}
