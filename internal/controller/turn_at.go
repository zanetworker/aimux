package controller

import (
	"time"

	"github.com/zanetworker/aimux/internal/trace"
)

// TurnAt is the index of the turn a moment falls in: the last turn that began at or before it. A turn with no
// time is passed over. A moment before every turn is the first turn; no turns at all is -1. It is how a call in
// the ledger (the Timeline) is found in the conversation (the Trace): the two share a clock and nothing else,
// and a transcript stamps a turn at the second the model proxy sees its first call.
func TurnAt(turns []trace.Turn, at time.Time) int {
	if len(turns) == 0 {
		return -1
	}
	found := 0
	for i, turn := range turns {
		if !turn.Timestamp.IsZero() && !turn.Timestamp.After(at) {
			found = i
		}
	}
	return found
}
