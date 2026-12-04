package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The profiles as every frontend lists them: the ones that start on this machine first, each with what it means,
// and one that does not resolve still listed, with why.
func TestListProfiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("mine", "name: mine\nextends: builtin:coding\nharness: claude-code\n")
	write("broken", "name: broken\nextends: builtin:nope\n")
	write("codex-clean", "name: codex-clean\nextends: builtin:base\nharness: codex\n")
	write("codex-box", "name: codex-box\nextends: builtin:research\nmodel:\n  provider: codex\n")
	list := ListProfiles(dir)
	names := make([]string, len(list))
	byName := map[string]ProfileInfo{}
	for i, p := range list {
		names[i] = p.Name
		byName[p.Name] = p
	}
	if got := strings.Join(names, " "); got != "coding base mine broken codex-box codex-clean page research research-with-work work-readonly" {
		t.Errorf("order: %s", got)
	}
	coding, mine, work, broken := byName["coding"], byName["mine"], byName["work-readonly"], byName["broken"]
	if !coding.Launchable || !coding.Builtin || coding.Runs != "host" || coding.Harness != "" || len(coding.Means) == 0 || coding.Note != "host · network: everything" || !strings.HasPrefix(coding.Digest, "sha256:") {
		t.Errorf("coding: %+v", coding)
	}
	if !mine.Launchable || mine.Builtin || mine.Harness != "claude-code" {
		t.Errorf("mine: %+v", mine)
	}
	if work.Launchable || work.Runs != "sandbox" || work.Problem != "" {
		t.Errorf("work-readonly: %+v", work)
	}
	if broken.Launchable || broken.Problem == "" || broken.Digest != "" || len(broken.Means) != 0 {
		t.Errorf("broken: %+v", broken)
	}
	// A profile that runs here and that the launch itself would refuse is not offered, and says why.
	if cc := byName["codex-clean"]; cc.Launchable || cc.Runs != "host" || !strings.Contains(cc.CannotStart, "codex") {
		t.Errorf("codex-clean: %+v", cc)
	}
	if !coding.OwnerDefaults || byName["base"].OwnerDefaults {
		t.Errorf("owner defaults: coding %v, base %v", coding.OwnerDefaults, byName["base"].OwnerDefaults)
	}
	// A sandbox profile a terminal session can start in (no tool sets yet) is marked so; one with tool sets is not.
	if r := byName["research"]; !r.Attachable || r.Launchable {
		t.Errorf("research: %+v", r)
	}
	if byName["work-readonly"].Attachable || byName["coding"].Attachable || byName["page"].Attachable || byName["codex-box"].Attachable {
		t.Error("a profile that is not a tool-free sandbox profile is attachable")
	}
	// LaunchableProfiles is the list a launcher offers: only what starts on this machine, by name.
	if got := strings.Join(LaunchableProfiles(dir), " "); got != "coding base mine" {
		t.Errorf("launchable: %s", got)
	}
	// A folder that is not there: the builtins alone.
	if got := ListProfiles(filepath.Join(dir, "absent")); len(got) != 6 {
		t.Errorf("with no folder: %d profiles", len(got))
	}
}
