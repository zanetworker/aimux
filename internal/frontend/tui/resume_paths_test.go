package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
	"github.com/zanetworker/aimux/internal/terminal"
)

// Every path that builds a resume command asks controller.ResumeRefusal first:
// a session started from a profile that leaves out the owner's setup (here
// base, recorded in the ledger as aimux spawn --profile records it) is not
// resumed, copied or restarted, and a plain session still is.

const plainID = "22222222-3333-4444-8555-666666666666"

// recordPlain writes the ledger line of a session aimux started from no profile.
func recordPlain(t *testing.T, h *harness, id string) {
	t.Helper()
	if err := controller.RecordLaunch(filepath.Join(h.home, ".aimux", "ledger"), controller.PlainHostLaunch("claude").WithSession(id), time.Now()); err != nil {
		t.Fatal(err)
	}
}

// agentRow lists one local Claude agent for the session, in a folder that does
// not exist, so a resume that gets past the checks fails to start before
// anything runs.
func agentRow(t *testing.T, h *harness, id string) agent.Agent {
	t.Helper()
	file := writeTranscript(t, h.home, "api", id, fixtureTranscriptStart)
	now := time.Now()
	a := agent.Agent{PID: 201, Name: "api", ProviderName: "claude", Model: "claude-sonnet-4-6", WorkingDir: missingDir(t),
		SessionID: id, SessionFile: file, Status: agent.StatusIdle, StartTime: now.Add(-time.Hour), LastActivity: now.Add(-time.Hour)}
	h.refresh(a)
	return a
}

func refused(status string) bool { return strings.Contains(status, "aimux spawn --profile base") }

// Enter on an agent row (a new claude --resume of its session).
func TestResumePath_AgentRowEnter(t *testing.T) {
	h := newHarness(t, 120, 30)
	recordProfile(t, h, "base")
	agentRow(t, h, starredID)
	h.press("enter")
	if !refused(h.app.statusHint) || h.app.sessionView.Active() {
		t.Errorf("clean session: status %q, pane open %v", h.app.statusHint, h.app.sessionView.Active())
	}

	h = newHarness(t, 120, 30)
	recordPlain(t, h, plainID)
	agentRow(t, h, plainID)
	h.press("enter")
	if refused(h.app.statusHint) || strings.HasPrefix(h.app.statusHint, "Not resumed") || !strings.HasPrefix(h.app.statusHint, "Error") {
		t.Errorf("plain session: status %q, want the start attempted (and failing on the missing folder)", h.app.statusHint)
	}
}

// J from the trace (the resume command in another pane).
func TestResumePath_TraceJump(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "") // no iTerm2 pane, no tmux split: the command is shown
	t.Setenv("TMUX", "")
	h := newHarness(t, 120, 30)
	recordProfile(t, h, "base")
	agentRow(t, h, starredID)
	h.settle(h.press("t"))
	if h.app.currentView != viewLogs {
		t.Fatalf("t opened view %v", h.app.currentView)
	}
	h.press("J")
	if !refused(h.app.statusHint) {
		t.Errorf("clean session: status %q", h.app.statusHint)
	}

	h = newHarness(t, 120, 30)
	recordPlain(t, h, plainID)
	agentRow(t, h, plainID)
	h.settle(h.press("t"))
	h.press("J")
	if !strings.HasPrefix(h.app.statusHint, "Run manually:") || !strings.Contains(h.app.statusHint, plainID) {
		t.Errorf("plain session: status %q, want the resume command", h.app.statusHint)
	}
}

