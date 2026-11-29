package provider

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// One set of permission modes, in aimux's words, and each harness's flags for them. A word a harness cannot
// honour is an error, never a launch with no flag: for Codex that would drop its sandbox.
func TestModeArgs(t *testing.T) {
	claude, codex := &Claude{}, &Codex{}
	for _, tc := range []struct {
		mode          string
		claude, codex []string
	}{
		{"", nil, []string{"--sandbox", "workspace-write"}},
		{"default", nil, []string{"--sandbox", "workspace-write"}},
		{"plan", []string{"--permission-mode", "plan"}, []string{"--sandbox", "read-only"}},
		{"acceptEdits", []string{"--permission-mode", "acceptEdits"}, []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request"}},
		{"dontAsk", []string{"--permission-mode", "dontAsk"}, []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}},
		{"bypass", []string{"--dangerously-skip-permissions"}, []string{"--dangerously-bypass-approvals-and-sandbox"}},
	} {
		if got, err := claude.ModeArgs(tc.mode); err != nil || !slices.Equal(got, tc.claude) {
			t.Errorf("claude %q: %q %v", tc.mode, got, err)
		}
		if got, err := codex.ModeArgs(tc.mode); err != nil || !slices.Equal(got, tc.codex) {
			t.Errorf("codex %q: %q %v", tc.mode, got, err)
		}
	}
	// Every mode aimux names is one both answer for, and is what each offers a launcher.
	for _, mode := range Modes {
		for name, p := range map[string]ModeMapper{"claude": claude, "codex": codex} {
			if _, err := p.ModeArgs(mode); err != nil {
				t.Errorf("%s has no answer for %q: %v", name, mode, err)
			}
		}
	}
	if !slices.Equal(claude.SpawnArgs().Modes, Modes) || !slices.Equal(codex.SpawnArgs().Modes, Modes) {
		t.Errorf("offered: claude %v, codex %v", claude.SpawnArgs().Modes, codex.SpawnArgs().Modes)
	}
	// Codex's older words still work, as the modes they meant.
	for old, want := range map[string]string{"read-only": "plan", "full-auto": "acceptEdits", "full-access": "bypass"} {
		got, err := codex.ModeArgs(old)
		wanted, _ := codex.ModeArgs(want)
		if CanonicalMode(old) != want || CanonicalMode(want) != want {
			t.Errorf("canonical %q: %q", old, CanonicalMode(old))
		}
		if err != nil || !slices.Equal(got, wanted) {
			t.Errorf("codex %q: %q %v, want what %q gives", old, got, err, want)
		}
	}
	for name, p := range map[string]ModeMapper{"claude": claude, "codex": codex} {
		if _, err := p.ModeArgs("auto"); !errors.Is(err, ErrModeUnsupported) || !strings.Contains(err.Error(), "auto") {
			t.Errorf("%s, an unknown mode: %v", name, err)
		}
	}
}

// The command each provider builds carries its mode's flags, and one given an unknown mode stays restricted.
func TestSpawnCommand_CarriesTheMode(t *testing.T) {
	has := func(args []string, want ...string) bool {
		return strings.Contains(" "+strings.Join(args, " ")+" ", " "+strings.Join(want, " ")+" ")
	}
	if cmd := (&Codex{}).SpawnCommand("/tmp", "", "bypass"); !has(cmd.Args, "--dangerously-bypass-approvals-and-sandbox") || has(cmd.Args, "--sandbox") {
		t.Errorf("codex bypass: %q", cmd.Args)
	}
	if cmd := (&Codex{}).SpawnCommand("/tmp", "", "nonsense"); !has(cmd.Args, "--sandbox", "workspace-write") {
		t.Errorf("codex with an unknown mode lost its sandbox: %q", cmd.Args)
	}
	if cmd := (&Codex{}).SpawnCommand("/tmp", "", "full-auto"); has(cmd.Args, "--full-auto") {
		t.Errorf("codex is given a flag it no longer has: %q", cmd.Args)
	}
	if cmd := (&Claude{}).SpawnCommand("/tmp", "", "bypass"); !has(cmd.Args, "--dangerously-skip-permissions") {
		t.Errorf("claude bypass: %q", cmd.Args)
	}
	if cmd := (&Claude{}).SpawnCommand("/tmp", "", "nonsense"); len(cmd.Args) != 1 {
		t.Errorf("claude with an unknown mode: %q", cmd.Args)
	}
}

// A mode is checked by the provider's name alone, before a launch is planned or recorded.
func TestCheckMode(t *testing.T) {
	for _, ok := range [][2]string{{"claude", "bypass"}, {"codex", "plan"}, {"codex", "full-auto"}, {"claude", ""}, {"something-else", "whatever"}} {
		if err := CheckMode(ok[0], ok[1]); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][2]string{{"claude", "auto"}, {"codex", "auto"}, {"claude", "read-only"}} {
		if err := CheckMode(bad[0], bad[1]); !errors.Is(err, ErrModeUnsupported) {
			t.Errorf("%v: %v", bad, err)
		}
	}
}
