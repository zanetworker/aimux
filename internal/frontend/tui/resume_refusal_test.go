package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/ledger/index"
	"github.com/zanetworker/aimux/internal/profile"
)

// A session whose id cannot be made into a resume command is not copied,
// and the clipboard keeps what it had.
func TestStarred_CWithUnresumableIDCopiesNothing(t *testing.T) {
	h := newHarness(t, 120, 30)
	starBackupSession(t, h)
	h.settle(h.press("B"))
	if sel := h.app.starredView.SelectedSession(); sel == nil || sel.ID != "session.backup" {
		t.Fatalf("setup: selection %+v, want the session.backup transcript", sel)
	}
	out := fakeClipboard(t)
	h.press("C")
	if _, err := os.Stat(out); err == nil {
		t.Error("C copied an empty resume command")
	}
	if strings.HasPrefix(h.app.statusHint, "Copied") {
		t.Errorf("status = %q, want it to say the session cannot be copied", h.app.statusHint)
	}
}

// resumeOf presses Enter and delivers the resume request it gives, as Bubble Tea would.
func resumeOf(t *testing.T, h *harness) {
	t.Helper()
	msg := firstResume(h.press("enter"))
	if msg == nil {
		t.Fatal("Enter gave no resume request")
	}
	h.send(*msg)
}

// A session started from a profile that does not load the owner's setup is
// not resumed with it: the resume is refused, naming the profile and how to
// start one from it.
func TestStarred_ResumeRefusedForCleanProfileSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	recordProfile(t, h, "base")
	h.settle(h.press("B"))
	resumeOf(t, h)
	if !strings.Contains(h.app.statusHint, `"base"`) || !strings.Contains(h.app.statusHint, "aimux spawn --profile base") {
		t.Errorf("status = %q, want it to name the profile and aimux spawn --profile base", h.app.statusHint)
	}
	if h.app.currentView != viewStarred || h.app.sessionView.Agent() != nil {
		t.Error("the session was opened")
	}
}

// The same on the sessions list.
func TestSessions_ResumeRefusedForCleanProfileSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	recordProfile(t, h, "base")
	h.app.launchDir = ""
	h.settle(h.press("S"))
	resumeOf(t, h)
	if !strings.Contains(h.app.statusHint, "aimux spawn --profile base") {
		t.Errorf("status = %q, want the refusal", h.app.statusHint)
	}
}

// A session aimux started from no profile is resumed as before (here it stops
// at the missing folder, past the profile check).
func TestStarred_ResumeNotRefusedWithoutProfile(t *testing.T) {
	h := newHarness(t, 120, 30)
	writeStarredIn(t, h, starredID, "hello there", time.Now().Add(-time.Hour), missingDir(t))
	if err := controller.RecordLaunch(filepath.Join(h.home, ".aimux", "ledger"),
		controller.PlainHostLaunch("claude").WithSession(starredID), time.Now()); err != nil {
		t.Fatal(err)
	}
	h.settle(h.press("B"))
	resumeOf(t, h)
	if h.app.statusHint != "Cannot resolve project directory for resume" {
		t.Errorf("status = %q, want the resume to go on to the folder check", h.app.statusHint)
	}
}

// recordProfile writes the ledger line aimux spawn --profile writes for the starred session.
func recordProfile(t *testing.T, h *harness, name string) {
	t.Helper()
	m, err := profile.Resolve(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := controller.HostLaunch{Profile: name, Digest: m.Digest(), Harness: "claude-code", Session: starredID}
	if err := controller.RecordLaunch(filepath.Join(h.home, ".aimux", "ledger"), l, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// Enter on a session whose id no resume can carry says so instead of starting one.
func TestStarred_EnterWithUnresumableIDIsRefused(t *testing.T) {
	h := newHarness(t, 120, 30)
	starBackupSession(t, h)
	h.settle(h.press("B"))
	resumeOf(t, h)
	if !strings.HasPrefix(h.app.statusHint, "Cannot resume") {
		t.Errorf("status = %q, want Cannot resume", h.app.statusHint)
	}
}

// starBackupSession stars a transcript renamed to session.backup.jsonl: its id, taken from the name, is no session id.
func starBackupSession(t *testing.T, h *harness) {
	t.Helper()
	dir := filepath.Join(h.home, ".claude", "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "session.backup.jsonl")
	line := fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":"/work/proj","timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"hello there"}}`+"\n", starredID) +
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":"/work/proj","timestamp":"2026-11-01T10:00:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":10,"output_tokens":5}}}`+"\n", starredID)
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.ToggleStar(file); err != nil {
		t.Fatal(err)
	}
}

// A ledger that cannot be read is not knowing which profile a session came
// from: the resume is refused rather than made with the owner's setup.
func TestStarred_ResumeRefusedWhenLedgerUnreadable(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	if err := os.MkdirAll(filepath.Join(h.home, ".aimux", "ledger", index.Name), 0o700); err != nil { // a folder where the index file goes
		t.Fatal(err)
	}
	h.settle(h.press("B"))
	resumeOf(t, h)
	if !strings.Contains(h.app.statusHint, "cannot read the ledger") {
		t.Errorf("status = %q, want the refusal", h.app.statusHint)
	}
}

// A clean session written to a moment ago is refused for its profile first: the second-copy hint would send the
// owner to aimux resume, which refuses it too.
func TestStarred_RecentCleanSessionIsRefusedForItsProfile(t *testing.T) {
	h := newHarness(t, 120, 30)
	writeStarredIn(t, h, starredID, "hello there", time.Now().Add(-20*time.Second), missingDir(t))
	recordProfile(t, h, "base")
	h.settle(h.press("B"))
	resumeOf(t, h)
	if !strings.Contains(h.app.statusHint, "aimux spawn --profile base") || strings.Contains(h.app.statusHint, "aimux resume") {
		t.Errorf("status = %q, want the profile refusal, not the second-copy hint", h.app.statusHint)
	}
	// A plain session written a moment ago still gets the second-copy hint.
	h = newHarness(t, 120, 30)
	writeStarredIn(t, h, starredID, "hello there", time.Now().Add(-20*time.Second), missingDir(t))
	h.settle(h.press("B"))
	resumeOf(t, h)
	if !regexp.MustCompile(`active 2[01]s ago.*not resuming a second copy`).MatchString(h.app.statusHint) {
		t.Errorf("plain recent session: status = %q, want it active 20 s ago and not resumed", h.app.statusHint)
	}
}
