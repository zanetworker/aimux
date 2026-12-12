package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/zanetworker/aimux/internal/agent"
)

// shortPane is a preview pane of the given height with a loaded 30-turn trace
// and, when stat is not empty, that git diff --stat read for its folder.
func shortPane(t *testing.T, height int, stat string) (*PreviewPane, []string) {
	t.Helper()
	handled := diffReadsHandled(t)
	var calls int32
	path := writeTranscript(t, t.TempDir(), "a.jsonl", 30)
	p := NewPreviewPane()
	p.SetDiffStatReader(func(string) (string, error) { return stat, nil })
	p.SetSize(40, height)
	p.SetParser(countingParser(&calls))
	a := &agent.Agent{PID: 1, Name: "api", SessionFile: path, ProviderName: "claude", Model: "claude-sonnet-4-6",
		PermissionMode: "default", WorkingDir: "/src/api"}
	if !p.ApplyLoaded(runLoad(t, p.SetAgent(a))) {
		t.Fatal("the load was not applied")
	}
	waitHandled(t, handled, 1)
	return p, strings.Split(strings.TrimSuffix(ansi.Strip(p.View()), "\n"), "\n")
}

const twoFileStat = " a.go | 3 +++\n b.go | 1 +\n 2 files changed, 4 insertions(+)\n"

// TestPreviewView_OneRowPaneIsTheNewestTurn: a one-row pane with a trace shows
// the newest turn, not a header row (an empty one, once the header is cut).
func TestPreviewView_OneRowPaneIsTheNewestTurn(t *testing.T) {
	for _, stat := range []string{"", twoFileStat} {
		_, lines := shortPane(t, 1, stat)
		if len(lines) != 1 || !strings.Contains(lines[0], "Turn 30") {
			t.Errorf("diff %q: one-row pane drew %d rows %q; want one, the newest turn", stat, len(lines), lines)
		}
	}
}

// TestPreviewView_DiffSummaryLeavesATraceRow: the diff summary drawn between
// the header and the trace counts against the pane, so a header that would
// fit alone is cut to keep the newest turn on screen.
func TestPreviewView_DiffSummaryLeavesATraceRow(t *testing.T) {
	p, _ := shortPane(t, 40, twoFileStat)
	h := strings.Count(p.renderHeader(), "\n") + 1
	for _, height := range []int{h + 1, h, 2} { // the header alone fits; just fits; one row of it
		_, lines := shortPane(t, height, twoFileStat)
		if len(lines) > height || !strings.Contains(lines[len(lines)-1], "Turn 30") {
			t.Errorf("height %d (header %d rows, 3 diff rows): %d rows ending %q; want at most %d, the newest turn last",
				height, h, len(lines), lines[len(lines)-1], height)
		}
	}
	// With room for everything, the summary is drawn whole.
	_, roomy := shortPane(t, h+4, twoFileStat)
	got := strings.Join(roomy, "\n")
	for _, want := range []string{"Uncommitted: 2 files (+4 / -0)", "M a.go", "M b.go"} {
		if !strings.Contains(got, want) {
			t.Errorf("height %d: %q missing:\n%s", h+4, want, got)
		}
	}
	if len(roomy) != h+4 || !strings.Contains(roomy[h+3], "Turn 30") {
		t.Errorf("height %d: %d rows ending %q; want the header, the summary, then the newest turn", h+4, len(roomy), roomy[len(roomy)-1])
	}
}

// TestPreviewView_ShortPaneKeepsADiffRow: in a pane shorter than its header,
// an open file diff (or the file picker) still shows a row of it in the
// pane's height (the picker's selected file): the header is cut for it as it
// is for the trace.
func TestPreviewView_ShortPaneKeepsADiffRow(t *testing.T) {
	p, _ := shortPane(t, 40, "")
	h := strings.Count(p.renderHeader(), "\n") + 1
	for _, height := range []int{2, 3, h - 1, h} {
		p, _ := shortPane(t, height, "")
		p.diffFull, p.diffExpanded = "+added line\n-removed line", true
		lines := strings.Split(ansi.Strip(p.View()), "\n")
		shown := strings.Join(lines[:min(len(lines), height)], "\n")
		if !strings.Contains(shown, "+added line") {
			t.Errorf("height %d (header %d rows), file diff open: the pane's rows %q show no diff row", height, h, shown)
		}
		p.diffExpanded, p.diffPickerMode, p.diffFiles = false, true, []string{"a.go"}
		lines = strings.Split(ansi.Strip(p.View()), "\n")
		shown = strings.Join(lines[:min(len(lines), height)], "\n")
		if !strings.Contains(shown, "> M a.go") {
			t.Errorf("height %d (header %d rows), file picker open: the pane's rows %q do not show the selected file", height, h, shown)
		}
		// With no trace loaded (no logs view), an open file diff is cut for just the same.
		p.logsView, p.diffPickerMode, p.diffExpanded = nil, false, true
		lines = strings.Split(ansi.Strip(p.View()), "\n")
		shown = strings.Join(lines[:min(len(lines), height)], "\n")
		if !strings.Contains(shown, "+added line") {
			t.Errorf("height %d (header %d rows), file diff open with no trace: the pane's rows %q show no diff row", height, h, shown)
		}
	}
}