// C on an agent row, in the trace, on the sessions list and on Starred: a
// clean session's resume command is not copied and the clipboard keeps what
// it had; a plain session's is.
func TestResumePath_Copy(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(h *harness, id string)
	}{
		{"agent row", func(h *harness, id string) { agentRow(t, h, id) }},
		{"trace", func(h *harness, id string) { agentRow(t, h, id); h.settle(h.press("t")) }},
		{"starred", func(h *harness, id string) {
			writeStarred(t, h, id, "hello there", time.Now().Add(-time.Hour))
			h.settle(h.press("B"))
		}},
		{"sessions", func(h *harness, id string) {
			writeStarred(t, h, id, "hello there", time.Now().Add(-time.Hour))
			h.app.launchDir = ""
			h.settle(h.press("S"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			recordProfile(t, h, "base")
			tc.open(h, starredID)
			out := fakeClipboard(t)
			h.press("C")
			if _, err := os.Stat(out); err == nil {
				t.Error("clean session: the resume command was copied")
			}
			if !refused(h.app.statusHint) {
				t.Errorf("clean session: status %q, want the refusal", h.app.statusHint)
			}

			h = newHarness(t, 120, 30)
			recordPlain(t, h, plainID)
			tc.open(h, plainID)
			out = fakeClipboard(t)
			h.press("C")
			got, err := os.ReadFile(out) // #nosec G304 -- a file this test made
			if err != nil || !strings.Contains(string(got), "claude --resume '"+plainID+"'") {
				t.Errorf("plain session: clipboard %q (%v), status %q", got, err, h.app.statusHint)
			}
		})
	}
}

// The permission toggle restarts the session; for a clean session it is
// refused before the running session is closed.
func TestResumePath_PermissionToggleKeepsTheSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	recordProfile(t, h, "base")
	openPane(t, h, starredID)
	h.send(views.SessionTogglePermsMsg{})
	if !refused(h.app.statusHint) || !h.app.sessionView.Active() {
		t.Errorf("clean session: status %q, pane open %v (want the refusal and the session kept)", h.app.statusHint, h.app.sessionView.Active())
	}

	h = newHarness(t, 120, 30)
	recordPlain(t, h, plainID)
	openPane(t, h, plainID)
	h.send(views.SessionTogglePermsMsg{})
	if refused(h.app.statusHint) || strings.HasPrefix(h.app.statusHint, "Not resumed") || h.app.statusHint != "Cannot resolve project directory for resume" {
		t.Errorf("plain session: status %q, want the restart to reach the folder check", h.app.statusHint)
	}
}

// openPane opens a session pane for id over a real, idle process.
func openPane(t *testing.T, h *harness, id string) {
	t.Helper()
	sess, err := terminal.Start(exec.Command("/bin/sleep", "30"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if _, err := h.app.sessionView.Open(&agent.Agent{ProviderName: "claude", SessionID: id, WorkingDir: missingDir(t)}, sess); err != nil {
		t.Fatal(err)
	}
	if !h.app.sessionView.Active() {
		t.Fatal("setup: pane not active")
	}
}

// The launcher records a launch from a profile that leaves out the owner's
// setup before starting it, and does not start it when the ledger cannot be
// written.
func TestLaunch_CleanProfileNotStartedWithoutItsRecord(t *testing.T) {
	h := newHarness(t, 120, 30)
	if err := os.WriteFile(filepath.Join(h.home, ".aimux"), nil, 0o600); err != nil { // a file where the ledger's folder goes
		t.Fatal(err)
	}
	h.send(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: "base", SessionManager: "tmux"})
	if !strings.Contains(h.app.statusHint, "not started") || !strings.Contains(h.app.statusHint, "base") {
		t.Errorf("status %q, want the launch refused for its record", h.app.statusHint)
	}
}

// liveRow lists a local agent that holds the session, as discovery shows a
// running Claude.
func liveRow(h *harness, id string) {
	now := time.Now()
	h.refresh(agent.Agent{PID: 4242, Name: "proj", ProviderName: "claude", WorkingDir: "/work/proj", SessionID: id,
		Status: agent.StatusActive, StartTime: now.Add(-time.Hour), LastActivity: now})
}

// Enter on a starred session a running process still holds focuses that
// process's pane instead of starting a second writer on its transcript.
func TestStarred_EnterFocusesALiveSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	var focusedPID int
	h.app.focuser = controller.Focuser{
		TTYForPID: func(pid int) string { focusedPID = pid; return "/dev/ttys031" },
		FocusTTY:  func(string) (string, bool, error) { return "tab 2 · pane 1 of 1", true, nil },
	}
	liveRow(h, starredID)
	h.settle(h.press("B"))
	msg := firstResume(h.press("enter"))
	if msg == nil {
		t.Fatal("Enter gave no resume request")
	}
	h.settle(h.send(*msg))
	if focusedPID != 4242 || !strings.Contains(h.app.statusHint, "tab 2 · pane 1 of 1") {
		t.Errorf("focused pid %d, status %q; want the holder's pane", focusedPID, h.app.statusHint)
	}
	if h.app.sessionView.Active() {
		t.Error("a second session was started")
	}
}

