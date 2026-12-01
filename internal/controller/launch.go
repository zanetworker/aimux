package controller

import (
	"errors"
	"fmt"
	"os/exec"
	"sort"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/spawn"
)

// Harness is the subset of Provider that the launch path needs.
// It represents the "brain" -- what agent to run and how to configure it.
// The name aligns with industry terminology: the harness is the component
// that calls the model, parses tool calls, and decides when to stop.
type Harness interface {
	Name() string
	SpawnCommand(dir, model, mode string) *exec.Cmd
	OTELEnv(endpoint string) string
}

// LaunchRequest captures all user-specified launch parameters.
// Frontends (TUI, Web, CLI) build this; the controller resolves it.
type LaunchRequest struct {
	HarnessWrapper string // the host launcher executable, if the destination shell should prepare this harness
	Dir            string
	Model          string
	Mode           string
	Prompt         string
	Shell          string
	SessionManager string
	OTELEnabled    bool
	OTELEndpoint   string
	Runtime        string
	ContainerOpts  spawn.ContainerOpts
	// ExtraArgs are flags added to the harness's command, before any prompt: what a profile adds (HostLaunch.Args).
	ExtraArgs []string
}

// LaunchSpec is the fully-resolved command ready for execution.
// The Environment (execution plane) can run this without knowing
// which harness produced it.
type LaunchSpec struct {
	Provider       string
	Cmd            *exec.Cmd
	Dir            string
	Shell          string
	SessionManager string
	EnvPrefix      string
	Runtime        string
	ContainerOpts  spawn.ContainerOpts
}

// LaunchResult carries information about a launched agent.
type LaunchResult struct {
	PID          int
	TmuxSession  string
	SandboxName  string
	OTELSessionID string
}

// BuildLaunchSpec resolves a LaunchRequest into a LaunchSpec using the harness.
// This is the single point where "brain config" (from the harness) meets
// "user intent" (from the request). The result is execution-plane-ready.
func BuildLaunchSpec(h Harness, req LaunchRequest) LaunchSpec {
	if h == nil {
		return LaunchSpec{Dir: req.Dir, Runtime: req.Runtime}
	}

	cmd := h.SpawnCommand(req.Dir, req.Model, req.Mode)
	if cmd != nil {
		cmd.Args = append(cmd.Args, req.ExtraArgs...)
	}

	if req.Prompt != "" && cmd != nil {
		switch h.Name() {
		case "codex":
			cmd.Args = append(cmd.Args, "--prompt", req.Prompt)
		default:
			cmd.Args = append(cmd.Args, req.Prompt)
		}
	}

	if cmd != nil && req.HarnessWrapper != "" && (req.Runtime == "" || req.Runtime == RuntimeLocal) {
		// The shell resolves its commands by name. Pass the exact build as an argument to env so
		// a pane with a different PATH cannot silently run a different aimux.
		cmd = exec.Command("env", append([]string{req.HarnessWrapper, h.Name()}, cmd.Args[1:]...)...) // #nosec G204 -- this aimux's own executable and the harness's arguments
	}

	envPrefix := ""
	if req.OTELEnabled && req.OTELEndpoint != "" {
		envPrefix = h.OTELEnv(req.OTELEndpoint)
	}

	shell := req.Shell
	if shell == "" {
		shell = "/bin/sh"
	}
	sessionMgr := req.SessionManager
	if sessionMgr == "" {
		sessionMgr = "tmux"
	}

	return LaunchSpec{
		Provider:       h.Name(),
		Cmd:            cmd,
		Dir:            req.Dir,
		Shell:          shell,
		SessionManager: sessionMgr,
		EnvPrefix:      envPrefix,
		Runtime:        req.Runtime,
		ContainerOpts:  req.ContainerOpts,
	}
}

// ModeMapper is a harness that says what a permission mode is for it; one that cannot start in a mode says so.
type ModeMapper interface {
	ModeArgs(mode string) ([]string, error)
}

