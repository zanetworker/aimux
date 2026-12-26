package controller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/ledger"
)

// steps plays a queue of task steps for RunTaskLoop: each call takes the next, and a step past the end is "no task".
type steps struct {
	queue []TaskLoopStep
	errs  map[int]error
	n     int
}

func (s *steps) step(context.Context) (TaskLoopStep, error) {
	s.n++
	if s.n > len(s.queue) {
		return TaskLoopStep{NoTask: true}, nil
	}
	return s.queue[s.n-1], s.errs[s.n]
}

func priced(costs map[string]float64) func(string) (Price, bool) {
	return func(session string) (Price, bool) {
		c, ok := costs[session]
		return Price{USD: c, Priced: true}, ok
	}
}

func ran(session string) TaskLoopStep { return TaskLoopStep{Session: session, Ran: true} }

func TestRunTaskLoop_RunsUntilNothingWaits(t *testing.T) {
	s := &steps{queue: []TaskLoopStep{ran("a"), ran("b"), {Session: "c"}, {Session: "d"}}} // c and d ended blocked; d's session had made a call
	var seen []string
	r, err := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: priced(map[string]float64{"a": 1.5, "b": 2, "d": 0.25}), MaxUSD: 20,
		OnStep: func(st TaskLoopStep, sofar TaskLoopResult) { seen = append(seen, st.Session) }})
	if err != nil || r.Stop != LoopDone || r.Steps != 4 || r.SpentUSD != 3.75 {
		t.Fatalf("result %+v, %v; want done after 4 steps, $3.75", r, err)
	}
	if len(seen) != 4 {
		t.Errorf("OnStep saw %v", seen)
	}
}

// The cap is checked before a step: spent so far plus the most one step has cost must stay within it.
func TestRunTaskLoop_StopsBeforeAStepThatWouldPassTheCap(t *testing.T) {
	s := &steps{queue: []TaskLoopStep{ran("a"), ran("b"), ran("c")}}
	r, err := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: priced(map[string]float64{"a": 4, "b": 6, "c": 1}), MaxUSD: 15})
	// a: 4; b: 4+4 ≤ 15, runs, 10; c: 10+6 = 16 > 15: not started.
	if err != nil || r.Stop != LoopCap || r.Steps != 2 || r.SpentUSD != 10 || s.n != 2 {
		t.Fatalf("result %+v, %v, steps called %d; want the cap after 2 steps, $10", r, err, s.n)
	}
	// A step that would reach the cap exactly runs (5 + 5 is not past 10); a third could not, so the run stops
	// there without asking whether anything else waits (asking claims a task).
	s = &steps{queue: []TaskLoopStep{ran("a"), ran("b")}}
	if r, _ := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: priced(map[string]float64{"a": 5, "b": 5}), MaxUSD: 10}); r.Steps != 2 || r.Stop != LoopCap || s.n != 2 {
		t.Errorf("a step that reaches the cap exactly: %+v", r)
	}
}

func TestRunTaskLoop_StopsWhenSpendCannotBeCounted(t *testing.T) {
	for name, spent := range map[string]func(string) (Price, bool){
		"no ledger record": func(string) (Price, bool) { return Price{}, false },
		"unpriced calls":   func(string) (Price, bool) { return Price{USD: 1, Priced: true, Floor: true}, true },
		"nothing priced":   func(string) (Price, bool) { return Price{}, true },
	} {
		s := &steps{queue: []TaskLoopStep{ran("a"), ran("b")}}
		r, err := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: spent, MaxUSD: 20})
		if err != nil || r.Stop != LoopSpendUnknown || r.Steps != 1 || s.n != 1 {
			t.Errorf("%s: %+v, %v; want a stop after the first step", name, r, err)
		}
	}
}

