package main

import (
	"slices"
	"testing"
)

func TestVersionVar(t *testing.T) {
	// version is set via ldflags at build time; default is "dev"
	if version == "" {
		t.Fatal("version should not be empty")
	}
	if version != "dev" {
		t.Logf("version set to %s (via ldflags)", version)
	}
}

// The TUI's sandbox session command: aimux spawn with the profile and the in-sandbox guard always, --mode only
// when chosen, --dry-run only for the check.
func TestSandboxSessionCommand(t *testing.T) {
	for _, c := range []struct {
		mode   string
		dryRun bool
		want   []string
	}{
		{"", false, []string{"spawn", "--profile", "research", "--in-sandbox"}},
		{"", true, []string{"spawn", "--profile", "research", "--in-sandbox", "--dry-run"}},
		{"plan", false, []string{"spawn", "--profile", "research", "--in-sandbox", "--mode", "plan"}},
		{"plan", true, []string{"spawn", "--profile", "research", "--in-sandbox", "--mode", "plan", "--dry-run"}},
	} {
		got := sandboxSessionCommand("research", c.mode, c.dryRun)
		if len(got) < 1 || !slices.Equal(got[1:], c.want) {
			t.Errorf("%q dry %v: %q", c.mode, c.dryRun, got)
		}
	}
}
