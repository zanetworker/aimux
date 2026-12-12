package cmd

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/remoteapi"
)

// remoteFix is the restart command alone, so it runs as pasted; what can keep the restarted serve from starting is
// said in the problem (remoteCaveat).
const remoteFix = "launchctl kickstart -k gui/$(id -u)/com.aimux.remote-serve"

const remoteCaveat = "if Wingman's fallback holds the socket, the restarted serve refuses until the fallback exits " +
	"after 30 idle minutes or its pid, named in the job's log, is stopped"

// remoteServeHandler is the tailnet listener's handler as remote serve builds it.
func remoteServeHandler(version string) http.Handler {
	return (&remoteapi.API{Version: version, StartedAt: probeTestStartedAt}).Handler([]string{"me@example.com"}, []string{"mac.tail1.ts.net"})
}

func installRemoteJob(t *testing.T, dir string, args ...string) {
	t.Helper()
	argv := ""
	for _, a := range append([]string{"/Users/me/go/bin/aimux"}, args...) {
		argv += "<string>" + a + "</string>"
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Label</key><string>com.aimux.remote-serve</string>
<key>ProgramArguments</key><array>` + argv + `</array></dict></plist>`
	if err := os.WriteFile(filepath.Join(dir, "com.aimux.remote-serve.plist"), []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProbe_RemoteServeOK(t *testing.T) {
	addr := probeHTTPServer(t, remoteServeHandler(probeTestBuild))
	assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: t.TempDir()}, controller.ServiceStatus{
		Name: "remote serve", State: controller.ServiceOK, Build: probeTestBuild, Address: addr,
		StartedAt: &probeTestStartedAt, RestartFix: remoteFix, RestartCaveat: remoteCaveat,
	})
}

// A remote serve from before /healthz refuses the request at its Host check (403). With its job installed that is
// an older build to restart, the one that ran for three days on 2026-12-06's build; without it, a stranger.
func TestProbe_RemoteServeOlderBuildHasNoHealthAnswer(t *testing.T) {
	old := remoteapi.RequireTailnetUser([]string{"me@example.com"}, []string{"mac.tail1.ts.net"}, http.NotFoundHandler())
	addr := probeHTTPServer(t, old)
	plists := t.TempDir()
	installRemoteJob(t, plists, "remote", "serve")
	assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: plists}, controller.ServiceStatus{
		Name: "remote serve", Address: addr, RestartFix: remoteFix, RestartCaveat: remoteCaveat, State: controller.ServiceDegraded, Reason: "no health answer",
	})
	assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: t.TempDir()}, controller.ServiceStatus{
		Name: "remote serve", Address: addr, RestartFix: remoteFix, RestartCaveat: remoteCaveat, State: controller.ServiceDown, Reason: "wrong process",
	})
}

func TestProbe_RemoteServeWrongService(t *testing.T) {
	for name, body := range map[string]any{
		"another service": remoteapi.Liveness{Service: "aimux-model-proxy", Status: "ok", Version: probeTestBuild, StartedAt: probeTestStartedAt},
		"no start time":   remoteapi.Liveness{Service: remoteapi.LivenessService, Status: "ok", Version: probeTestBuild},
	} {
		t.Run(name, func(t *testing.T) {
			addr := probeHTTPServer(t, probeJSON(t, "/healthz", "", http.StatusOK, body))
			assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: t.TempDir()}, controller.ServiceStatus{
				Name: "remote serve", Address: addr, RestartFix: remoteFix, RestartCaveat: remoteCaveat, State: controller.ServiceDown, Reason: "wrong process",
			})
		})
	}
}

func TestProbe_RemoteServeNotRunning(t *testing.T) {
	addr := probeClosedAddress(t)
	assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: t.TempDir()}, controller.ServiceStatus{
		Name: "remote serve", Address: addr, RestartFix: remoteFix, RestartCaveat: remoteCaveat, State: controller.ServiceNotInstalled,
	})
	plists := t.TempDir()
	installRemoteJob(t, plists, "remote", "serve")
	assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: plists}, controller.ServiceStatus{
		Name: "remote serve", Address: addr, RestartFix: remoteFix, RestartCaveat: remoteCaveat, State: controller.ServiceDown, Reason: "not running",
	})
}

// The overview turns the build into the older-build item status and the System overview read, with the restart
// command as its fix (no upgrade action: upgrade does not move remote serve).
func TestProbe_RemoteServeOlderThanTheCLI(t *testing.T) {
	addr := probeHTTPServer(t, remoteServeHandler("v0.15.0-180-gdef4567"))
	o := controller.ServicesOverview(t.Context(), probeTestBuild, defaultStatusProbes(statusEnv{remoteAddr: addr, plistDir: t.TempDir()}), 2*time.Second)
	row := o.Services[len(o.Services)-1]
	want := []controller.Attention{{Problem: "build 180 is older than the CLI (184); " + remoteCaveat, Fix: remoteFix, Kind: controller.AttentionOlderBuild}}
	if row.ID != "remote-serve" || !reflect.DeepEqual(row.Attention, want) {
		t.Fatalf("remote serve row %+v, want ID remote-serve and attention %+v", row, want)
	}
	items := o.Attention()
	item := items[len(items)-1]
	if item.ID != "service:remote-serve:older-build" || item.Fix != remoteFix {
		t.Fatalf("overview item %+v, want service:remote-serve:older-build fixed by %q", item, remoteFix)
	}
	upgrade := func(context.Context, string, bool) (string, error) { return "", nil }
	n := controller.NeedsYou{ID: item.ID, Kind: item.Kind, Service: item.Service, Fix: item.Fix}
	if acts := controller.ItemActions(n, controller.ActionDeps{Upgrade: upgrade}); len(acts) != 0 {
		t.Errorf("actions %+v, want none: upgrade does not move remote serve", acts)
	}
}

// Remote serve listens where its job's --port says, else remote_access.port, else 7382: the order its own flags
// are read in.
func TestRemoteServeAddr(t *testing.T) {
	cases := []struct {
		name    string
		job     []string // nil: no job file
		cfgPort int
		want    string
	}{
		{"nothing set", nil, 0, "127.0.0.1:7382"},
		{"the config's port", nil, 7390, "127.0.0.1:7390"},
		{"a job without --port", []string{"remote", "serve"}, 7390, "127.0.0.1:7390"},
		{"the job's --port", []string{"remote", "serve", "--port", "7400"}, 7390, "127.0.0.1:7400"},
		{"the job's --port=", []string{"remote", "serve", "--allow", "me@example.com", "--port=7401"}, 0, "127.0.0.1:7401"},
		{"a --port with no value", []string{"remote", "serve", "--port"}, 0, "127.0.0.1:7382"},
		{"a --port that is no port", []string{"remote", "serve", "--port", "70000"}, 7390, "127.0.0.1:7390"},
		{"a --port that is no number", []string{"remote", "serve", "--port=x"}, 0, "127.0.0.1:7382"},
		{"the lowest port", []string{"remote", "serve", "--port=1"}, 7390, "127.0.0.1:1"},
		{"port 0", []string{"remote", "serve", "--port=0"}, 7390, "127.0.0.1:7390"},
		{"the highest port", []string{"remote", "serve", "--port", "65535"}, 7390, "127.0.0.1:65535"},
		{"one past the highest port", []string{"remote", "serve", "--port", "65536"}, 7390, "127.0.0.1:7390"},
		// As cobra reads the flag: the last one wins, even when it means "the default".
		{"the last --port wins", []string{"remote", "serve", "--port", "7400", "--port=7401"}, 7390, "127.0.0.1:7401"},
		{"a last --port of 0", []string{"remote", "serve", "--port=7400", "--port=0"}, 7390, "127.0.0.1:7390"},
		// After -- nothing is a flag.
		{"a --port after --", []string{"remote", "serve", "--", "--port", "7400"}, 0, "127.0.0.1:7382"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.job != nil {
				installRemoteJob(t, dir, tc.job...)
			}
			cfg := config.Config{RemoteAccess: config.RemoteAccessConfig{Port: tc.cfgPort}}
			if got := remoteServeAddr(filepath.Join(dir, "com.aimux.remote-serve.plist"), cfg); got != tc.want {
				t.Errorf("remoteServeAddr = %q, want %q", got, tc.want)
			}
		})
	}
}

// status and the System screens find remote serve where its installed job starts it.
func TestDefaultStatusEnv_RemoteServeWhereItsJobListens(t *testing.T) {
	home := t.TempDir()
	plists := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(plists, 0o700); err != nil {
		t.Fatal(err)
	}
	installRemoteJob(t, plists, "remote", "serve", "--port", "7400")
	if got := defaultStatusEnv(home, probeTestBuild, config.Config{}).remoteAddr; got != "127.0.0.1:7400" {
		t.Errorf("remoteAddr = %q, want 127.0.0.1:7400", got)
	}
}

// A valid job file with XML comments still gives its port: reading it is not editing it.
func TestRemoteServeAddr_JobFileWithComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "com.aimux.remote-serve.plist")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!-- kept by hand -->
<plist version="1.0"><dict><key>Label</key><string>com.aimux.remote-serve</string>
<!-- the phone port -->
<key>ProgramArguments</key><array><string>/Users/me/go/bin/aimux</string><!-- serve --><string>remote</string><string>serve</string><string>--port</string><string>7411</string></array></dict></plist>`
	if err := os.WriteFile(path, []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := remoteServeAddr(path, config.Config{}); got != "127.0.0.1:7411" {
		t.Errorf("remoteServeAddr = %q, want 127.0.0.1:7411", got)
	}
}

// A job that runs remote serve --local-only opens no TCP listener: status does not probe the port, calls it down
// or offers a restart (a forced restart would end its turns); it says it runs local-only, its build not read.
func TestProbe_RemoteServeLocalOnlyJob(t *testing.T) {
	home := t.TempDir()
	plists := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(plists, 0o700); err != nil {
		t.Fatal(err)
	}
	installRemoteJob(t, plists, "remote", "serve", "--local-only")
	env := defaultStatusEnv(home, probeTestBuild, config.Config{})
	if !env.remoteLocalOnly {
		t.Fatal("the job's --local-only was not read")
	}
	env.remoteAddr = probeClosedAddress(t) // nothing listens there, as for a local-only serve
	probes := defaultStatusProbes(env)
	// A probe's fix fills a row that timed out: a local-only one has none to give.
	if p := probes[len(probes)-1]; p.RestartFix != "" || p.Address != "socket only" {
		t.Errorf("local-only probe carries fix %q and address %q, want none and socket only", p.RestartFix, p.Address)
	}
	o := controller.ServicesOverview(t.Context(), probeTestBuild, probes, 2*time.Second)
	row := o.Services[len(o.Services)-1]
	want := controller.ServiceStatus{ID: "remote-serve", Name: "remote serve", State: controller.ServiceOK,
		Address: "socket only", ActivityNote: "local-only, not checked"}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("row %+v, want %+v", row, want)
	}
	for _, item := range o.Attention() {
		if item.Service == "remote-serve" {
			t.Errorf("attention %+v for a local-only job", item)
		}
	}

	// The same job without --local-only is probed over TCP: down, with the restart.
	full := t.TempDir()
	installRemoteJob(t, full, "remote", "serve")
	addr := probeClosedAddress(t)
	assertProbeRow(t, statusEnv{remoteAddr: addr, plistDir: full}, controller.ServiceStatus{
		Name: "remote serve", Address: addr, RestartFix: remoteFix, RestartCaveat: remoteCaveat, State: controller.ServiceDown, Reason: "not running",
	})
}

func TestRemoteServeLocalOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		job  []string
		want bool
	}{
		"no job":            {nil, false},
		"full serve":        {[]string{"remote", "serve", "--port", "7400"}, false},
		"local-only":        {[]string{"remote", "serve", "--local-only"}, true},
		"local-only=true":   {[]string{"remote", "serve", "--local-only=true"}, true},
		"local-only=false":  {[]string{"remote", "serve", "--local-only=false"}, false},
		"after --":          {[]string{"remote", "serve", "--", "--local-only"}, false},
		"the last one wins": {[]string{"remote", "serve", "--local-only", "--local-only=false"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.job != nil {
				installRemoteJob(t, dir, tc.job...)
			}
			if got := remoteServeLocalOnly(filepath.Join(dir, "com.aimux.remote-serve.plist")); got != tc.want {
				t.Errorf("remoteServeLocalOnly = %v, want %v", got, tc.want)
			}
		})
	}
}
