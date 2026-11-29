package controller

import (
	"errors"
	"slices"
	"testing"
)

func TestSessionManagers(t *testing.T) {
	if got := SessionManagers(); !slices.Equal(got, []string{"tmux"}) {
		t.Errorf("offered %v", got)
	}
}

// What a pane cannot do is refused before anything starts.
func TestCheckSessionManager(t *testing.T) {
	for _, ok := range []struct {
		manager, runtime string
		wait             bool
	}{{"", "", true}, {"tmux", "container", true}, {"iterm", "", false}, {"iterm", "local", false}, {"here", "", false}} {
		if err := CheckSessionManager(ok.manager, ok.runtime, ok.wait); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []struct {
		manager, runtime string
		wait             bool
	}{{"iterm", "", true}, {"iterm", "container", false}, {"iterm", "remote", false}, {"here", "", true}, {"here", "container", false}} {
		if err := CheckSessionManager(bad.manager, bad.runtime, bad.wait); !errors.Is(err, ErrSessionManager) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// A person at a terminal gets the session where they typed; anything a script reads gets a tmux session.
func TestDefaultSessionManager(t *testing.T) {
	for _, tc := range []struct {
		terminal, scripted bool
		want               string
	}{{true, false, "here"}, {true, true, "tmux"}, {false, false, "tmux"}, {false, true, "tmux"}} {
		if got := DefaultSessionManager(tc.terminal, tc.scripted); got != tc.want {
			t.Errorf("terminal %v, scripted %v: %q, want %q", tc.terminal, tc.scripted, got, tc.want)
		}
	}
}
