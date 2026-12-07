package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
)

// TestDiffKey_NeedsTheVisiblePreview: below 100 columns there is no preview,
// so d says the diff needs a wider terminal instead of opening a picker that
// would take j, k and Enter away from the list.
func TestDiffKey_NeedsTheVisiblePreview(t *testing.T) {
	h := newHarness(t, 80, 24)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("d")
	if h.app.previewPane.IsDiffPickerMode() || h.app.previewPane.IsDiffExpanded() {
		t.Error("d opened the diff in the hidden preview")
	}
	if !strings.Contains(h.app.statusHint, "100 columns") {
		t.Errorf("status hint %q, want it to say the diff needs 100 columns", h.app.statusHint)
	}
}

// TestResize_HidingThePreviewReturnsFocus: a terminal shrunk below 100 columns
// hides the preview, so the focus goes back to the list.
func TestResize_HidingThePreviewReturnsFocus(t *testing.T) {
	h := newHarness(t, 160, 40)
	h.refresh(fixtureSessions(time.Now())...)
	h.app.previewFocused = true
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	if h.app.previewFocused {
		t.Error("the hidden preview kept the focus")
	}
}

// TestTabKey_ExpandsAProcessGroup: in the agent list Tab expands the selected
// session's process group (what the help says it does).
func TestTabKey_ExpandsAProcessGroup(t *testing.T) {
	h := newHarness(t, 160, 40)
	grouped := agent.Agent{PID: 7, Name: "web", WorkingDir: "/src/web", GroupCount: 2, GroupPIDs: []int{7, 9}, Status: agent.StatusIdle}
	h.refresh(grouped)
	h.press("tab")
	if !strings.Contains(h.screen(), "PID 9") {
		t.Errorf("Tab did not expand the group:\n%s", h.screen())
	}
}

func TestFitMiddle(t *testing.T) {
	prompt := "Kill a-very-long-session-name-indeed (PID 101)? y:confirm  n:cancel"
	// 40 wide: half (20) for the end, the rest less the mark for the start.
	if got, want := fitMiddle(prompt, 40), "Kill a-very-long-se… y:confirm  n:cancel"; got != want {
		t.Errorf("fitMiddle = %q, want %q", got, want)
	}
	if got := fitMiddle(prompt, 100); got != prompt || !strings.HasSuffix(got, "y:confirm  n:cancel") {
		t.Errorf("a wide terminal: %q, want the message whole", got)
	}
	exact := strings.Repeat("x", 40)
	if got := fitMiddle(exact, 40); got != exact {
		t.Errorf("a line exactly the width: %q, want it unchanged", got)
	}
}

func TestFitEnd(t *testing.T) {
	got := fitEnd(" :export-otel-with-a-long-argument█", 20)
	if ansi.StringWidth(got) != 20 || !strings.HasSuffix(got, "argument█") || !strings.HasPrefix(got, "…") {
		t.Errorf("fitEnd = %q (%d wide), want 20 wide ending at the cursor", got, ansi.StringWidth(got))
	}
	if got := fitEnd("fits", 20); got != "fits" {
		t.Errorf("a line that fits: %q, want it unchanged", got)
	}
	exact := strings.Repeat("y", 20)
	if got := fitEnd(exact, 20); got != exact {
		t.Errorf("a line exactly the width: %q, want it unchanged", got)
	}
}

// TestStatusBar_FilterNoteFirst: the active filter is named before the key
// hints, so a narrow terminal cuts hints, not the filter.
func TestStatusBar_FilterNoteFirst(t *testing.T) {
	h := newHarness(t, 80, 24)
	h.refresh(fixtureSessions(time.Now())...)
	h.press("/", "w", "e", "enter")
	bar := ansi.Strip(h.app.renderStatusBar())
	if !strings.Contains(bar, "[filter: we]") {
		t.Errorf("status bar %q lacks the filter", bar)
	}
}

// TestStatusBar_LongMessageOneLine: a status message longer than the width is
// one line within it, ending with its last words.
func TestStatusBar_LongMessageOneLine(t *testing.T) {
	h := newHarness(t, 80, 24)
	h.refresh(fixtureSessions(time.Now())...)
	h.app.statusHint = "Kill a-very-long-session-name-that-goes-on-and-on-and-on-forever (PID 101)? y:confirm  n:cancel"
	bar := h.app.renderStatusBar()
	if lines := strings.Split(bar, "\n"); len(lines) != 1 || ansi.StringWidth(bar) > 80 {
		t.Fatalf("status bar is %d lines, %d wide; want 1 line within 80:\n%s", len(lines), ansi.StringWidth(bar), bar)
	}
	if !strings.Contains(ansi.Strip(bar), "y:confirm  n:cancel") {
		t.Errorf("the prompt lost its choices: %q", ansi.Strip(bar))
	}
}

// TestStatusBar_NoteBeingTypedKeepsItsEnd: a note longer than the width shows
// its end and the cursor, on one line.
func TestStatusBar_NoteBeingTypedKeepsItsEnd(t *testing.T) {
	h := newHarness(t, 60, 24)
	agents := fixtureSessions(time.Now())
	agents[0].SessionFile = writeTranscript(t, h.home, "api", fixtureAPISession, fixtureTranscriptStart)
	h.refresh(agents...)
	h.settle(h.press("t"))
	h.settle(h.press("a")) // a note needs a label on the turn first
	h.press("N")
	if !h.app.logsView.NoteMode() {
		t.Fatal("N did not start a note")
	}
	for _, r := range "the retry path skips the idempotency check when the key header is empty" {
		h.press(string(r))
	}
	bar := h.app.renderStatusBar()
	if lines := strings.Split(bar, "\n"); len(lines) != 1 || ansi.StringWidth(bar) > 60 {
		t.Fatalf("note bar is %d lines, %d wide; want 1 line within 60:\n%s", len(lines), ansi.StringWidth(bar), bar)
	}
	if !strings.HasSuffix(strings.TrimRight(ansi.Strip(bar), " "), "header is empty|") {
		t.Errorf("note bar %q: want the end of the note and the cursor", ansi.Strip(bar))
	}
}

// TestResize_HidingThePreviewClosesTheDiff: a diff opened in the preview at
// 160 columns is closed when the terminal shrinks below 100, so j, k and Enter
// reach the list again.
func TestResize_HidingThePreviewClosesTheDiff(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	repo := dirtyCheckout(t, gitPath)
	h := newHarness(t, 160, 40)
	bin := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin) // git only: the diff picker lists the changed files with it
	h.refresh(agent.Agent{PID: 7, Name: "repo", WorkingDir: repo, Status: agent.StatusIdle})
	h.press("d")
	if !h.app.previewPane.IsDiffPickerMode() {
		t.Fatalf("d did not open the diff picker at 160 columns (status: %q)", h.app.statusHint)
	}
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	if h.app.previewPane.IsDiffPickerMode() || h.app.previewPane.IsDiffExpanded() {
		t.Error("the diff stayed open in the hidden preview")
	}
}

// dirtyCheckout is a git repository with a committed file changed since; git
// runs without the caller's GIT_* variables and without hooks.
func dirtyCheckout(t *testing.T, gitPath string) string {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, value) // restored after the test
			_ = os.Unsetenv(name)
		}
	}
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command(gitPath, append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git argv in a temp repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "changed.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "changed.txt")
	git("commit", "-q", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "changed.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}
