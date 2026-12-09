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
