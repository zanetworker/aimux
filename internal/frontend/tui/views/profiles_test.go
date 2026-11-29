package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/zanetworker/aimux/internal/controller"
)

func testProfiles() []controller.ProfileInfo {
	return []controller.ProfileInfo{
		{Name: "coding", Runs: "host", Builtin: true, Available: true, Launchable: true, Digest: "sha256:8efad5961174aaaa",
			Note: "host · network: everything", Means: []string{"runs on this machine", "your settings, skills, hooks and MCP servers", "network: everything"}},
		{Name: "work-readonly", Runs: "sandbox", Harness: "claude-code", Builtin: true, Available: true, Digest: "sha256:dc17be4bee67bbbb",
			Means: []string{"runs in a sandbox", "tools: jira:readonly", "Claude Code only"}},
		{Name: "broken", Problem: "unknown profile: builtin:nope"},
	}
}

// The profiles screen: every profile in a list, and beside it the selected one in plain words with how to
// start it. One that does not start here says where it does; one that does not resolve says why.
func TestProfilesView(t *testing.T) {
	v := NewProfilesView()
	if out := v.View(); !strings.Contains(out, "Reading") {
		t.Errorf("before a reading:\n%s", out)
	}
	v.SetSize(120, 30)
	v.SetProfiles(testProfiles())
	out := v.View()
	for _, want := range []string{"coding", "work-readonly", "broken", "runs on this machine", "your settings, skills, hooks and MCP servers",
		"aimux spawn --profile coding", "sha256:8efad5961174"} {
		if !strings.Contains(out, want) {
			t.Errorf("first profile selected, missing %q:\n%s", want, out)
		}
	}
	if sel, ok := v.Selected(); !ok || sel.Name != "coding" {
		t.Errorf("selected %+v %v", sel, ok)
	}
	v.Move(1)
	if out = v.View(); !strings.Contains(out, "runs in a sandbox") || !strings.Contains(out, "aimux remote serve") || strings.Contains(out, "aimux spawn --profile work-readonly") || !strings.Contains(out, "Claude Code only") {
		t.Errorf("a sandbox profile:\n%s", out)
	}
	v.Move(1)
	if out = v.View(); !strings.Contains(out, "unknown profile: builtin:nope") {
		t.Errorf("a profile that does not resolve:\n%s", out)
	}
	v.Move(5) // past the end: stays on the last
	if sel, _ := v.Selected(); sel.Name != "broken" {
		t.Errorf("past the end: %q", sel.Name)
	}
	v.Move(-9)
	if sel, _ := v.Selected(); sel.Name != "coding" {
		t.Errorf("before the start: %q", sel.Name)
	}
	// A new reading keeps the cursor on the same profile when it is still there.
	v.Move(1)
	v.SetProfiles(append([]controller.ProfileInfo{{Name: "added", Runs: "host", Launchable: true}}, testProfiles()...))
	if sel, _ := v.Selected(); sel.Name != "work-readonly" {
		t.Errorf("after a new reading: %q", sel.Name)
	}
	// Narrow: every line fits the width.
	v.SetSize(60, 20)
	for _, line := range strings.Split(v.View(), "\n") {
		if w := lipgloss.Width(line); w > 60 {
			t.Errorf("a line %d wide in a 60-wide view: %q", w, line)
		}
	}
	empty := NewProfilesView()
	empty.SetProfiles(nil)
	if _, ok := empty.Selected(); ok || !strings.Contains(empty.View(), "No profiles") {
		t.Errorf("with none:\n%s", empty.View())
	}
}
