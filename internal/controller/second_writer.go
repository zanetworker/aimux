package controller

import (
	"time"

	"github.com/zanetworker/aimux/internal/agent"
)

// ActiveWindow: a session written to more recently than this is probably open in a terminal that live discovery
// could not identify, so a resume would put a second process on its transcript.
const ActiveWindow = 2 * time.Minute

// LiveHolder is the live process on this machine that holds the session, if one does: resuming it would start a
// second writer on the same transcript, so a frontend focuses that process (or refuses) instead. Remote rows are
// not holders here: their transcript is not this machine's.
func LiveHolder(agents []agent.Agent, sessionID string) (agent.Agent, bool) {
	if sessionID == "" {
		return agent.Agent{}, false
	}
	for _, a := range agents {
		if a.SessionID == sessionID && a.Location != "remote" {
			return a, true
		}
	}
	return agent.Agent{}, false
}

// RecentlyWritten says how long ago the session was last written when that is within ActiveWindow: the second
// half of the rule a resume follows when no live holder is found. No time known (the zero time, centuries
// before now) is not recent.
func RecentlyWritten(lastActive, now time.Time) (time.Duration, bool) {
	age := now.Sub(lastActive)
	return age, age < ActiveWindow
}
