package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/cache"
	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/provider"
)

// TestNewApp_ReadsHomeAndProject: NewApp is newApp plus what it reads and
// starts. It loads the config from HOME with the launch folder's project
// config over it, shows the startup cache, and turns on the refresh's side
// effects; with the receiver off in the config it starts none.
func TestNewApp_ReadsHomeAndProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".aimux"), 0o750); err != nil {
		t.Fatal(err)
	}
	homeConfig := "shell: /bin/home-shell\nrefresh_interval: 7s\n"
	if err := os.WriteFile(filepath.Join(home, ".aimux", "config.yaml"), []byte(homeConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".aimux"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".aimux", "config.yaml"), []byte("shell: /bin/project-shell\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cached := []agent.Agent{{PID: 4242, Name: "from-cache", Status: agent.StatusIdle, StartTime: time.Now()}}
	if err := cache.Save(filepath.Join(home, ".aimux", "cache", "last-seen.json"), cached); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)

	app := NewApp()

	if app.cfg.Shell != "/bin/project-shell" {
		t.Errorf("shell = %q, want the project config's /bin/project-shell over the home one", app.cfg.Shell)
	}
	if app.cfg.RefreshInterval != "7s" {
		t.Errorf("refresh interval = %q, want the home config's 7s (the project does not set it)", app.cfg.RefreshInterval)
	}
	if len(app.instances) != 1 || app.instances[0].PID != 4242 {
		t.Errorf("instances = %+v, want the cached agent 4242", app.instances)
	}
	if app.tmuxCleanup == nil {
		t.Error("tmuxCleanup not set: NewApp's refreshes would leave orphaned tmux sessions")
	}
	if want := filepath.Join(home, ".aimux", "cache", "last-seen.json"); app.cachePath != want {
		t.Errorf("cachePath = %q, want %q", app.cachePath, want)
	}
	if app.otelReceiver != nil {
		t.Error("a receiver was started though the config leaves it off")
	}
}

func TestSubagentKeys_OnlyProvidersThatReportSubagents(t *testing.T) {
	providers := provider.NewRegistry(t.TempDir(), config.Default()).Enabled()
	keys := subagentKeys(providers)

	want := 0
	for _, p := range providers {
		k := p.SubagentAttrKeys()
		sn := p.OTELServiceName()
		if sn == "" || k.Empty() {
			if _, ok := keys[sn]; ok && sn != "" {
				t.Errorf("%s has no subagent keys but is in the map", p.Name())
			}
			continue
		}
		want++
		if got, ok := keys[sn]; !ok || got != k {
			t.Errorf("%s (%s): keys %+v, want %+v", p.Name(), sn, got, k)
		}
	}
	if want == 0 {
		t.Fatal("no registered provider reports subagent keys; the test checks nothing")
	}
	if len(keys) != want {
		t.Errorf("map has %d entries, want %d", len(keys), want)
	}
}

// TestNewApp_StoresUnderItsHome: newApp keeps its stores under the home it is
// given, whatever the process HOME is, so a caller (the test harness) that
// passes a temp home never reads or writes the owner's ~/.aimux.
func TestNewApp_StoresUnderItsHome(t *testing.T) {
	home := t.TempDir()
	elsewhere := t.TempDir()
	t.Setenv("HOME", elsewhere)
	controller.NewSessionStore(filepath.Join(home, ".aimux")).PutMeta("box", controller.LaunchMeta{SessionID: "sid-1"})

	app := newApp(config.Default(), home, home, nil)

	if got := app.remoteSessionIDs.Get("box"); got != "sid-1" {
		t.Errorf("remote session store: Get(box) = %q, want sid-1 from %s", got, home)
	}
	if _, err := app.sessionMgr.CreateSession("claude", "local", home, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".aimux", "sessions.json")); err != nil {
		t.Errorf("session manager did not write under the given home: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("newApp wrote under the process HOME %s: %v", elsewhere, entries)
	}
}
