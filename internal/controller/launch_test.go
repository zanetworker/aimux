package controller_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
)

func TestResolveLaunchRuntime_Local(t *testing.T) {
	env := config.EnvironmentConfig{Type: "local"}
	got := controller.ResolveLaunchRuntime(env)
	if got != "local" {
		t.Errorf("expected 'local', got %q", got)
	}
}

func TestResolveLaunchRuntime_OpenShell(t *testing.T) {
	env := config.EnvironmentConfig{Type: "openshell", Gateway: "https://gw.example.com"}
	got := controller.ResolveLaunchRuntime(env)
	if got != "remote" {
		t.Errorf("expected 'remote', got %q", got)
	}
}

func TestResolveLaunchRuntime_K8s(t *testing.T) {
	env := config.EnvironmentConfig{Type: "k8s", RedisURL: "redis://localhost:6379"}
	got := controller.ResolveLaunchRuntime(env)
	if got != "remote" {
		t.Errorf("expected 'remote', got %q", got)
	}
}

func TestResolveLaunchRuntime_EmptyType(t *testing.T) {
	env := config.EnvironmentConfig{}
	got := controller.ResolveLaunchRuntime(env)
	if got != "local" {
		t.Errorf("expected 'local' for empty type, got %q", got)
	}
}

func TestEnvironmentNames(t *testing.T) {
	envs := map[string]config.EnvironmentConfig{
		"local":   {Type: "local"},
		"sandbox": {Type: "openshell", Gateway: "https://gw.example.com"},
		"cluster": {Type: "k8s", RedisURL: "redis://localhost"},
	}
	names := controller.EnvironmentNames(envs)

	if len(names) != 3 {
		t.Fatalf("expected 3 names, got %d: %v", len(names), names)
	}
	if names[0] != "local" {
		t.Errorf("expected 'local' first, got %q", names[0])
	}
}

func TestEnvironmentNames_OnlyLocal(t *testing.T) {
	envs := map[string]config.EnvironmentConfig{
		"local": {Type: "local"},
	}
	names := controller.EnvironmentNames(envs)
	if len(names) != 1 || names[0] != "local" {
		t.Errorf("expected ['local'], got %v", names)
	}
}

func TestEnvironmentNames_Empty(t *testing.T) {
	names := controller.EnvironmentNames(nil)
	if len(names) != 0 {
		t.Errorf("expected empty, got %v", names)
	}
}

// --- Launch spec tests ---

type fakeHarness struct {
	name string
	cmd  *exec.Cmd
	otel string
}

func (h *fakeHarness) Name() string                                   { return h.name }
func (h *fakeHarness) SpawnCommand(dir, model, mode string) *exec.Cmd { return h.cmd }
func (h *fakeHarness) OTELEnv(endpoint string) string                 { return h.otel }

func TestBuildLaunchSpec_Basic(t *testing.T) {
	harness := &fakeHarness{
		name: "claude",
		cmd:  exec.Command("claude", "--model", "opus"),
		otel: "OTEL_ENABLED=1",
	}

	spec := controller.BuildLaunchSpec(harness, controller.LaunchRequest{
		Dir:   "/tmp/project",
		Model: "opus",
		Mode:  "default",
		Shell: "/bin/zsh",
	})

	if spec.Provider != "claude" {
		t.Errorf("Provider = %q, want claude", spec.Provider)
	}
	if spec.Dir != "/tmp/project" {
		t.Errorf("Dir = %q, want /tmp/project", spec.Dir)
	}
	if spec.Cmd == nil {
		t.Fatal("Cmd should not be nil")
	}
	if spec.Shell != "/bin/zsh" {
		t.Errorf("Shell = %q, want /bin/zsh", spec.Shell)
	}
}

