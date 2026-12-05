package tui

import (
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
)

// sandboxCall is what the TUI asked of the session command: the profile, the mode, and whether a dry run.
type sandboxCall struct {
	profile, mode string
	dryRun        bool
}

// sandboxApp is an app with an openshell environment and a stand-in session command: its dry run prints
// dryRunSays and fails when that is not empty; the session itself prints and waits.
func sandboxApp(t *testing.T, calls *[]sandboxCall, dryRunSays string) App {
	t.Helper()
	app := NewApp()
	app.width, app.height = 140, 60
	app.cfg.Environments = map[string]config.EnvironmentConfig{"openshell": {Type: "openshell"}, "local": {Type: "local"}}
	app.SetSandboxCommand(func(profile, mode string, dryRun bool) []string {
		*calls = append(*calls, sandboxCall{profile, mode, dryRun})
		if dryRun {
			if dryRunSays != "" {
				return []string{"/bin/sh", "-c", "echo 'Error: " + dryRunSays + "' >&2; exit 1"}
			}
			return []string{"/bin/sh", "-c", "echo would start"}
		}
		return []string{"/bin/sh", "-c", "echo started; sleep 5"}
	})
	return app
}

// launch sends msg, then runs the check it starts (the dry run) and hands its answer back, as Bubble Tea does.
func launch(t *testing.T, app App, msg views.LaunchMsg) App {
	t.Helper()
	model, cmd := app.Update(msg)
	a := model.(App)
	if cmd == nil {
		return a
	}
	model, _ = a.Update(cmd())
	return model.(App)
}

// A sandbox profile with a sandbox environment opens a pane running the session's own command, which owns the
// sandbox and the pass; the TUI adds no row it could later reopen with a plain shell.
func TestLaunch_SandboxProfileRunsTheSessionCommand(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	rows := len(app.instances)
	a := launch(t, app, views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	defer a.sessionView.Close()
	// The dry run first, then the session; no mode was chosen, so the profile's own.
	want := []sandboxCall{{"research", "", true}, {"research", "", false}}
	if !a.sessionView.Active() || len(calls) != 2 || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("calls %+v, pane open %v, hint %q", calls, a.sessionView.Active(), a.statusHint)
	}
	if ag := a.sessionView.Agent(); ag == nil || ag.Profile != "research" || ag.Location != "remote" {
		t.Errorf("pane agent %+v", ag)
	}
	if len(a.instances) != rows {
		t.Errorf("a row was added: %d to %d", rows, len(a.instances))
	}
}

// Without the session command (a build that cannot start one), the launch is refused with what to use instead.
func TestLaunch_SandboxProfileWithoutTheCommandIsRefused(t *testing.T) {
	app := NewApp()
	app.width, app.height = 140, 60
	app.cfg.Environments = map[string]config.EnvironmentConfig{"openshell": {Type: "openshell"}}
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	a := model.(App)
	if a.sessionView.Active() || !strings.Contains(a.statusHint, "aimux spawn --profile research") {
		t.Errorf("pane open %v, hint %q", a.sessionView.Active(), a.statusHint)
	}
}

// A sandbox an attach made holds a session only that attach can carry on: Enter on its row opens no shell in it.
func TestOpenRemoteSession_RefusesAnAttachSandbox(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	model, _ := app.openRemoteSession(&agent.Agent{Name: "ax-resear-0a1b2c3d", SandboxName: "ax-resear-0a1b2c3d", Location: "remote"})
	a := model.(App)
	if a.sessionView.Active() || !strings.Contains(a.statusHint, "aimux spawn --profile") {
		t.Errorf("pane open %v, hint %q", a.sessionView.Active(), a.statusHint)
	}
}

// The permission toggle restarts a session on this machine; in a sandbox pane it is refused and the pane kept.
func TestTogglePerms_RefusedInASandboxPane(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	a := launch(t, app, views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	defer a.sessionView.Close()
	model, _ := a.Update(views.SessionTogglePermsMsg{})
	a = model.(App)
	if !a.sessionView.Active() || !strings.Contains(a.statusHint, "this machine") {
		t.Errorf("pane open %v, hint %q", a.sessionView.Active(), a.statusHint)
	}
}

// The session command starts the profile's harness (Claude Code for research): a launch for another provider is
// refused before anything starts.
func TestLaunch_SandboxProfileRefusedForAnotherProvider(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	model, _ := app.Update(views.LaunchMsg{Provider: "codex", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	a := model.(App)
	if len(calls) != 0 || a.sessionView.Active() || !strings.Contains(a.statusHint, "claude") {
		t.Errorf("calls %+v, pane open %v, hint %q", calls, a.sessionView.Active(), a.statusHint)
	}
}

// The session command uses OpenShell's local gateway: an environment naming a gateway of its own is refused.
func TestLaunch_SandboxProfileRefusedOnAnotherGateway(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	app.cfg.Environments["remote-gw"] = config.EnvironmentConfig{Type: "openshell", Gateway: "https://gw.example:8080"}
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "remote-gw"})
	a := model.(App)
	if len(calls) != 0 || a.sessionView.Active() || !strings.Contains(a.statusHint, "gateway") {
		t.Errorf("calls %+v, pane open %v, hint %q", calls, a.sessionView.Active(), a.statusHint)
	}
	if got := sandboxEnvironments(app.cfg.Environments, []string{"local", "openshell", "remote-gw"}); len(got) != 1 || got[0] != "openshell" {
		t.Errorf("offered %v", got)
	}
}

// With the entrance on, a sandbox started without a profile would carry credentials of its own: refused.
func TestLaunch_NoProfileRefusedWhenTheEntranceIsOn(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	app.SetSandboxEntrance(func() bool { return true })
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Environment: "openshell"})
	a := model.(App)
	if !strings.Contains(a.statusHint, "choose a sandbox profile") {
		t.Errorf("hint %q", a.statusHint)
	}
}

