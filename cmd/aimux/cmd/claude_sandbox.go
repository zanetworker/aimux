package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/term"

	"github.com/zanetworker/aimux/internal/debuglog"
	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/profile"
	"github.com/zanetworker/aimux/internal/remoteapp"
	"github.com/zanetworker/aimux/internal/sandboxattach"
	"github.com/zanetworker/aimux/internal/sandboxlaunch"
	"github.com/zanetworker/aimux/internal/toolgateway"
)

// takeProfileArg takes aimux's --profile (or --profile=) out of a harness command line, leaving every other
// argument as it was. Naming it twice, or with no name, is an error.
func takeProfileArg(args []string) (name string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" { // what follows is the harness's own, --profile included
			rest = append(rest, args[i:]...)
			break
		}
		var value string
		switch {
		case a == "--profile":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return "", nil, errors.New("--profile needs a profile name (aimux profile list)")
			}
			value = args[i+1]
			i++
		case strings.HasPrefix(a, "--profile="):
			value = strings.TrimPrefix(a, "--profile=")
		default:
			rest = append(rest, a)
			continue
		}
		if value == "" {
			return "", nil, errors.New("--profile needs a profile name (aimux profile list)")
		}
		if name != "" {
			return "", nil, errors.New("--profile is given twice")
		}
		name = value
	}
	return name, rest, nil
}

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

// claudeInSandbox starts Claude Code in a fresh sandbox of profile name, with this terminal attached, and stays
// its parent while it runs: aimux renews the session's pass, and ends the pass and deletes the sandbox when the
// session ends. Arguments for Claude Code beside the profile are not taken yet.
func claudeInSandbox(ctx context.Context, home string, host harnessconfig.Host, name string, rest []string, errOut io.Writer) error {
	user, loadErr := profile.LoadDir(profileDir()) // a bad file hides only itself
	m, err := profile.Resolve(name, user)
	if err != nil {
		if loadErr != nil {
			return fmt.Errorf("%w (some profile files did not load: %v)", err, loadErr)
		}
		return err
	}
	if m.Runs == "host" {
		return fmt.Errorf("profile %s runs on this machine: start it with aimux spawn --profile %s", name, name)
	}
	// Before anything is made: only the harness's permission flags are taken (Plan passes them on).
	if ts, ok := host.(harnessconfig.TerminalStarter); !ok {
		return fmt.Errorf("%s cannot start a session in a sandbox", host.Name())
	} else if _, other, err := ts.TerminalPermission(rest); err != nil {
		return err
	} else if len(other) > 0 {
		return sandboxattach.RefuseArgs(host.Name(), other)
	}
	gw, err := remoteapp.NewEntranceSetting(home).CompileAddr()
	if err != nil {
		return err
	}
	if gw.EntrancePort == 0 {
		return sandboxattach.ErrEntranceOff
	}
	snap, _, err := toolgateway.NewStore(home).Reload()
	if err != nil {
		return err
	}
	c, err := profile.CompileAt(m, snap, gw)
	if err != nil {
		return fmt.Errorf("compile %s: %w", name, err)
	}
	a, err := sandboxattach.Plan(m, c, gw.EntrancePort, uuid.NewString, rest...)
	if err != nil {
		return err
	}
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