// CheckedLaunchSpec is BuildLaunchSpec after asking the harness whether it can start in the mode asked for. A
// launch goes through this: a mode the harness does not have is refused, never started with no flag for it.
func CheckedLaunchSpec(h Harness, req LaunchRequest) (LaunchSpec, error) {
	if m, ok := h.(ModeMapper); ok {
		if _, err := m.ModeArgs(req.Mode); err != nil {
			return LaunchSpec{}, err
		}
	}
	return BuildLaunchSpec(h, req), nil
}

// The runtimes ExecuteLocalLaunch carries out itself. Anything else belongs to a caller that can reach it.
const (
	RuntimeLocal     = "local"
	RuntimeContainer = "container"
	RuntimeRemote    = "remote"
)

// ErrRuntimeNotLocal: the launch asked for a runtime this machine's own launcher does not carry out.
var ErrRuntimeNotLocal = errors.New("runtime not run from here")

// ExecuteLocalLaunch runs a resolved LaunchSpec in the local environment.
// This replaces the three duplicated launch paths in app.go, main.go (Web),
// and main.go (CLI).
func ExecuteLocalLaunch(spec LaunchSpec) (LaunchResult, error) {
	if spec.Cmd == nil {
		return LaunchResult{}, fmt.Errorf("no command to execute for provider %q", spec.Provider)
	}

	// A runtime this function does not carry out is refused. It used to treat anything that was not a
	// container as the host, so a launch asked for a remote sandbox ran on the owner's machine instead, under
	// the owner's permission mode. A caller that can reach the remote engine dispatches before calling this.
	switch spec.Runtime {
	case "", RuntimeLocal, RuntimeContainer:
	default:
		return LaunchResult{}, fmt.Errorf("%w: %q is not run from here", ErrRuntimeNotLocal, spec.Runtime)
	}

	if spec.Runtime == RuntimeContainer {
		if err := spawn.LaunchInContainer(spec.Cmd, spec.Provider, spec.Dir, spec.Shell, spec.EnvPrefix, spec.ContainerOpts); err != nil {
			return LaunchResult{}, fmt.Errorf("container launch: %w", err)
		}
	} else {
		if err := spawn.Launch(spec.Cmd, spec.Provider, spec.Dir, spec.SessionManager, spec.Shell, spec.EnvPrefix); err != nil {
			return LaunchResult{}, fmt.Errorf("launch: %w", err)
		}
	}

	// Only a tmux launch has a tmux session to name; a container launch is wrapped in one too.
	if spec.Runtime != RuntimeContainer && spec.SessionManager != "" && spec.SessionManager != "tmux" {
		return LaunchResult{}, nil
	}
	return LaunchResult{TmuxSession: spawn.TmuxSessionName(spec.Provider, spec.Dir)}, nil
}

// ExecuteHereLaunch hands the calling process's terminal to the agent of spec: the process is replaced, so it
// returns only when the agent could not start. It is for a command a person typed (`aimux spawn` at a terminal);
// a frontend that serves requests calls ExecuteLocalLaunch, which has no such session manager.
func ExecuteHereLaunch(spec LaunchSpec) error {
	if spec.Cmd == nil {
		return fmt.Errorf("no command to execute for provider %q", spec.Provider)
	}
	return spawn.LaunchHere(spec.Cmd, spec.Dir, spec.Shell, spec.EnvPrefix)
}

// ResolveLaunchRuntime maps an environment type to the runtime string
// used by the launch dispatch in app.go. This centralizes the mapping
// so both TUI and web frontends use the same logic.
func ResolveLaunchRuntime(env config.EnvironmentConfig) string {
	switch env.Type {
	case "openshell", "k8s":
		return "remote"
	default:
		return "local"
	}
}

// EnvironmentNames returns sorted environment names from a config map.
// "local" is always sorted first if present.
func EnvironmentNames(envs map[string]config.EnvironmentConfig) []string {
	if len(envs) == 0 {
		return nil
	}
	names := make([]string, 0, len(envs))
	for name := range envs {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if names[i] == "local" {
			return true
		}
		if names[j] == "local" {
			return false
		}
		return names[i] < names[j]
	})
	return names
}
