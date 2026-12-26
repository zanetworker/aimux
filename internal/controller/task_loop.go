package controller

import (
	"context"
	"errors"
)

// TaskLoop runs task steps (a fix or a review each) one after another until nothing waits, for aimux tasks start
// --all. Step runs the next one; Spent prices a session from the ledger (found is false when the ledger has no
// call of it).
type TaskLoop struct {
	Step   func(context.Context) (TaskLoopStep, error)
	Spent  func(session string) (p Price, found bool)
	MaxUSD float64
	OnStep func(TaskLoopStep, TaskLoopResult) // after each step, with the run so far
}

// TaskLoopStep is how one step ended: NoTask when nothing waited, else the session it used, and Ran when that
// session surely ran (a step can end blocked before it starts one); a session's calls are counted either way.
type TaskLoopStep struct {
	NoTask  bool
	Session string
	Ran     bool
}

// Why a task loop stopped.
const (
	LoopDone         = "done"          // nothing waits
	LoopCap          = "cap"           // the next step could pass MaxUSD
	LoopSpendUnknown = "spend_unknown" // a step's spend could not be fully counted
	LoopFailed       = "failed"        // a step failed (a crashed or timed-out session, or an error)
	LoopInterrupted  = "interrupted"   // the context ended (Ctrl+C)
)

// TaskLoopResult is a task loop's run: steps run, what they spent, the most one step cost, and why it stopped.
type TaskLoopResult struct {
	Steps    int     `json:"steps"`
	SpentUSD float64 `json:"spent_usd"`
	MaxStep  float64 `json:"max_step_usd"`
	Stop     string  `json:"stop"`
}

// RunTaskLoop runs l's steps until nothing waits. Before a step after the first it stops when what the run spent
// plus the most one step has cost would pass MaxUSD, so an unattended run stays under its cap on what it has seen.
// It stops after a step whose session ran but whose spend cannot be fully counted (no ledger record, or calls with
// no price), since the cap cannot be kept then; after a failed step (its error is returned), so a failing task is
// not retried all night; and when ctx ends. MaxUSD must be above zero.
func RunTaskLoop(ctx context.Context, l TaskLoop) (TaskLoopResult, error) {
	var r TaskLoopResult
	if l.MaxUSD <= 0 {
		return r, errors.New("a run of every waiting task needs a spending cap above zero")
	}
	for {
		if ctx.Err() != nil {
			r.Stop = LoopInterrupted
			return r, nil
		}
		if r.Steps > 0 && r.SpentUSD+r.MaxStep > l.MaxUSD {
			r.Stop = LoopCap
			return r, nil
		}
		s, err := l.Step(ctx)
		if s.NoTask && err == nil {
			r.Stop = LoopDone
			return r, nil
		}
		if s.Session != "" || err == nil { // a step that failed before it had a session (a claim, a check) ran nothing
			r.Steps++
		}
		if s.Session != "" {
			p, found := l.Spent(s.Session)
			r.SpentUSD += p.USD
			r.MaxStep = max(r.MaxStep, p.USD)
			// A session that ran and left no ledger record, or calls with no price, cannot be held to the cap.
			if err == nil && ((s.Ran && !found) || (found && (!p.Priced || p.Floor))) {
				r.Stop = LoopSpendUnknown
			}
		}
		if err != nil {
			r.Stop = LoopFailed
			if ctx.Err() != nil { // Ctrl+C ended the session: an interruption, not a failing task
				r.Stop = LoopInterrupted
			}
		}
		if l.OnStep != nil {
			l.OnStep(s, r)
		}
		if r.Stop != "" {
			return r, err
		}
	}
}

// SessionPrice is what session spent by the ledger under ledgerDir, priced as the task screen prices it; found is
// false when the ledger holds no call of it, or cannot be read. It is a floor when the ledger may have lost calls.
func SessionPrice(ledgerDir, session string) (p Price, found bool) {
	reading, err := (&SessionSpend{LedgerDir: ledgerDir}).load()
	if err != nil {
		return Price{}, false
	}
	p, found = reading.spent[session]
	// A ledger that lost lines (torn, skipped, gaps in a writer's numbering) may have lost this session's calls too.
	if found {
		if r, err := Meter(ledgerDir, MeterOptions{Session: session}); err != nil || r.Incomplete {
			p.Floor = true
		}
	}
	return p, found
}