func TestBuildLaunchSpec_WithOTEL(t *testing.T) {
	harness := &fakeHarness{
		name: "claude",
		cmd:  exec.Command("claude"),
		otel: "CLAUDE_OTEL=1",
	}

	spec := controller.BuildLaunchSpec(harness, controller.LaunchRequest{
		Dir:          "/tmp",
		OTELEnabled:  true,
		OTELEndpoint: "http://localhost:4318",
	})

	if spec.EnvPrefix != "CLAUDE_OTEL=1" {
		t.Errorf("EnvPrefix = %q, want CLAUDE_OTEL=1", spec.EnvPrefix)
	}
}

func TestBuildLaunchSpec_NilHarness(t *testing.T) {
	spec := controller.BuildLaunchSpec(nil, controller.LaunchRequest{Dir: "/tmp"})
	if spec.Cmd != nil {
		t.Error("expected nil Cmd for nil harness")
	}
}

// modeHarness is a harness that has the modes it lists and no other.
type modeHarness struct {
	fakeHarness
	modes []string
}

func (h *modeHarness) ModeArgs(mode string) ([]string, error) {
	for _, m := range h.modes {
		if m == mode {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("no mode %q", mode)
}

// A launch asks the harness whether it can start in the mode: one it does not have is refused, with nothing
// built to run. A harness that says nothing about modes is launched as before.
func TestCheckedLaunchSpec(t *testing.T) {
	h := &modeHarness{fakeHarness: fakeHarness{name: "claude", cmd: exec.Command("claude")}, modes: []string{"", "plan"}}
	if spec, err := controller.CheckedLaunchSpec(h, controller.LaunchRequest{Dir: "/tmp", Mode: "plan"}); err != nil || spec.Cmd == nil {
		t.Errorf("a mode it has: %+v %v", spec, err)
	}
	if spec, err := controller.CheckedLaunchSpec(h, controller.LaunchRequest{Dir: "/tmp", Mode: "auto"}); err == nil || spec.Cmd != nil || !strings.Contains(err.Error(), "auto") {
		t.Errorf("a mode it does not have: %+v %v", spec, err)
	}
	plain := &fakeHarness{name: "other", cmd: exec.Command("other")}
	if spec, err := controller.CheckedLaunchSpec(plain, controller.LaunchRequest{Dir: "/tmp", Mode: "anything"}); err != nil || spec.Cmd == nil {
		t.Errorf("a harness with no modes of its own: %+v %v", spec, err)
	}
}

// A runtime this function does not carry out is refused, and nothing is started. It used to treat anything
// that was not "container" as the host, so a launch asked for a remote sandbox ran on the owner's machine,
// with the owner's permission mode.
func TestExecuteLocalLaunch_RefusesARuntimeItCannotCarryOut(t *testing.T) {
	dir := t.TempDir()
	for _, runtime := range []string{"remote", "k8s", "nonsense"} {
		marker := filepath.Join(dir, runtime)
		spec := controller.LaunchSpec{
			Provider: "claude", Dir: dir, Runtime: runtime, SessionManager: "tmux",
			Cmd: exec.Command("touch", marker), // #nosec G204 -- a marker in this test's temp dir
		}
		got, err := controller.ExecuteLocalLaunch(spec)
		if err == nil || !strings.Contains(err.Error(), runtime) {
			t.Errorf("%s: %+v %v", runtime, got, err)
		}
		time.Sleep(50 * time.Millisecond)
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Errorf("%s: the command ran anyway", runtime)
		}
	}
	// The runtimes it does carry out are unchanged: empty and "local" are the host.
	for _, runtime := range []string{"", "local"} {
		marker := filepath.Join(dir, "ran-"+runtime)
		spec := controller.LaunchSpec{
			Provider: "claude", Dir: dir, Runtime: runtime, SessionManager: "here",
			Cmd: exec.Command("touch", marker), // #nosec G204 -- a marker in this test's temp dir
		}
		if _, err := controller.ExecuteLocalLaunch(spec); err != nil && strings.Contains(err.Error(), "runtime") {
			t.Errorf("%q was refused as a runtime: %v", runtime, err)
		}
	}
}