// When the holder's pane cannot be focused, the resume is refused, not started.
func TestSessions_EnterRefusesALiveSessionItCannotFocus(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.app.focuser = controller.Focuser{
		TTYForPID: func(int) string { return "" },
		FocusTTY:  func(string) (string, bool, error) { return "", false, nil },
	}
	liveRow(h, starredID)
	h.app.launchDir = ""
	h.settle(h.press("S"))
	msg := firstResume(h.press("enter"))
	if msg == nil {
		t.Fatal("Enter gave no resume request")
	}
	h.settle(h.send(*msg))
	if !strings.Contains(h.app.statusHint, "already open") || h.app.sessionView.Active() {
		t.Errorf("status %q, pane open %v; want a refusal and no second session", h.app.statusHint, h.app.sessionView.Active())
	}
	if strings.Contains(h.app.statusHint, "run:") {
		t.Errorf("status %q names a command, but the holder is in no tmux session", h.app.statusHint)
	}

	// A holder in a tmux session that cannot be raised: the refusal says how to reach it.
	h = newHarness(t, 120, 30)
	starOneSession(t, h)
	h.app.focuser = controller.Focuser{
		TTYForPID: func(int) string { return "" },
		FocusTTY:  func(string) (string, bool, error) { return "", false, nil },
	}
	now := time.Now()
	h.refresh(agent.Agent{PID: 4242, Name: "proj", ProviderName: "claude", WorkingDir: "/work/proj", SessionID: starredID,
		TMuxSession: "proj-tmux", Status: agent.StatusActive, StartTime: now.Add(-time.Hour), LastActivity: now})
	h.app.launchDir = ""
	h.settle(h.press("S"))
	msg = firstResume(h.press("enter"))
	if msg == nil {
		t.Fatal("Enter gave no resume request")
	}
	h.settle(h.send(*msg))
	if !strings.Contains(h.app.statusHint, "pid 4242; not resuming a second copy; run: tmux attach-session -t proj-tmux") {
		t.Errorf("tmux holder: status %q, want the refusal and how to reach it", h.app.statusHint)
	}
}

// A session written to a moment ago, with no holder discovery can see, is not
// resumed: it is probably open in a terminal aimux cannot find.
func TestStarred_EnterRefusesARecentlyWrittenSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	writeStarredIn(t, h, starredID, "hello there", time.Now().Add(-20*time.Second), missingDir(t))
	h.settle(h.press("B"))
	resumeOf(t, h)
	if !strings.Contains(h.app.statusHint, "active") || !strings.Contains(h.app.statusHint, "not resuming a second copy") {
		t.Errorf("status %q, want the refusal", h.app.statusHint)
	}
}

// missingDir is a folder that does not exist on this host, outside the temp
// folders (a session recorded in one counts as automated and is not listed).
func missingDir(t *testing.T) string {
	t.Helper()
	dir := fmt.Sprintf("/aimux-test-missing-%d", time.Now().UnixNano())
	if _, err := os.Stat(dir); err == nil {
		t.Fatalf("%s exists", dir)
	}
	return dir
}