// The start's own checks run first, as a dry run that makes nothing: what it refuses (the entrance off) stays in
// the status line, and no pane opens and closes on it.
func TestLaunch_SandboxProfileCheckFailureStays(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "the sandbox entrance is off")
	a := launch(t, app, views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	if a.sessionView.Active() || len(calls) != 1 || !calls[0].dryRun || !strings.Contains(a.statusHint, "entrance is off") {
		t.Errorf("calls %+v, pane open %v, hint %q", calls, a.sessionView.Active(), a.statusHint)
	}
}

// A mode chosen in the launcher reaches the session (the harness's own words come from aimux spawn --mode); a
// model is refused, since the profile chooses it.
func TestLaunch_SandboxProfileModeAndModel(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	a := launch(t, app, views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell", Mode: "plan", ModeChosen: true})
	defer a.sessionView.Close()
	if len(calls) != 2 || calls[0].mode != "plan" || calls[1].mode != "plan" {
		t.Errorf("calls %+v", calls)
	}
	calls = nil
	b := launch(t, sandboxApp(t, &calls, ""), views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell", Model: "opus"})
	if b.sessionView.Active() || len(calls) != 0 || !strings.Contains(b.statusHint, "model") {
		t.Errorf("calls %+v, pane open %v, hint %q", calls, b.sessionView.Active(), b.statusHint)
	}
}

// A check that finishes after a newer launch is discarded: only the latest launch may open the pane, so no
// session is started behind another with nothing left to close it.
func TestLaunch_SandboxProfileStaleCheckDiscarded(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	first, second := t.TempDir(), t.TempDir()
	model, firstCheck := app.Update(views.LaunchMsg{Provider: "claude", Dir: first, Profile: "research", Environment: "openshell"})
	model, secondCheck := model.(App).Update(views.LaunchMsg{Provider: "claude", Dir: second, Profile: "research", Environment: "openshell"})
	model, _ = model.(App).Update(firstCheck())
	a := model.(App)
	if a.sessionView.Active() {
		a.sessionView.Close()
		t.Fatal("the first, superseded launch opened a pane")
	}
	model, _ = a.Update(secondCheck())
	a = model.(App)
	defer a.sessionView.Close()
	if !a.sessionView.Active() || a.sessionView.Agent().WorkingDir != second {
		t.Errorf("pane open %v, agent %+v", a.sessionView.Active(), a.sessionView.Agent())
	}
}

// The pane shows the mode the session was started in, and a refusal stays in the status line until a key.
func TestLaunch_SandboxProfileShowsModeAndKeepsRefusal(t *testing.T) {
	var calls []sandboxCall
	a := launch(t, sandboxApp(t, &calls, ""), views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell", Mode: "bypass", ModeChosen: true})
	defer a.sessionView.Close()
	if a.sessionView.PermMode() != "bypass" {
		t.Errorf("pane mode %q", a.sessionView.PermMode())
	}
	b := launch(t, sandboxApp(t, &calls, "the sandbox entrance is off"), views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	if !b.stickyHint {
		t.Error("the refusal is not kept until a key")
	}
}

// Any newer launch, not only another sandbox profile's, discards a pending check.
func TestLaunch_SandboxProfileCheckDiscardedByAnyLaunch(t *testing.T) {
	var calls []sandboxCall
	app := sandboxApp(t, &calls, "")
	model, check := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	model, _ = model.(App).Update(views.LaunchMsg{Provider: "nope", Dir: t.TempDir()}) // refused, but newer
	model, _ = model.(App).Update(check())
	if a := model.(App); a.sessionView.Active() {
		a.sessionView.Close()
		t.Fatal("a superseded check opened a pane")
	}
}

// The model refusal is kept until a key, and says what to pick.
func TestLaunch_SandboxProfileModelRefusalKept(t *testing.T) {
	var calls []sandboxCall
	a := launch(t, sandboxApp(t, &calls, ""), views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell", Model: "opus"})
	if !a.stickyHint || !strings.Contains(a.statusHint, "default") {
		t.Errorf("sticky %v, hint %q", a.stickyHint, a.statusHint)
	}
}
