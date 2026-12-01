package spawn

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/jump"
	"github.com/zanetworker/aimux/internal/runtime"
)

// LaunchOpts carries all axes needed to launch an agent session.
// Zero values for new fields default to safe values:
// Runtime="local", Execution="local", Shell=$SHELL, SessionManager="tmux".
type LaunchOpts struct {
	HarnessWrapper string // absolute aimux executable for a host launch prepared in the destination shell
	Provider       string        // which agent: claude, codex
	Dir            string        // working directory
	Model          string        // model override
	Mode           string        // permission mode
	Prompt         string        // initial prompt
	Runtime        string        // "local" or "container"
	Execution      string        // "local" or "hybrid"
	Shell          string        // e.g. "/bin/zsh"
	SessionManager string        // "tmux" or "iterm"
	OTELEnabled    bool          // whether to inject OTEL env vars
	OTELEndpoint   string        // for building env prefix
	ContainerOpts  ContainerOpts // container engine/image if Runtime == "container"
	// Profile is the profile the session starts from, empty for none; ExtraArgs are the harness flags it adds.
	Profile   string
	ExtraArgs []string
}

// ErrNoTerminal: a session manager that gives the agent no terminal was asked for.
var ErrNoTerminal = errors.New("spawn: no session manager of that name any more")

// Launch runs a pre-built exec.Cmd in the specified session manager
// (tmux or iTerm2). The provider name and directory are used to derive
// the tmux session name. The shell parameter specifies the login shell
// to use (e.g., "/bin/zsh"); use config.ResolveShell().
// The envPrefix is prepended to the command (e.g., OTEL env vars).
func Launch(cmd *exec.Cmd, providerName, dir, sessionMgr, shell, envPrefix string) error {
	if cmd == nil {
		return fmt.Errorf("spawn: nil command")
	}

	if sessionMgr == "" {
		sessionMgr = "tmux"
	}

	switch sessionMgr {
	case "tmux":
		return launchTmux(cmd, providerName, dir, shell, envPrefix)
	case "iterm":
		return launchITerm(cmd, dir, shell, envPrefix)
	case "direct":
		return fmt.Errorf("%w: \"direct\" started the agent with nothing to type to it or read its answer; use \"here\", \"tmux\" or \"iterm\"", ErrNoTerminal)
	default:
		return fmt.Errorf("spawn: unsupported session manager %q (want \"tmux\" or \"iterm\")", sessionMgr)
	}
}

// LaunchInContainer creates a container, then launches the agent inside it
// via tmux. The container runs `sleep infinity` and the agent command is
// executed inside it via `podman exec`. The tmux session wraps the podman
// exec so the user can attach/detach normally.
//
// Flow: podman create → podman start → tmux new-session "podman exec ... agent"
func LaunchInContainer(cmd *exec.Cmd, providerName, dir, shell, envPrefix string, opts ContainerOpts) error {
	if cmd == nil {
		return fmt.Errorf("spawn: nil command")
	}

	engine := opts.Engine
	if engine == "" {
		engine = "podman"
	}
	if _, err := exec.LookPath(engine); err != nil {
		return fmt.Errorf("spawn: %s not found in PATH (required for container runtime)", engine)
	}

	name := ContainerName(providerName, dir)
	backend := runtime.NewPodmanBackend(opts.Engine)
	c := runtime.NewContainer(name, backend)

	env := parseEnvPrefix(envPrefix)

	image := opts.Image
	if image == "" {
		image = "fedora:41"
	}
	if err := c.Create(runtime.CreateOpts{
		WorkDir: dir,
		Image:   image,
		Env:     env,
	}); err != nil {
		return fmt.Errorf("spawn: container create: %w", err)
	}

	// Build the agent command to run inside the container
	var cmdParts []string
	cmdParts = append(cmdParts, filepath.Base(cmd.Args[0]))
	for _, arg := range cmd.Args[1:] {
		cmdParts = append(cmdParts, shellQuote(arg))
	}
	innerCmd := strings.Join(cmdParts, " ")

	// Wrap in tmux: the tmux session runs "podman exec -it <name> <shell> -lc <agent>"
	execCmd := fmt.Sprintf("%s exec -it %s %s -lc %s",
		engine, shellQuote(name), shell, shellQuote(innerCmd))

	sessionName := TmuxSessionName(providerName, dir)
	if exec.Command("tmux", "has-session", "-t", sessionName).Run() == nil { // #nosec G204
		_ = exec.Command("tmux", "kill-session", "-t", sessionName).Run() // #nosec G204
	}

	tmuxArgs := []string{"new-session", "-d", "-s", sessionName, "-c", dir,
		"--", shell, "-lc", execCmd}
	tmuxCmd := exec.Command("tmux", tmuxArgs...) // #nosec G204
	if err := tmuxCmd.Run(); err != nil {
		return fmt.Errorf("spawn: failed to create tmux session for container %q: %w", name, err)
	}
	return nil
}

