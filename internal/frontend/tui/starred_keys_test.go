package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/frontend/tui/views"
	"github.com/zanetworker/aimux/internal/history"
)

const starredID = "6d0c1f3e-1111-4222-8333-944445555666"

func starOneSession(t *testing.T, h *harness) {
	t.Helper()
	dir := filepath.Join(h.home, ".claude", "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, starredID+".jsonl")
	line := fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":"/work/proj","timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"hello there"}}`+"\n", starredID) +
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":"/work/proj","timestamp":"2026-11-01T10:00:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":10,"output_tokens":5}}}`+"\n", starredID)
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if starred, err := controller.ToggleStar(file); err != nil || !starred {
		t.Fatalf("star: %v %v", starred, err)
	}
}

func fakeClipboard(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	out := filepath.Join(t.TempDir(), "clipboard")
	script := "#!/bin/sh\n/bin/cat > '" + out + "'\n"
	for _, name := range []string{"pbcopy", "xclip"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil { // #nosec G306 -- the fake tool must be executable
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	return out
}

func TestStarred_EnterResumesSelectedSession(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.settle(h.press("B"))
	if h.app.currentView != viewStarred {
		t.Fatalf("B opened view %v, want Starred", h.app.currentView)
	}
	cmd := h.press("enter")
	if cmd == nil {
		t.Fatal("Enter on Starred gave no command")
	}
	sel := h.app.starredView.SelectedSession()
	if sel == nil || sel.ID != starredID || sel.Project == "" {
		t.Fatalf("Starred selection = %+v, want the starred session", sel)
	}
	msg := firstResume(cmd)
	if msg == nil {
		t.Fatal("Enter on Starred did not ask to resume a session")
	}
	// the same session and file the sessions list would resume, in the folder recorded in the session, not the
	// one rebuilt from the transcript's folder name (/work-proj, another folder)
	if msg.SessionID != starredID || msg.WorkingDir != "/work/proj" || msg.FilePath != sel.FilePath {
		t.Errorf("resume = %+v, want session %s in /work/proj (%s)", *msg, starredID, sel.FilePath)
	}
}

func TestStarred_EnterOnEmptyListDoesNothing(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.settle(h.press("B"))
	if msg := firstResume(h.press("enter")); msg != nil {
		t.Errorf("Enter on an empty Starred list asked to resume %+v", *msg)
	}
	if h.app.currentView != viewStarred {
		t.Errorf("Enter left the Starred list for view %v", h.app.currentView)
	}
}

func TestStarred_CCopiesSelectedSessionID(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.settle(h.press("B"))
	out := fakeClipboard(t)
	h.press("C")
	want := "cd '/work/proj' && claude --resume '" + starredID + "'" // the recorded folder
	got, err := os.ReadFile(out) // #nosec G304 -- a file this test made
	if err != nil {
		t.Fatalf("C did not copy anything: %v (status %q)", err, h.app.statusHint)
	}
	if string(got) != want {
		t.Errorf("clipboard = %q, want %q", got, want)
	}
	if h.app.statusHint != "Copied: "+want {
		t.Errorf("status = %q, want the copied command", h.app.statusHint)
	}
}

func TestStarred_COnEmptyListCopiesNothing(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.settle(h.press("B"))
	out := fakeClipboard(t)
	h.press("C")
	if _, err := os.Stat(out); err == nil {
		t.Error("C on an empty Starred list copied something")
	}
	if !strings.Contains(h.app.statusHint, "No session ID") {
		t.Errorf("status = %q, want it to say there is no session", h.app.statusHint)
	}
}

func firstResume(cmd tea.Cmd) *views.SessionResumeMsg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case views.SessionResumeMsg:
		return &msg
	case tea.BatchMsg:
		for _, c := range msg {
			if m := firstResume(c); m != nil {
				return m
			}
		}
	}
	return nil
}

