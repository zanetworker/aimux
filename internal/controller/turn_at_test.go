package controller

import (
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/trace"
)

// A call in the ledger is found in the trace by time: it belongs to the last turn that began at or before it.
func TestTurnAt(t *testing.T) {
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
	turns := []trace.Turn{{Number: 1, Timestamp: at(0)}, {Number: 2, Timestamp: at(10)}, {Number: 3}, {Number: 4, Timestamp: at(30)}}
	for name, tc := range map[string]struct {
		when time.Time
		want int
	}{
		"inside the first turn":       {at(5), 0},
		"at the start of the second":  {at(10), 1},
		"between the second and last": {at(20), 1}, // the turn with no time is passed over, not chosen
		"after the last":              {at(90), 3},
		"before anything":             {at(-5), 0},
	} {
		if got := TurnAt(turns, tc.when); got != tc.want {
			t.Errorf("%s: turn index %d, want %d", name, got, tc.want)
		}
	}
	if got := TurnAt(nil, at(0)); got != -1 {
		t.Errorf("no turns: %d", got)
	}
	if got := TurnAt([]trace.Turn{{Number: 1}, {Number: 2}}, at(0)); got != 0 {
		t.Errorf("turns with no times: %d, want the first", got)
	}
}

// A call of one turn is never given to the next: a later prompt, however long its turn runs, starts after it.
func TestTurnAt_ALaterTurnDoesNotTakeAnEarlierCall(t *testing.T) {
	base := time.Date(2026, 11, 28, 19, 0, 0, 0, time.UTC)
	turns := []trace.Turn{
		{Number: 1, Timestamp: base, EndTime: base.Add(30 * time.Second)},
		{Number: 2, Timestamp: base.Add(50 * time.Second), EndTime: base.Add(10 * time.Minute)},
	}
	if got := TurnAt(turns, base.Add(20*time.Second)); turns[got].Number != 1 {
		t.Errorf("a call 20 s into the first turn: turn %d", turns[got].Number)
	}
	// Between the two, after the first has ended: still the first, the last that had begun.
	if got := TurnAt(turns, base.Add(40*time.Second)); turns[got].Number != 1 {
		t.Errorf("a call between the turns: turn %d", turns[got].Number)
	}
	if got := TurnAt(turns, base.Add(50*time.Second)); turns[got].Number != 2 {
		t.Errorf("a call at the second turn's stamp: turn %d", turns[got].Number)
	}
}
