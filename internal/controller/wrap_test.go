package controller

import (
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/harnessconfig"
)

// What a transparent wrapper adds to a harness's own command line: a session id and the owner's default
// permission mode for a new session, and nothing at all for one that carries on.
func TestWrapHarnessRun(t *testing.T) {
	claude, _ := harnessconfig.HostFor("claude-code")
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	newID := func() string { return id }

	// A new session: the mode the owner configured, and an id so the launch can be recorded.
	got, err := WrapHarnessRun(claude, nil, "bypass", newID)
	if err != nil || strings.Join(got.Args, " ") != "--dangerously-skip-permissions --session-id "+id {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Launch.Session != id || got.Launch.Harness != "claude-code" || got.Launch.Provider != "claude" {
		t.Errorf("launch %+v", got.Launch)
	}

	// Carrying on a session: nothing is added and nothing is recorded, since the session already exists and
	// keeps the mode it was started with.
	for _, args := range [][]string{{"-c"}, {"--resume", "abc"}} {
		got, err := WrapHarnessRun(claude, args, "bypass", newID)
		if err != nil || len(got.Args) != 0 || got.Launch.Session != "" {
			t.Errorf("%q: %+v %v", args, got, err)
		}
	}

	// A permission flag of the caller's own is left to stand: aimux adds no second one.
	got, _ = WrapHarnessRun(claude, []string{"--permission-mode", "plan"}, "bypass", newID)
	if strings.Contains(strings.Join(got.Args, " "), "dangerously") {
		t.Errorf("a mode was added over the caller's: %q", got.Args)
	}
	if got.Launch.Session != id {
		t.Errorf("a new session was not recorded: %+v", got.Launch)
	}

	// No configured default: the harness's own mode, so nothing is added for it.
	got, _ = WrapHarnessRun(claude, nil, "", newID)
	if strings.Join(got.Args, " ") != "--session-id "+id {
		t.Errorf("with no default mode: %q", got.Args)
	}

	// A mode the harness does not have is refused rather than passed on.
	if _, err := WrapHarnessRun(claude, nil, "read-only", newID); err == nil {
		t.Error("a mode Claude Code lacks was accepted")
	}

	// A harness that does not read its own command line gets nothing: one harness's flags are never applied to
	// another, so a mode or a resume of the caller's cannot be contradicted by a guess. Codex says nothing yet.
	codex, _ := harnessconfig.HostFor("codex")
	for _, args := range [][]string{nil, {"resume", "--last"}, {"--sandbox", "workspace-write"}} {
		got, err = WrapHarnessRun(codex, args, "plan", newID)
		if err != nil || len(got.Args) != 0 || got.Launch.Session != "" {
			t.Errorf("codex %q: %+v %v", args, got, err)
		}
	}
}
