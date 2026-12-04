package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/remoteapp"
	"github.com/zanetworker/aimux/internal/sandboxattach"
	"github.com/zanetworker/aimux/internal/sandboxlaunch"
	"github.com/zanetworker/aimux/internal/toolgateway"
)

// runAttach runs the command that attaches this terminal to a sandbox session until it ends, or until a signal on
// stop asks it to; tests replace it.
var runAttach = func(argv []string, stop <-chan os.Signal) error {
	cmd := exec.Command(argv[0], argv[1:]...) // #nosec G204 -- openshell, with arguments aimux built
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-stop:
		_ = cmd.Process.Signal(syscall.SIGTERM)
		err := <-done
		restoreTerminal()
		return err
	}
}

// restoreTerminal puts this terminal back in its usual mode, which a stopped openshell may have left raw.
func restoreTerminal() {
	if !term.IsTerminal(int(os.Stdin.Fd())) { // #nosec G115 -- a file descriptor
		return
	}
	stty := exec.Command("stty", "sane") // #nosec G204 -- a fixed command
	stty.Stdin = os.Stdin
	_ = stty.Run()
}

// cleanupLimit bounds ending a session: the pass and the sandbox, after the session or a signal.
const cleanupLimit = 30 * time.Second

// planSandboxSession plans a session of sandbox profile m: the entrance's address from the settings, the profile
// compiled against the tool gateway's snapshot, a fresh sandbox name and session id, and the harness's flags
// with harnessArgs (its permission flags; anything else is refused). Nothing is made.
func planSandboxSession(home string, m profile.Manifest, harnessArgs []string) (sandboxattach.Attach, error) {
	gw, err := remoteapp.NewEntranceSetting(home).CompileAddr()
	if err != nil {
		return sandboxattach.Attach{}, err
	}
	if gw.EntrancePort == 0 {
		return sandboxattach.Attach{}, sandboxattach.ErrEntranceOff
	}
	snap, _, err := toolgateway.NewStore(home).Reload()
	if err != nil {
		return sandboxattach.Attach{}, err
	}
	c, err := profile.CompileAt(m, snap, gw)
	if err != nil {
		return sandboxattach.Attach{}, fmt.Errorf("compile %s: %w", m.Name, err)
	}
	return sandboxattach.Plan(m, c, gw.EntrancePort, uuid.NewString, harnessArgs...)
}

// runSandboxSession starts the planned session in its sandbox, with this terminal attached, and stays its parent
// while it runs: aimux renews the session's pass, and ends the pass and deletes the sandbox when the session
// ends, when this terminal closes, on a stop, or when the process that started this one is gone.
func runSandboxSession(ctx context.Context, home string, a sandboxattach.Attach, errOut io.Writer) error {
	name := a.Profile
	run := sandboxlaunch.ExecRunner()
	policies := filepath.Join(home, ".aimux", "sandboxes")
	_, _ = fmt.Fprintf(errOut, "aimux: starting a %s sandbox...\n", name)
	// Ctrl-C, a closed terminal or a stop while the sandbox is being made cancels the start, which undoes itself.
	startCtx, stopStart := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	// So does the end of whatever started this one (a TUI whose pane runs it), which may send no hangup.
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	parentGone := watchParent(watchCtx, os.Getppid, parentEvery)
	go func() {
		select {
		case <-parentGone:
			stopStart()
		case <-startCtx.Done():
		}
	}()
	h, err := sandboxattach.Start(startCtx, a, sandboxattach.Deps{
		Run:       run,
		Leases:    modelproxy.LeaseClient{Socket: filepath.Join(home, ".aimux", "model-proxy.sock")},
		PolicyDir: policies,
		// Claude Code owns the terminal; a renewal problem goes to the debug log, not over its screen.
		OnRenewError: func(err error) { debuglog.Log("sandbox %s: renewing the pass: %v", a.Sandbox, err) },
	})
	// A closed terminal or a stop is caught from here on, before the start's own catch is let go, so none is lost
	// between the two.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(stop)
	stopStart()
	if err != nil {
		return err
	}
	// While attached, the terminal's keys are Claude Code's (Ctrl-C included). A closed terminal or a stop ends
	// Claude Code, and aimux stays to end the pass and delete the sandbox.
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP)
	defer signal.Reset(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP)
	go func() {
		select {
		case <-parentGone:
			select {
			case stop <- syscall.SIGHUP: // as a closed terminal
			default: // a stop is already waiting
			}
		case <-watchCtx.Done():
		}
	}()
	runErr := runAttach(h.Argv(), stop)
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupLimit)
	defer cancel()
	if closeErr := h.Close(cleanupCtx); closeErr != nil {
		return errors.Join(runErr, fmt.Errorf("ending session %s (its pass, or sandbox %s, may still exist): %w", a.Session, h.Sandbox, closeErr))
	}
	_, _ = fmt.Fprintf(errOut, "aimux: session %s ended; its pass is ended and sandbox %s deleted\n", a.Session, h.Sandbox)
	return runErr
}