func TestStarred_CInFilterIsTyped(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.settle(h.press("B"))
	out := fakeClipboard(t)
	h.press("/", "C")
	if _, err := os.Stat(out); err == nil {
		t.Error("C typed into the filter copied the session")
	}
	if !h.app.starredView.HasActiveInput() {
		t.Error("C typed into the filter closed it")
	}
	if !strings.Contains(h.screen(), "/C") {
		t.Errorf("filter does not show the typed C:\n%s", h.screen())
	}
}

func TestSessions_CInFilterIsTyped(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.app.launchDir = "" // the list scans every project, so it shows the one session
	h.settle(h.press("S"))
	if h.app.sessionsView.SelectedSession() == nil {
		t.Fatal("setup: the sessions list shows no session")
	}
	out := fakeClipboard(t)
	h.press("/", "C")
	if _, err := os.Stat(out); err == nil {
		t.Error("C typed into the filter copied the session")
	}
	if !h.app.sessionsView.HasActiveInput() {
		t.Error("C typed into the filter closed it")
	}
	if !strings.Contains(h.screen(), "/C") {
		t.Errorf("filter does not show the typed C:\n%s", h.screen())
	}
}

func TestSessions_CCopiesSelectedSessionID(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.app.launchDir = ""
	h.settle(h.press("S"))
	out := fakeClipboard(t)
	h.press("C")
	want := "cd '/work/proj' && claude --resume '" + starredID + "'" // the recorded folder
	got, err := os.ReadFile(out) // #nosec G304 -- a file this test made
	if err != nil || string(got) != want {
		t.Errorf("clipboard = %q (%v), want %q", got, err, want)
	}
}

func TestStarred_ModeBadgeMatchesResume(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.app.cfg.DefaultMode = "bypass"
	starOneSession(t, h)
	h.settle(h.press("B"))
	if s := h.screen(); !strings.Contains(s, "SKIP PERMS") {
		t.Fatalf("Starred badge does not show the bypass default:\n%s", s)
	}
	msg := firstResume(h.press("enter"))
	if msg == nil || msg.Mode != "bypass" || msg.ModeChosen {
		t.Fatalf("resume = %+v, want mode bypass, not chosen", msg)
	}

	h.press("B") // the owner turns bypass off on this list
	if s := h.screen(); !strings.Contains(s, "SAFE") || strings.Contains(s, "SKIP PERMS") {
		t.Fatalf("after B the badge is not SAFE:\n%s", s)
	}
	msg = firstResume(h.press("enter"))
	if msg == nil || msg.Mode != "default" || !msg.ModeChosen {
		t.Errorf("resume after the override = %+v, want mode default, chosen", msg)
	}
}

func TestStarred_ModeWithoutDefaultIsSafe(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.app.cfg.DefaultMode = ""
	starOneSession(t, h)
	h.settle(h.press("B"))
	if s := h.screen(); !strings.Contains(s, "SAFE") {
		t.Fatalf("badge not SAFE:\n%s", s)
	}
	if msg := firstResume(h.press("enter")); msg == nil || msg.Mode != "default" {
		t.Errorf("resume = %+v, want mode default", msg)
	}
}

func TestStarred_ChosenModeSurvivesReopen(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.app.cfg.DefaultMode = "bypass"
	starOneSession(t, h)
	h.settle(h.press("B"))
	h.press("B") // bypass off on this list
	h.press("esc")
	h.settle(h.press("B"))
	if s := h.screen(); strings.Contains(s, "SKIP PERMS") {
		t.Fatalf("reopening Starred put bypass back:\n%s", s)
	}
	if msg := firstResume(h.press("enter")); msg == nil || msg.Mode != "default" {
		t.Errorf("resume after reopening = %+v, want mode default", msg)
	}
}

func TestStarred_EnterInFilterDoesNothing(t *testing.T) {
	h := newHarness(t, 120, 30)
	starOneSession(t, h)
	h.settle(h.press("B"))
	cmd := h.press("/", "h", "enter")
	if msg := firstResume(cmd); msg != nil {
		t.Errorf("Enter in the filter resumed %+v", *msg)
	}
	if !h.app.starredView.HasActiveInput() || h.app.currentView != viewStarred {
		t.Errorf("Enter in the filter closed it (view %v)", h.app.currentView)
	}
	if strings.Contains(h.screen(), "searching content") {
		t.Errorf("Enter in the filter started a content search:\n%s", h.screen())
	}
}

