package controller

import (
	"os/exec"
	"slices"
	"testing"
)

// A resume aimux starts goes through the same preparation as `aimux claude` (the /model picker, the launch
// record) when the harness has one: the command becomes this aimux's wrapper with the same arguments, in the
// same folder.
func TestThroughHarnessWrapper(t *testing.T) {
	cmd := exec.Command("/usr/local/bin/claude", "--resume", "0fd19e22-3d75-4a7e-9c1f-111111111111", "--dangerously-skip-permissions")
	cmd.Dir = "/work/repo"
	got := ThroughHarnessWrapper(cmd, "claude", "/opt/aimux")
	want := []string{"/opt/aimux", "claude", "--resume", "0fd19e22-3d75-4a7e-9c1f-111111111111", "--dangerously-skip-permissions"}
	if got.Path != "/opt/aimux" || !slices.Equal(got.Args, want) || got.Dir != "/work/repo" {
		t.Errorf("got %s %q in %s", got.Path, got.Args, got.Dir)
	}

	// No wrapper, a harness aimux does not prepare, or no command: as it was.
	if same := ThroughHarnessWrapper(cmd, "claude", ""); same != cmd {
		t.Error("no wrapper changed the command")
	}
	codex := exec.Command("/usr/local/bin/codex", "resume", "x")
	if same := ThroughHarnessWrapper(codex, "codex", "/opt/aimux"); same != codex {
		t.Error("a harness aimux does not prepare was wrapped")
	}
	if ThroughHarnessWrapper(nil, "claude", "/opt/aimux") != nil {
		t.Error("no command became one")
	}
}
