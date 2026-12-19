package controller

import (
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
)

// A live local process holding the session is found, so a resume can focus it instead of starting a second
// writer on the same transcript; a remote row, another session or no id is not a holder.
func TestLiveHolder(t *testing.T) {
	const id = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10"
	agents := []agent.Agent{
		{PID: 1, SessionID: "22222222-3333-4444-8555-666666666666"},
		{PID: 2, SessionID: id, Location: "remote"},
		{PID: 3, SessionID: id},
	}
	if h, ok := LiveHolder(agents, id); !ok || h.PID != 3 {
		t.Errorf("holder = %+v, %v; want pid 3", h, ok)
	}
	if _, ok := LiveHolder(agents[:2], id); ok {
		t.Error("a remote row counted as a local holder")
	}
	if _, ok := LiveHolder(agents, "44444444-5555-4666-8777-888888888888"); ok {
		t.Error("a holder for a session nobody holds")
	}
	if _, ok := LiveHolder([]agent.Agent{{PID: 4}}, ""); ok {
		t.Error("an empty id matched a row with none")
	}
}

// A session written to within the active window is probably open somewhere discovery could not see; exactly at
// the window, or with no time known, it is not.
func TestRecentlyWritten(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	if age, ok := RecentlyWritten(now.Add(-30*time.Second), now); !ok || age != 30*time.Second {
		t.Errorf("30 s ago: %s, %v", age, ok)
	}
	if _, ok := RecentlyWritten(now.Add(-ActiveWindow), now); ok {
		t.Error("exactly at the window counted as recent")
	}
	if _, ok := RecentlyWritten(time.Time{}, now); ok {
		t.Error("no time counted as recent")
	}
	if _, ok := RecentlyWritten(now.Add(-time.Hour), now); ok {
		t.Error("an hour ago counted as recent")
	}
}