func writeStarred(t *testing.T, h *harness, id, prompt string, at time.Time) string {
	t.Helper()
	return writeStarredIn(t, h, id, prompt, at, "/work/proj")
}

func writeStarredIn(t *testing.T, h *harness, id, prompt string, at time.Time, cwd string) string {
	t.Helper()
	dir := filepath.Join(h.home, ".claude", "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, id+".jsonl")
	ts := at.UTC().Format(time.RFC3339)
	line := fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n", id, cwd, ts, prompt) +
		fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":10,"output_tokens":5}}}`+"\n", id, cwd, ts)
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.ToggleStar(file); err != nil {
		t.Fatal(err)
	}
	return file
}

// A delete confirmation acts only on the highlighted row it named. A scan that
// adds a session below leaves that row highlighted: y deletes it and nothing
// else. A scan that puts a newer session on top moves the highlight off it: the
// prompt closes (it is gone from the screen) and y deletes nothing.
func TestStarred_DeleteActsOnTheNamedSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		arrivesAt  time.Duration // when the session the scan adds was written, relative to now
		wantDelete bool
	}{
		{"scan adds a session below", -3 * time.Hour, true},
		{"scan puts a newer session on top", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 120, 30)
			now := time.Now()
			first := writeStarred(t, h, "11111111-1111-4111-8111-111111111111", "first one", now.Add(-time.Hour))
			second := writeStarred(t, h, "22222222-2222-4222-8222-222222222222", "second one", now.Add(-2*time.Hour))
			h.settle(h.press("B"))
			list := h.app.starredView
			named := list.SelectedSession()
			if named == nil || named.FilePath != first {
				t.Fatalf("setup: selected %+v, want the newest", named)
			}
			h.press("d")
			if !strings.Contains(h.screen(), `Delete "`) {
				t.Fatalf("setup: no prompt on screen:\n%s", h.screen())
			}
			added := writeStarred(t, h, "33333333-3333-4333-8333-333333333333", "added one", now.Add(tc.arrivesAt))
			list.SetSessions(discovered(t, 3))
			if got := strings.Contains(h.screen(), `Delete "`); got != tc.wantDelete {
				t.Errorf("prompt on screen = %v after the scan, want %v:\n%s", got, tc.wantDelete, h.screen())
			}
			h.settle(h.press("y"))
			_, err := os.Stat(first)
			if deleted := os.IsNotExist(err); deleted != tc.wantDelete {
				t.Errorf("named session deleted = %v, want %v", deleted, tc.wantDelete)
			}
			for _, f := range []string{second, added} {
				if _, err := os.Stat(f); err != nil {
					t.Errorf("%s was deleted: %v", f, err)
				}
			}
		})
	}
}

func TestSessions_DeleteOfAVanishedSessionDeletesNothing(t *testing.T) {
	h := newHarness(t, 120, 30)
	now := time.Now()
	first := writeStarred(t, h, "11111111-1111-4111-8111-111111111111", "first one", now.Add(-time.Hour))
	second := writeStarred(t, h, "22222222-2222-4222-8222-222222222222", "second one", now.Add(-2*time.Hour))
	h.app.launchDir = ""
	h.settle(h.press("S"))
	list := h.app.sessionsView
	named := list.SelectedSession()
	if named == nil {
		t.Fatal("setup: nothing selected")
	}
	h.press("d")
	var rest []history.Session
	for _, s := range discovered(t, 2) {
		if s.FilePath != named.FilePath {
			rest = append(rest, s)
		}
	}
	list.SetSessions(rest)
	h.settle(h.press("y"))
	for _, f := range []string{first, second} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s was deleted: %v", f, err)
		}
	}
}

func discovered(t *testing.T, n int) []history.Session {
	t.Helper()
	rows, err := history.Discover(history.DiscoverOpts{}, "")
	if err != nil || len(rows) != n {
		t.Fatalf("discover: %d sessions, %v", len(rows), err)
	}
	return rows
}
