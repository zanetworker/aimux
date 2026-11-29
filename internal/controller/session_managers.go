package controller

import (
	"errors"
	"fmt"
)

// ErrSessionManager: the session manager asked for cannot do what else was asked.
var ErrSessionManager = errors.New("session manager")

// SessionManagers is where a frontend offers to start a session, the default first. A pane of the iTerm2 window
// in front ("iterm") is accepted by `aimux spawn --session iterm` and not offered here yet: the TUI attaches to
// what it starts by its tmux session, which a pane does not have.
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
		return fmt.Errorf("%w %q cannot be waited on: --wait follows a tmux session", ErrSessionManager, manager)
	}
	return nil
}
