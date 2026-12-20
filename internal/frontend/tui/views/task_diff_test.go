package views

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task/store"
)

func finding(sev, file string, line int, summary string) controller.TaskFinding {
	return controller.TaskFinding{Finding: store.Finding{Severity: sev, File: file, Line: line, Summary: summary}}
}

func diffFixture() controller.TaskDiff {
	return controller.TaskDiff{ID: "t-1", Base: "aaaaaaaaaaaaaaaa", Head: "bbbbbbbbbbbbbbbb", Placed: true,
		Files: []controller.TaskDiffFile{
			{Path: "a.go", Status: "M", Findings: []controller.TaskFinding{finding("P1", "a.go", 3, "THREE should stay lower case")}},
			{Path: "b.go", Status: "A"},
		},
		Unplaced: []controller.TaskFinding{finding("P2", "c.go", 1, "a file the change does not touch")},
	}
}

func patchFixture() controller.TaskFilePatch {
	lines := []controller.PatchFindingLine{{Text: "diff --git a/a.go b/a.go"}, {Text: "@@ -1,4 +1,4 @@"}, {Text: " one", New: 1}, {Text: " two", New: 2},
		{Text: "-three"}, {Text: "+THREE", New: 3, Findings: []controller.TaskFinding{finding("P1", "a.go", 3, "THREE should stay lower case")}}}
	for i := 4; i < 40; i++ {
		lines = append(lines, controller.PatchFindingLine{Text: fmt.Sprintf(" line%02d", i), New: i})
	}
	lines = append(lines, controller.PatchFindingLine{Text: "+late", New: 40, Findings: []controller.TaskFinding{finding("P3", "a.go", 40, "a late nit")}})
	return controller.TaskFilePatch{Path: "a.go", Lines: lines, Unplaced: []controller.TaskFinding{finding("P2", "a.go", 99, "not in the patch")}}
}

func TestTaskDiffView_ThePickerListsFilesWithTheirFindings(t *testing.T) {
	v := NewTaskDiffView()
	v.SetSize(100, 20)
	v.SetDiff(diffFixture())
	out := stripped(v.View())
	for _, want := range []string{"a.go", "1 finding", "b.go", "Findings on no line of the change (1)", "aaaaaaaaaaaa..bbbbbbbbbbbb"} {
		if !strings.Contains(out, want) {
			t.Errorf("the picker lacks %q:\n%s", want, out)
		}
	}
	if v.Picked() != "a.go" {
		t.Errorf("first pick = %q", v.Picked())
	}
	v.HandleKey("j")
	v.HandleKey("j")
	if v.Picked() != "" || !v.OnUnplaced() {
		t.Errorf("the last row is the unplaced findings: picked %q", v.Picked())
	}
	v.HandleKey("enter")
	if out := stripped(v.View()); !strings.Contains(out, "a file the change does not touch") || !strings.Contains(out, "c.go:1") {
		t.Errorf("the unplaced findings:\n%s", out)
	}
	if !v.Back() || !strings.Contains(stripped(v.View()), "b.go") {
		t.Error("Esc on the unplaced findings did not go back to the files")
	}
	if v.Back() {
		t.Error("Esc on the files was taken by the view, not left to close it")
	}
}

func TestTaskDiffView_AFileShowsItsFindingsAtTheirLines(t *testing.T) {
	v := NewTaskDiffView()
	v.SetSize(100, 15)
	v.SetDiff(diffFixture())
	v.SetPatch(patchFixture())
	if !v.InFile() {
		t.Fatal("a patch set did not open the file")
	}
	out := stripped(v.View())
	var marked string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "+THREE") {
			marked = line
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(marked), "P1") {
		t.Errorf("the line with a P1 finding has no P1 in its gutter: %q\n%s", marked, out)
	}
	if !strings.Contains(out, "1 more on lines this patch does not show") {
		t.Errorf("the file's unplaced finding is not mentioned:\n%s", out)
	}
	// n goes to the next finding, with its summary under its line, scrolling as needed; N back; past the last it wraps.
	v.HandleKey("n")
	if out := stripped(v.View()); !strings.Contains(out, "THREE should stay lower case") {
		t.Errorf("n: the first finding's summary is not shown:\n%s", out)
	}
	v.HandleKey("n")
	if out := stripped(v.View()); !strings.Contains(out, "a late nit") || !strings.Contains(out, "+late") {
		t.Errorf("n: the second finding, past the screen, is not shown:\n%s", out)
	}
	v.HandleKey("n")
	if out := stripped(v.View()); !strings.Contains(out, "THREE should stay lower case") {
		t.Errorf("n past the last: did not wrap to the first:\n%s", out)
	}
	v.HandleKey("N")
	if out := stripped(v.View()); !strings.Contains(out, "a late nit") {
		t.Errorf("N: did not go back to the last:\n%s", out)
	}
	v.HandleKey("G")
	if out := stripped(v.View()); !strings.Contains(out, "On lines this patch does not show") || !strings.Contains(out, "a.go:99") {
		t.Errorf("the end of the file: its findings on lines the patch does not show are missing:\n%s", out)
	}
	if !v.Back() || v.InFile() {
		t.Error("Esc in a file did not go back to the files")
	}
	// The unplaced findings of the change are its own: a file opened before adds none.
	v.HandleKey("G")
	v.HandleKey("enter")
	if out := stripped(v.View()); strings.Contains(out, "a.go:99") {
		t.Errorf("a file's findings showed among the change's unplaced ones:\n%s", out)
	}
}

