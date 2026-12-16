package profilerun

import (
	"errors"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/sandboxlaunch"
)

// A turn whose claude never produced a result (the sandbox was deleted or
// died under a running serve) forgets the sandbox was ready, so the next
// turn runs Ensure, which recreates or replaces it (#370).
func TestSandboxEngine_FailedTurnForgetsReadiness(t *testing.T) {
	e, b := newSandbox(t)
	sid, err := e.New(t.Context(), Meta{Profile: "work-readonly"}, "")
	if err != nil {
		t.Fatal(err)
	}
	ok := b.script
	b.script = func(string) (string, error, error) { return "", errors.New("exit status 1: sandbox not found"), nil }
	if _, _, err := sendCollect(t, e, sid, "q"); err == nil {
		t.Fatal("a turn with no result succeeded")
	}
	b.script = ok
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	if n := b.ensures["aimux-work-readonly"]; n != 2 {
		t.Fatalf("Ensure ran %d times, want again after the failed turn", n)
	}
	// A turn that succeeds keeps the sandbox ready.
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	if n := b.ensures["aimux-work-readonly"]; n != 2 {
		t.Fatalf("Ensure ran %d times after a good turn, want 2", n)
	}
}

// A transcript check that cannot reach the sandbox also forgets readiness.
func TestSandboxEngine_UncheckedTranscriptForgetsReadiness(t *testing.T) {
	e, b := newSandbox(t)
	b.existsErr = errors.New("sandbox gone")
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err != nil {
		t.Fatal(err)
	}
	b.existsErr = nil
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err != nil {
		t.Fatal(err)
	}
	if n := b.ensures["aimux-work-readonly"]; n != 2 {
		t.Fatalf("Ensure ran %d times, want again after the failed check", n)
	}
}

// A missing transcript means the sandbox was rebuilt: before the archived
// conversation goes in, Ensure checks the sandbox again (its identity, in
// the CLI backend), and a sandbox it refuses gets nothing (#371).
func TestSandboxEngine_RestoreChecksSandboxFirst(t *testing.T) {
	e, b := newSandbox(t)
	archiveFor(t, e, adoptedID)
	b.gone = map[string]bool{rebuiltRemote: true}
	b.ensureErr = func(n int) error {
		if n == 2 {
			return errors.New("sandbox aimux-work-readonly " + sandboxlaunch.ErrSandboxReplaced.Error())
		}
		return nil
	}
	e.Adopt(adoptedID, Meta{Profile: "work-readonly", Started: true}, nil)
	_, _, err := sendCollect(t, e, adoptedID, "again")
	if err == nil || !strings.Contains(err.Error(), "recreated outside aimux") {
		t.Fatalf("err %v, want the refused sandbox", err)
	}
	if len(b.uploads) != 0 || len(b.execs) != 0 {
		t.Fatalf("uploads %q execs %d into a refused sandbox", b.uploads, len(b.execs))
	}

	// A sandbox the check accepts gets the transcript back.
	b.ensureErr = nil
	if _, _, err := sendCollect(t, e, adoptedID, "again"); err != nil {
		t.Fatal(err)
	}
	if len(b.uploads) != 1 {
		t.Fatalf("uploads %q after the check passed", b.uploads)
	}
}

// Every turn checks the sandbox is still aimux's own before anything goes
// in, cached readiness or not; a refused sandbox gets no turn and is
// ensured again next time (#371).
func TestSandboxEngine_EveryTurnChecksOwnership(t *testing.T) {
	e, b := newSandbox(t)
	sid, err := e.New(t.Context(), Meta{Profile: "work-readonly"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	if b.ownChecks != 1 {
		t.Fatalf("ownership checked %d times on the first turn", b.ownChecks)
	}
	b.ownErr = errors.New("sandbox aimux-work-readonly " + sandboxlaunch.ErrSandboxReplaced.Error())
	if _, _, err := sendCollect(t, e, sid, "q"); err == nil || !strings.Contains(err.Error(), "recreated outside aimux") {
		t.Fatalf("err %v, want the refusal", err)
	}
	if len(b.execs) != 1 {
		t.Fatalf("claude ran in a refused sandbox (%d execs)", len(b.execs))
	}
	b.ownErr = nil
	if _, _, err := sendCollect(t, e, sid, "q"); err != nil {
		t.Fatal(err)
	}
	if n := b.ensures["aimux-work-readonly"]; n != 2 {
		t.Fatalf("Ensure ran %d times, want again after the refusal", n)
	}
}
