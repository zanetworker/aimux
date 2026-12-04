package tui

import (
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
)

// sandboxApp is an app with an openshell environment and the session command given, recording the profile asked.
func sandboxApp(t *testing.T, asked *string) App {
	t.Helper()
	app := NewApp()
	app.width, app.height = 140, 60
	app.cfg.Environments = map[string]config.EnvironmentConfig{"openshell": {Type: "openshell"}, "local": {Type: "local"}}
	app.SetSandboxCommand(func(profile string) []string {
		*asked = profile
		return []string{"/bin/sh", "-c", "echo started; sleep 5"}
	})
	return app
}

// A sandbox profile with a sandbox environment opens a pane running the session's own command, which owns the
// sandbox and the pass; the TUI adds no row it could later reopen with a plain shell.
func TestLaunch_SandboxProfileRunsTheSessionCommand(t *testing.T) {
	var asked string
	app := sandboxApp(t, &asked)
	rows := len(app.instances)
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	a := model.(App)
	defer a.sessionView.Close()
	if asked != "research" || !a.sessionView.Active() {
		t.Fatalf("asked %q, pane open %v, hint %q", asked, a.sessionView.Active(), a.statusHint)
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
	if a.sessionView.Active() || !strings.Contains(a.statusHint, "aimux claude --profile research") {
		t.Errorf("pane open %v, hint %q", a.sessionView.Active(), a.statusHint)
	}
}

// A sandbox an attach made holds a session only that attach can carry on: Enter on its row opens no shell in it.
func TestOpenRemoteSession_RefusesAnAttachSandbox(t *testing.T) {
	var asked string
	app := sandboxApp(t, &asked)
	model, _ := app.openRemoteSession(&agent.Agent{Name: "ax-resear-0a1b2c3d", SandboxName: "ax-resear-0a1b2c3d", Location: "remote"})
	a := model.(App)
	if a.sessionView.Active() || !strings.Contains(a.statusHint, "aimux claude --profile") {
		t.Errorf("pane open %v, hint %q", a.sessionView.Active(), a.statusHint)
	}
}

// The permission toggle restarts a session on this machine; in a sandbox pane it is refused and the pane kept.
func TestTogglePerms_RefusedInASandboxPane(t *testing.T) {
	var asked string
	app := sandboxApp(t, &asked)
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	a := model.(App)
	defer a.sessionView.Close()
	model, _ = a.Update(views.SessionTogglePermsMsg{})
	a = model.(App)
	if !a.sessionView.Active() || !strings.Contains(a.statusHint, "this machine") {
		t.Errorf("pane open %v, hint %q", a.sessionView.Active(), a.statusHint)
	}
}

// The session command starts the profile's harness (Claude Code for research): a launch for another provider is
// refused before anything starts.
func TestLaunch_SandboxProfileRefusedForAnotherProvider(t *testing.T) {
	var asked string
	app := sandboxApp(t, &asked)
	model, _ := app.Update(views.LaunchMsg{Provider: "codex", Dir: t.TempDir(), Profile: "research", Environment: "openshell"})
	a := model.(App)
	if asked != "" || a.sessionView.Active() || !strings.Contains(a.statusHint, "claude") {
		t.Errorf("asked %q, pane open %v, hint %q", asked, a.sessionView.Active(), a.statusHint)
	}
}

// The session command uses OpenShell's local gateway: an environment naming a gateway of its own is refused.
func TestLaunch_SandboxProfileRefusedOnAnotherGateway(t *testing.T) {
	var asked string
	app := sandboxApp(t, &asked)
	app.cfg.Environments["remote-gw"] = config.EnvironmentConfig{Type: "openshell", Gateway: "https://gw.example:8080"}
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "research", Environment: "remote-gw"})
	a := model.(App)
	if asked != "" || a.sessionView.Active() || !strings.Contains(a.statusHint, "gateway") {
		t.Errorf("asked %q, pane open %v, hint %q", asked, a.sessionView.Active(), a.statusHint)
	}
	if got := sandboxEnvironments(app.cfg.Environments, []string{"local", "openshell", "remote-gw"}); len(got) != 1 || got[0] != "openshell" {
		t.Errorf("offered %v", got)
	}
}

// With the entrance on, a sandbox started without a profile would carry credentials of its own: refused.
func TestLaunch_NoProfileRefusedWhenTheEntranceIsOn(t *testing.T) {
	var asked string
	app := sandboxApp(t, &asked)
	app.SetSandboxEntrance(func() bool { return true })
	model, _ := app.Update(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Environment: "openshell"})
	a := model.(App)
	if !strings.Contains(a.statusHint, "choose a sandbox profile") {
		t.Errorf("hint %q", a.statusHint)
	}
}
