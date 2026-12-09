package tui

import (
	"strings"
	"testing"
	"time"
)

// TestScreen_HelpFooterShowsHelpKeys: in the help view the bottom line names
// help's own keys, the same as the header's hint, not the agent list's.
func TestScreen_HelpFooterShowsHelpKeys(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("?")
	lines := strings.Split(h.screen(), "\n")
	if got, want := lines[len(lines)-1], " "+helpKeysHint; got != want {
		t.Fatalf("help footer = %q, want %q", got, want)
	}
	// The header draws "key:desc" as "key desc".
	if got, want := lines[5], " ❯ j/k scroll  Esc/q back  :quit"; got != want {
		t.Fatalf("help header hint = %q, want %q", got, want)
	}
}

// TestHelp_KeysDoWhatTheHintSays: q and Esc both leave help for the list,
// and the app keeps running, as the hint says.
func TestHelp_KeysDoWhatTheHintSays(t *testing.T) {
	for _, key := range []string{"q", "esc"} {
		t.Run(key, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			h.refresh(fixtureSessions(time.Now())...)
			h.press("?")
			if h.app.currentView != viewHelp {
				t.Fatalf("? opened view %d, want help", h.app.currentView)
			}
			h.press(key)
			if h.app.currentView != viewAgents {
				t.Fatalf("%s in help: view %d, want agents", key, h.app.currentView)
			}
		})
	}
}
