package views

import "testing"

// Closing a pane clears its permission badge, so the next session's pane does not show the last one's mode.
func TestSessionView_CloseClearsPermMode(t *testing.T) {
	sv := NewSessionView()
	sv.SetPermMode("bypass")
	sv.Close()
	if sv.PermMode() != "" {
		t.Errorf("mode after close %q", sv.PermMode())
	}
}