// LaunchResult carries information about a successfully launched session.
type LaunchResult struct {
	TmuxSession   string `json:"tmux_session,omitempty"`
	PID           int    `json:"pid,omitempty"`
	SandboxName   string `json:"sandbox_name,omitempty"`
	OTELSessionID string `json:"otel_session_id,omitempty"`
}

// ContainerOpts configures container-based agent launch.
type ContainerOpts struct {
	Engine string // "podman" or "docker", defaults to "podman"
	Image  string // container image, defaults to "fedora:41"
}

// ContainerName returns the container name for a given provider and directory.
func ContainerName(provider, dir string) string {
	base := filepath.Base(dir)
	base = strings.ReplaceAll(base, " ", "-")
	return fmt.Sprintf("aimux-%s-%s", provider, base)
}

func parseEnvPrefix(envPrefix string) map[string]string {
	env := make(map[string]string)
	for _, part := range strings.Fields(envPrefix) {
		if k, v, ok := strings.Cut(part, "="); ok {
			env[k] = v
		}
	}
	return env
}

// launchTmux creates a new tmux session running the command.
func launchTmux(cmd *exec.Cmd, providerName, dir, shell, envPrefix string) error {
	if _, err := exec.LookPath("tmux"); err != nil {
		return fmt.Errorf("spawn: tmux not found in PATH: %w", err)
	}

	sessionName := TmuxSessionName(providerName, dir)

	// If session already exists, kill it first (user is re-launching)
	if exec.Command("tmux", "has-session", "-t", sessionName).Run() == nil { // #nosec G204
		if err := exec.Command("tmux", "kill-session", "-t", sessionName).Run(); err != nil { // #nosec G204
			debuglog.Log("failed to kill existing tmux session %q: %v", sessionName, err)
		}
	}

	// Run through a login shell with RC file sourced so shell functions
	// and env vars are available. Use Args[0] (the command name) instead of
	// Path (absolute binary path) so shell functions take precedence over
	// the raw binary.
	var cmdParts []string
	cmdParts = append(cmdParts, filepath.Base(cmd.Args[0]))
	for _, arg := range cmd.Args[1:] {
		cmdParts = append(cmdParts, shellQuote(arg))
	}
	innerCmd := strings.Join(cmdParts, " ")
	shellCmd := config.ShellRCPrefix(shell) + envPrefix + innerCmd

	args := []string{"new-session", "-d", "-s", sessionName, "-c", dir,
		"--", shell, "-lc", shellCmd}

	tmuxCmd := exec.Command("tmux", args...) // #nosec G204
	if err := tmuxCmd.Run(); err != nil {
		return fmt.Errorf("spawn: failed to create tmux session %q: %w", sessionName, err)
	}
	return nil
}

// HereArgv is the command that runs the agent in the terminal aimux was started from: the login shell with one
// script, as the tmux launch runs it (the shell's own setup, then what the launch asked for, then the agent
// with every argument quoted).
func HereArgv(cmd *exec.Cmd, shell, envPrefix string) []string {
	parts := []string{filepath.Base(cmd.Args[0])}
	for _, arg := range cmd.Args[1:] {
		parts = append(parts, shellQuote(arg))
	}
	return []string{shell, "-lc", config.ShellRCPrefix(shell) + envPrefix + strings.Join(parts, " ")}
}