func TestTaskDiffView_FindingsNotPlacedSayWhy(t *testing.T) {
	d := diffFixture()
	d.Placed, d.Note = false, "the branch moved since the review read aaaaaaaaaaaa, so its findings are listed, not placed"
	d.Unplaced = append(d.Unplaced, d.Files[0].Findings...)
	d.Files[0].Findings = nil
	v := NewTaskDiffView()
	v.SetSize(120, 20)
	v.SetDiff(d)
	if out := stripped(v.View()); !strings.Contains(out, "the branch moved since the review read") || !strings.Contains(out, "(2)") {
		t.Errorf("the note:\n%s", out)
	}
}

// A list of files taller than the view keeps the selected row on screen.
func TestTaskDiffView_ALongFileListScrolls(t *testing.T) {
	d := controller.TaskDiff{ID: "t-1", Base: "a", Head: "b", Placed: true}
	for i := range 40 {
		d.Files = append(d.Files, controller.TaskDiffFile{Path: fmt.Sprintf("file%02d.go", i), Status: "M"})
	}
	d.Unplaced = []controller.TaskFinding{finding("P2", "x.go", 1, "off the change")}
	v := NewTaskDiffView()
	v.SetSize(100, 12)
	v.SetDiff(d)
	v.HandleKey("G")
	out := stripped(v.View())
	if !strings.Contains(out, "Findings on no line of the change") || len(strings.Split(out, "\n")) > 12 {
		t.Errorf("G: the last row is not on screen within 12 lines:\n%s", out)
	}
	v.HandleKey("g")
	for range 20 {
		v.HandleKey("j")
	}
	if out := stripped(v.View()); !strings.Contains(out, "file20.go") {
		t.Errorf("the 21st file, selected, is not on screen:\n%s", out)
	}
}

// A file's name is shown with its control characters replaced: it comes from the branch, not from aimux.
func TestTaskDiffView_FileNamesCannotWriteControlCodes(t *testing.T) {
	d := controller.TaskDiff{ID: "t-1", Files: []controller.TaskDiffFile{{Path: "a\x1b[2Jb.go", Status: "M"}}}
	v := NewTaskDiffView()
	v.SetSize(100, 10)
	v.SetDiff(d)
	if out := v.View(); strings.Contains(out, "\x1b[2J") {
		t.Errorf("a file name's escape reached the screen: %q", out)
	}
	v.SetPatch(controller.TaskFilePatch{Path: "a\x1b[2Jb.go"})
	if out := v.View(); strings.Contains(out, "\x1b[2J") {
		t.Errorf("a file name's escape reached the file's title: %q", out)
	}
}

// The title says which change is shown: the whole branch, or one round of it.
func TestTaskDiffView_TheTitleNamesTheRange(t *testing.T) {
	v := NewTaskDiffView()
	v.SetSize(120, 10)
	d := diffFixture()
	v.SetDiff(d)
	if out := stripped(v.View()); strings.Contains(out, "what round") {
		t.Errorf("the whole change titled as a round:\n%s", out)
	}
	d.Round = 1
	v.SetDiff(d)
	if out := stripped(v.View()); !strings.Contains(out, "what round 1 changed: aaaaaaaaaaaa..bbbbbbbbbbbb") {
		t.Errorf("round 1's title:\n%s", out)
	}
}
