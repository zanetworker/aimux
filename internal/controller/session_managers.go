package controller

import (
	"errors"
	"fmt"
)

// ErrSessionManager: the session manager asked for cannot do what else was asked.
var ErrSessionManager = errors.New("session manager")

// SessionManagers is where a frontend offers to start a session, the default first. A pane of the iTerm2 window
// in front ("iterm") is accepted by `aimux spawn --session iterm` and not offered here yet: the TUI attaches to
// what it starts by its tmux session, which a pane does not have. "here" is the command line's too: a frontend
// has no terminal of its own to give away.
func SessionManagers() []string { return []string{"tmux"} }

// CheckSessionManager refuses, before anything starts, a session manager that cannot do what was asked beside
// it. A pane has no tmux session to wait on, and the container and remote runtimes start in their own way,
// whatever the session manager says.
func CheckSessionManager(manager, runtime string, wait bool) error {
	if manager == "" || manager == "tmux" {
		return nil
	}
	if runtime != "" && runtime != "local" {
		return fmt.Errorf("%w %q starts a session on this machine, and the runtime asked for is %s", ErrSessionManager, manager, runtime)
	}
	if wait {
		if manager == "here" {
			return fmt.Errorf("%w %q runs the session in this terminal, so there is nothing to wait on", ErrSessionManager, manager)
		}
		return fmt.Errorf("%w %q cannot be waited on: --wait follows a tmux session", ErrSessionManager, manager)
	}
	return nil
}

// DefaultSessionManager is where `aimux spawn` starts a session when nothing says: in the terminal it was typed
// in ("here"), as the agent itself would, when a person is at a terminal and asked for nothing a script reads
// (an answer as JSON, a wait, a delivery); otherwise a tmux session, which a script can follow.
func DefaultSessionManager(terminal, scripted bool) string {
	if terminal && !scripted {
		return "here"
	}
	return "tmux"
}