// LaunchHere replaces the calling process with the agent, in dir, in its terminal: the session behaves as if
// the agent had been typed there. It returns only when it could not start. It is not one of Launch's session
// managers on purpose: only a command a person typed may give its own process away, never a server that was
// asked to over an API.
func LaunchHere(cmd *exec.Cmd, dir, shell, envPrefix string) error {
	if cmd == nil {
		return fmt.Errorf("spawn: nil command")
	}
	path, err := exec.LookPath(shell)
	if err == nil {
		path, err = filepath.Abs(path) // before the folder changes under a relative path
	}
	if err != nil {
		return fmt.Errorf("spawn: shell %q: %w", shell, err)
	}
	if err := os.Chdir(dir); err != nil {
		return fmt.Errorf("spawn: %w", err)
	}
	return fmt.Errorf("spawn: start in this terminal: %w", syscall.Exec(path, HereArgv(cmd, shell, envPrefix), os.Environ())) // #nosec G204 -- the owner's shell and the agent's command
}

// iTermCommand is what an iTerm2 pane runs for cmd in dir: the login shell, given one script. The pane's command
// is started as a program, not read by a shell, so the cd, the settings in envPrefix and the agent's arguments
// are one quoted script for the shell named first. Every argument is quoted: one with a space stays one, and an
// empty one is not lost.
func iTermCommand(cmd *exec.Cmd, dir, shell, envPrefix string) string {
	parts := []string{filepath.Base(cmd.Args[0])}
	for _, arg := range cmd.Args[1:] {
		parts = append(parts, shellQuote(arg))
	}
	script := "cd " + shellQuote(dir) + " && " + config.ShellRCPrefix(shell) + envPrefix + strings.Join(parts, " ")
	return shell + " -lc " + shellQuote(script)
}

// launchITerm opens an iTerm2 split pane running the command.
func launchITerm(cmd *exec.Cmd, dir, shell, envPrefix string) error {
	if !jump.IsITerm2() {
		return fmt.Errorf("spawn: iTerm2 runtime requested but terminal is not iTerm2")
	}

	if err := jump.ITerm2SplitPane(iTermCommand(cmd, dir, shell, envPrefix)); err != nil {
		return fmt.Errorf("spawn: failed to create iTerm2 split pane: %w", err)
	}
	return nil
}

// shellQuote wraps a string in single quotes for shell safety.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// TmuxSessionName returns the tmux session name for a given provider and directory.
// Format: aimux-<provider>-<basename(dir)> with spaces replaced by hyphens.
func TmuxSessionName(provider, dir string) string {
	base := filepath.Base(dir)
	base = strings.ReplaceAll(base, " ", "-")
	return fmt.Sprintf("aimux-%s-%s", provider, base)
}

// ListAimuxTmuxSessions returns the names of all tmux sessions with the
// "aimux-" prefix. Returns nil (not an error) when tmux is not installed
// or no sessions exist.
func ListAimuxTmuxSessions() []string {
	out, err := exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output() // #nosec G204
	if err != nil {
		return nil
	}
	var sessions []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(line, "aimux-") {
			sessions = append(sessions, line)
		}
	}
	return sessions
}

// KillTmuxSession kills a single tmux session by name. No-op if the session
// doesn't exist.
func KillTmuxSession(name string) {
	_ = exec.Command("tmux", "kill-session", "-t", name).Run() // #nosec G204
}

// CleanupOrphanedSessions kills aimux tmux sessions whose agent process is
// no longer running. liveSessions is the set of tmux session names with a
// known live agent. Any aimux-* session not in that set is killed.
func CleanupOrphanedSessions(liveSessions map[string]bool) int {
	killed := 0
	for _, name := range ListAimuxTmuxSessions() {
		if liveSessions[name] {
			continue
		}
		KillTmuxSession(name)
		killed++
	}
	return killed
}