// Enter on an agent row whose session id is not known resumes with claude --continue, which takes the newest
// session of the folder: refused when that one was started clean, attempted when it was not.
func TestResumePath_AgentRowWithoutSessionID(t *testing.T) {
	row := func(h *harness, cwd string) {
		now := time.Now()
		h.refresh(agent.Agent{PID: 202, Name: "api", ProviderName: "claude", Model: "claude-sonnet-4-6", WorkingDir: cwd,
			Status: agent.StatusIdle, StartTime: now.Add(-time.Hour), LastActivity: now.Add(-time.Hour)})
	}
	h := newHarness(t, 120, 30)
	cwd := missingDir(t)
	recordProfile(t, h, "base") // starredID was started clean
	writeFolderSession(t, h, plainID, time.Now().Add(-time.Hour), cwd)
	writeFolderSession(t, h, starredID, time.Now().Add(-time.Minute), cwd)
	row(h, cwd)
	h.press("enter")
	if !refused(h.app.statusHint) || h.app.sessionView.Active() {
		t.Errorf("newest session clean: status %q, pane open %v", h.app.statusHint, h.app.sessionView.Active())
	}

	h = newHarness(t, 120, 30)
	cwd = missingDir(t)
	recordProfile(t, h, "base")
	writeFolderSession(t, h, starredID, time.Now().Add(-time.Hour), cwd)
	writeFolderSession(t, h, plainID, time.Now().Add(-time.Minute), cwd)
	row(h, cwd)
	h.press("enter")
	if refused(h.app.statusHint) || strings.HasPrefix(h.app.statusHint, "Not resumed") {
		t.Errorf("newest session plain: status %q, want the start attempted", h.app.statusHint)
	}
}

// writeFolderSession writes a transcript where Claude Code keeps the sessions of cwd (its folder name is cwd with
// each / as -), last written at: the session claude --continue in cwd would take, when it is the newest.
func writeFolderSession(t *testing.T, h *harness, id string, at time.Time, cwd string) {
	t.Helper()
	dir := filepath.Join(h.home, ".claude", "projects", strings.ReplaceAll(cwd, "/", "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := at.UTC().Format(time.RFC3339)
	line := fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":"hello"}}`+"\n", id, cwd, ts)
	file := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

// The session checked is the session resumed: a Claude agent with no session id is resumed by the id of the
// newest session of its folder, never with --continue, which would choose again. Codex keeps its own
// continuation (codex resume --last), which no clean profile starts.
func TestAgentResumeTarget_PinsTheCheckedSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	cwd := missingDir(t)
	writeFolderSession(t, h, starredID, time.Now().Add(-time.Hour), cwd)
	writeFolderSession(t, h, plainID, time.Now().Add(-time.Minute), cwd)
	got, refusal := h.app.agentResumeTarget(agent.Agent{ProviderName: "claude", WorkingDir: cwd})
	if refusal != "" || got.SessionID != plainID || got.WorkingDir != cwd {
		t.Errorf("claude, no id: %+v, %q; want resumed as %s", got, refusal, plainID)
	}
	got, refusal = h.app.agentResumeTarget(agent.Agent{ProviderName: "claude", SessionID: starredID, WorkingDir: cwd})
	if refusal != "" || got.SessionID != starredID {
		t.Errorf("claude with an id: %+v, %q", got, refusal)
	}
	recordProfile(t, h, "base") // starredID started clean; it is not the newest, so a Codex row is not judged by it
	writeFolderSession(t, h, starredID, time.Now(), cwd)
	got, refusal = h.app.agentResumeTarget(agent.Agent{ProviderName: "codex", WorkingDir: cwd})
	if refusal != "" || got.SessionID != "" {
		t.Errorf("codex, no id: %+v, %q; want left to its own continuation", got, refusal)
	}
	if _, refusal = h.app.agentResumeTarget(agent.Agent{ProviderName: "claude", WorkingDir: cwd}); !refused(refusal) {
		t.Errorf("claude, newest clean: %q", refusal)
	}
}

// Each local launch is recorded once: a clean one before it starts, any other after. A stand-in tmux that
// accepts every command lets the launch succeed without starting anything.
func TestLaunch_EachLaunchRecordedOnce(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { // #nosec G306 -- a test stand-in
		t.Fatal(err)
	}
	for _, tc := range []struct{ profile string }{{""}, {"base"}} {
		h := newHarness(t, 120, 30)
		t.Setenv("PATH", bin) // after the harness, which empties PATH: only the stand-in is found
		h.send(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), Profile: tc.profile, SessionManager: "tmux"})
		data, err := os.ReadFile(filepath.Join(h.home, ".aimux", "ledger", controller.LaunchWriter+".jsonl")) // #nosec G304 -- this test's ledger
		if err != nil {
			t.Fatalf("profile %q: no launch record (%v); status %q", tc.profile, err, h.app.statusHint)
		}
		if n := strings.Count(string(data), "\n"); n != 1 {
			t.Errorf("profile %q: %d launch records, want 1; status %q", tc.profile, n, h.app.statusHint)
		}
	}
}