func TestRunTaskLoop_StopsOnAFailedStepAndOnInterrupt(t *testing.T) {
	boom := errors.New("the task's session ended crashed")
	s := &steps{queue: []TaskLoopStep{ran("a"), ran("b")}, errs: map[int]error{1: boom}}
	r, err := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: priced(map[string]float64{"a": 1}), MaxUSD: 20})
	if !errors.Is(err, boom) || r.Stop != LoopFailed || r.Steps != 1 || r.SpentUSD != 1 || s.n != 1 {
		t.Errorf("a failed step: %+v, %v", r, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s = &steps{queue: []TaskLoopStep{ran("a"), ran("b")}}
	r, err = RunTaskLoop(ctx, TaskLoop{Step: s.step, Spent: priced(map[string]float64{"a": 1, "b": 1}), MaxUSD: 20,
		OnStep: func(TaskLoopStep, TaskLoopResult) { cancel() }})
	if err != nil || r.Stop != LoopInterrupted || r.Steps != 1 {
		t.Errorf("interrupted: %+v, %v", r, err)
	}
}

func TestRunTaskLoop_RefusesNoCap(t *testing.T) {
	s := &steps{}
	if _, err := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: priced(nil), MaxUSD: 0}); err == nil || s.n != 0 {
		t.Errorf("no cap: %v, %d steps", err, s.n)
	}
}

// SessionPrice reads one session's spend from the ledger: priced, a floor when a call has no price, and not found
// for a session the ledger does not hold or a ledger that cannot be read.
func TestSessionPrice(t *testing.T) {
	dir := meterLedger(t,
		modelCall("s-priced", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK),
		modelCall("s-mixed", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK),
		modelCall("s-mixed", meterDay.Add(time.Minute), "mystery-1", "mystery-1", 5000, 0, 0, ledger.OutcomeOK))
	if p, found := SessionPrice(dir, "s-priced"); !found || !p.Priced || p.Floor || !near(p.USD, 1000*4.00/1e6) {
		t.Errorf("a priced session: %+v, %v", p, found)
	}
	if p, found := SessionPrice(dir, "s-mixed"); !found || !p.Floor {
		t.Errorf("a session with an unpriced call: %+v, %v; want a floor", p, found)
	}
	if _, found := SessionPrice(dir, "s-elsewhere"); found {
		t.Error("a session the ledger does not hold was found")
	}
	if _, found := SessionPrice(filepath.Join(t.TempDir(), "none"), "s-priced"); found {
		t.Error("found in no ledger")
	}
}

// A step that fails before it has a session (a claim or a check failed) is not counted as a step; a step that
// fails because the run was interrupted stops it as interrupted.
func TestRunTaskLoop_CountsOnlyStepsThatHadASession(t *testing.T) {
	boom := errors.New("the model proxy did not prove it holds the key")
	s := &steps{queue: []TaskLoopStep{ran("a"), {}}, errs: map[int]error{2: boom}}
	r, err := RunTaskLoop(context.Background(), TaskLoop{Step: s.step, Spent: priced(map[string]float64{"a": 1}), MaxUSD: 20})
	if !errors.Is(err, boom) || r.Steps != 1 || r.Stop != LoopFailed {
		t.Errorf("a check that failed before step 2: %+v, %v; want 1 step, failed", r, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	interrupted := func(context.Context) (TaskLoopStep, error) {
		cancel()
		return ran("a"), context.Canceled
	}
	r, err = RunTaskLoop(ctx, TaskLoop{Step: interrupted, Spent: priced(map[string]float64{"a": 1}), MaxUSD: 20})
	if r.Stop != LoopInterrupted || r.Steps != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted during a step: %+v, %v", r, err)
	}
}

// A ledger with a torn line may have lost calls: a session's price read from it is a floor.
func TestSessionPrice_AnIncompleteLedgerIsAFloor(t *testing.T) {
	dir := meterLedger(t, modelCall("s", meterDay, "claude-opus-5-5", "claude-opus-5-5", 1000, 0, 0, ledger.OutcomeOK))
	f, err := os.OpenFile(filepath.Join(dir, "model-proxy.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- the test's own ledger
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"schema":"aimux.ledger/1","kind":"model_call","seq":2,"sess`)
	_ = f.Close()
	if p, found := SessionPrice(dir, "s"); !found || !p.Floor {
		t.Errorf("a ledger with a torn line: %+v, %v; want a floor", p, found)
	}
}