// parentEvery is how often a sandbox session checks that the process that started it is still there.
const parentEvery = time.Second

// watchParent returns a channel closed once ppid reports another parent than at the start, which is what
// happens to a process whose parent has died (it is re-parented). Nothing is reported after ctx ends.
func watchParent(ctx context.Context, ppid func() int, every time.Duration) <-chan struct{} {
	gone := make(chan struct{})
	first := ppid()
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if ppid() != first {
					close(gone)
					return
				}
			}
		}
	}()
	return gone
}

// SandboxEntranceOn reports whether the settings turn the model proxy's sandbox entrance on (the TUI refuses a
// sandbox without a profile then).
func SandboxEntranceOn(home string) bool {
	gw, err := remoteapp.NewEntranceSetting(home).CompileAddr()
	return err == nil && gw.EntrancePort != 0
}

// sandboxSpawnFlags are the spawn flags a sandbox session cannot honour yet: the profile chooses the model, the
// folder is not copied in yet, and the session starts in this terminal through the entrance.
var sandboxSpawnFlags = []string{"model", "prompt", "dir", "session", "runtime", "environment", "execution", "shell",
	"otel", "wait", "deliver"}

// spawnSandbox starts a session of sandbox profile m from aimux spawn: what the flags ask that it cannot honour
// is refused by name, a provider must be the one its harness runs as, and --mode becomes the harness's own
// permission flags. With dryRun it says what would start and makes nothing.
func spawnSandbox(cmd *cobra.Command, m profile.Manifest, providerName, mode string, dryRun bool) error {
	for _, f := range sandboxSpawnFlags {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("profile %s runs in a sandbox, which does not take --%s yet", m.Name, f)
		}
	}
	if !dryRun {
		// The session is this terminal: it prints no result and cannot run without one. Refused before anything
		// is made (a sandbox, a pass).
		if jsonOutput {
			return fmt.Errorf("profile %s starts a session attached to this terminal: --json works only with --dry-run", m.Name)
		}
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) { // #nosec G115 -- a file descriptor
			return fmt.Errorf("profile %s starts a session attached to a terminal, and this has none", m.Name)
		}
	}
	harness := m.Harness
	if harness == "" {
		harness = harnessconfig.Hosts()[0].Name() // as sandboxattach.Plan picks it
	}
	host, ok := harnessconfig.HostFor(harness)
	if !ok {
		return fmt.Errorf("profile %s: no harness %s", m.Name, harness)
	}
	if providerName != "" && providerName != host.Provider() {
		return fmt.Errorf("profile %s starts %s (provider %s), not %s", m.Name, harness, host.Provider(), providerName)
	}
	if !controller.SandboxProviderFits(m) {
		return fmt.Errorf("profile %s names provider %s, and a sandbox session runs %s (provider %s)", m.Name, m.Model.Provider, harness, host.Provider())
	}
	var harnessArgs []string
	if mode != "" {
		args, err := provider.ModeArgsFor(host.Provider(), mode) // the harness's own words: no other's alias
		if err != nil {
			return err
		}
		harnessArgs = args
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find the home directory: %w", err)
	}
	a, err := planSandboxSession(home, m, harnessArgs)
	if err != nil {
		return err
	}
	if dryRun {
		if jsonOutput {
			b, _ := json.MarshalIndent(map[string]any{"dry_run": true, "provider": host.Provider(), "runs": "sandbox", "profile": a.Profile,
				"profile_digest": m.Digest(), "harness": harness, "sandbox": a.Sandbox,
				"session_id": a.Session, "extra_args": a.ClaudeArgs}, "", "  ")
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(b))
			return nil
		}
		quoted := make([]string, len(a.ClaudeArgs))
		for i, arg := range a.ClaudeArgs {
			quoted[i] = strconv.Quote(arg) // an empty value stays visible
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "would start profile %s (%s) in sandbox %s, session %s, with arguments: %s\n",
			a.Profile, harness, a.Sandbox, a.Session, strings.Join(quoted, " "))
		return nil
	}
	return runSandboxSession(cmd.Context(), home, a, cmd.ErrOrStderr())
}
