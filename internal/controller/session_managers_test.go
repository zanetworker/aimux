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
	}{{"", "", true}, {"tmux", "container", true}, {"iterm", "", false}, {"iterm", "local", false}} {
		if err := CheckSessionManager(ok.manager, ok.runtime, ok.wait); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []struct {
		manager, runtime string
		wait             bool
	}{{"iterm", "", true}, {"iterm", "container", false}, {"iterm", "remote", false}} {
		if err := CheckSessionManager(bad.manager, bad.runtime, bad.wait); !errors.Is(err, ErrSessionManager) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}