// A ledger that cannot be read refuses Claude rows (which profile started them is not known) but not Codex rows,
// which no profile starts clean.
func TestAgentResumeTarget_UnreadableLedgerBlocksOnlyClaude(t *testing.T) {
	h := newHarness(t, 120, 30)
	ledger := filepath.Join(h.home, ".aimux", "ledger")
	if err := os.MkdirAll(ledger, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ledger, controller.LaunchWriter+".jsonl"), []byte("{torn\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, refusal := h.app.agentResumeTarget(agent.Agent{ProviderName: "claude", SessionID: plainID}); !strings.HasPrefix(refusal, "Not resumed") {
		t.Errorf("claude row, unreadable ledger: %q, want refused", refusal)
	}
	if got, refusal := h.app.agentResumeTarget(agent.Agent{ProviderName: "codex", SessionID: plainID}); refusal != "" || got.SessionID != plainID {
		t.Errorf("codex row, unreadable ledger: %+v, %q, want it resumed as it is", got, refusal)
	}
}

// A row pinned to another session drops the trace file matched to it, and a Codex row whose id is no id is
// refused rather than passed to a shell.
func TestAgentResumeTarget_PinnedRowAndCodexIDs(t *testing.T) {
	h := newHarness(t, 120, 30)
	cwd := missingDir(t)
	writeFolderSession(t, h, plainID, time.Now(), cwd)
	got, refusal := h.app.agentResumeTarget(agent.Agent{ProviderName: "claude", WorkingDir: cwd, SessionFile: "/elsewhere/other.jsonl"})
	if refusal != "" || got.SessionID != plainID || got.SessionFile != "" {
		t.Errorf("pinned row: %+v, %q; want %s with no inherited file", got, refusal, plainID)
	}
	if _, refusal := h.app.agentResumeTarget(agent.Agent{ProviderName: "codex", SessionID: "x; rm -rf ~"}); !strings.HasPrefix(refusal, "Cannot resume") {
		t.Errorf("codex row with no id-shaped id: %q, want refused", refusal)
	}
	// With a tmux session of its own too: the id still reaches annotation file names and J's resume command.
	if _, refusal := h.app.agentResumeTarget(agent.Agent{ProviderName: "codex", SessionID: "../x", TMuxSession: "codex-1"}); !strings.HasPrefix(refusal, "Cannot resume") {
		t.Errorf("codex row with a tmux session and no id-shaped id: %q, want refused", refusal)
	}
}

// The launcher's resume of a session with no id says so instead of running claude --resume "".
func TestLauncherResume_NoSessionID(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.send(views.LaunchResumeMsg{Dir: t.TempDir()})
	if !strings.HasPrefix(h.app.statusHint, "Cannot resume") || h.app.sessionView.Active() {
		t.Errorf("status %q, pane open %v; want refused", h.app.statusHint, h.app.sessionView.Active())
	}
}

// With no home folder, a plain launch still starts but writes no ledger into the folder aimux runs in.
func TestLaunch_NoHomeWritesNoLocalLedger(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { // #nosec G306 -- a test stand-in
		t.Fatal(err)
	}
	h := newHarness(t, 120, 30)
	t.Setenv("PATH", bin)
	t.Setenv("HOME", "")
	work := t.TempDir()
	t.Chdir(work)
	h.send(views.LaunchMsg{Provider: "claude", Dir: t.TempDir(), SessionManager: "tmux"})
	if _, err := os.Stat(filepath.Join(work, ".aimux")); err == nil {
		t.Errorf("a ledger was written into the working folder; status %q", h.app.statusHint)
	}
	if !strings.HasPrefix(h.app.statusHint, "Launched") {
		t.Errorf("status %q, want the plain launch started", h.app.statusHint)
	}
}