// TestPreviewView_ShortPickerShowsTheSelectedFile: in a pane with room for
// one or two rows under the header, the file picker shows the selected file
// (the one Enter would open), not only its title, wherever the cursor is.
func TestPreviewView_ShortPickerShowsTheSelectedFile(t *testing.T) {
	files := []string{"a.go", "b.go", "c.go", "d.go"}
	for _, height := range []int{2, 3} {
		for cursor := range files {
			p, _ := shortPane(t, height, "")
			p.diffPickerMode, p.diffFiles, p.diffFileCursor = true, files, cursor
			lines := strings.Split(ansi.Strip(p.View()), "\n")
			shown := strings.Join(lines[:min(len(lines), height)], "\n")
			if !strings.Contains(shown, "> M "+files[cursor]) {
				t.Errorf("height %d, cursor on %s: the pane's rows %q do not show it", height, files[cursor], shown)
			}
		}
	}
	// With room for the whole picker, it is drawn whole: title, every file, the keys.
	p, _ := shortPane(t, 40, "")
	p.diffPickerMode, p.diffFiles, p.diffFileCursor = true, files, 3
	got := ansi.Strip(p.View())
	for _, want := range []string{"Select file to diff:", "  M a.go", "> M d.go", "j/k:navigate"} {
		if !strings.Contains(got, want) {
			t.Errorf("roomy picker: %q missing:\n%s", want, got)
		}
	}
}

// TestPreviewView_PickerWindow: the picker rows under an uncut header, for
// each room the pane leaves: the selected file always, the title only with a
// row to spare, the files around the cursor, the key hint only when it all fits.
func TestPreviewView_PickerWindow(t *testing.T) {
	files := []string{"a.go", "b.go", "c.go", "d.go"}
	p, _ := shortPane(t, 40, "")
	h := strings.Count(p.renderHeader(), "\n") + 1
	const title, hint = "Select file to diff:", "j/k:navigate  Enter:view  Esc:close"
	for _, tc := range []struct {
		room, cursor int
		want         []string
	}{
		{1, 2, []string{"> M c.go"}},
		{2, 0, []string{title, "> M a.go"}},
		{2, 3, []string{title, "> M d.go"}},
		{3, 0, []string{title, "> M a.go", "  M b.go"}},
		{3, 2, []string{title, "  M b.go", "> M c.go"}},
		{5, 3, []string{title, "  M a.go", "  M b.go", "  M c.go", "> M d.go"}},
		{6, 1, []string{title, "  M a.go", "> M b.go", "  M c.go", "  M d.go", hint}},
	} {
		p, _ := shortPane(t, h+tc.room, "")
		p.diffPickerMode, p.diffFiles, p.diffFileCursor = true, files, tc.cursor
		lines := strings.Split(ansi.Strip(p.View()), "\n")
		var got []string
		for _, line := range lines[h:min(len(lines), h+tc.room)] {
			if row := strings.TrimSpace(strings.TrimPrefix(line, "│")); row != "" {
				got = append(got, row)
			}
		}
		want := make([]string, len(tc.want))
		for i, w := range tc.want {
			want[i] = strings.TrimSpace(w)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("room %d, cursor %d: picker rows %q, want %q", tc.room, tc.cursor, got, want)
		}
	}
	// A picker with no files left draws no file row and does not fail.
	p, _ = shortPane(t, h+1, "")
	p.diffPickerMode, p.diffFiles, p.diffFileCursor = true, nil, 0
	if got := ansi.Strip(p.View()); strings.Contains(got, "> M") {
		t.Errorf("an empty picker drew a file:\n%s", got)
	}
}
