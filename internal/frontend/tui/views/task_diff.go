package views

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/controller"
)

// The three things the task diff shows: the files of the change, one file's patch, the findings on no line of it.
const (
	diffPick = iota
	diffFile
	diffUnplaced
)

var (
	findingRed    = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))
	findingYellow = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
	findingDim    = lipgloss.NewStyle().Foreground(lipgloss.Color("#9CA3AF"))
	diffNoteStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B"))
	diffHeadStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB"))
)

// TaskDiffView shows what a task's branch changes with its review's findings at their lines: the files first, then
// a file's patch with each finding's severity in the gutter (n and N go from one to the next, its summary under
// its line), and the findings no line of the change shows, listed apart.
type TaskDiffView struct {
	d             controller.TaskDiff
	patch         controller.TaskFilePatch
	mode          int
	cursor        int // the picked row: the files, then the unplaced findings
	scroll        int
	focus         int    // the patch line whose finding is shown; -1 none
	want          string // the file last asked for: a patch of another is not opened
	width, height int
}

// NewTaskDiffView makes an empty task diff.
func NewTaskDiffView() *TaskDiffView { return &TaskDiffView{focus: -1} }

// SetSize sets the columns and rows the view has.
func (v *TaskDiffView) SetSize(w, h int) { v.width, v.height = w, h }

// SetDiff shows a task's change, from its files.
func (v *TaskDiffView) SetDiff(d controller.TaskDiff) {
	v.d, v.mode, v.cursor, v.scroll, v.focus, v.want = d, diffPick, 0, 0, -1, ""
}

// Want records the file asked for; Wants reports whether p is it, and the files are still what is shown.
func (v *TaskDiffView) Want(file string) { v.want = file }

// Wants reports whether a patch of file is the one last asked for, with the files still shown.
func (v *TaskDiffView) Wants(file string) bool { return v.mode == diffPick && file == v.want }

// SetPatch opens a file's patch.
func (v *TaskDiffView) SetPatch(p controller.TaskFilePatch) {
	v.patch, v.mode, v.scroll, v.focus = p, diffFile, 0, -1
}

// TaskID is the task whose change is shown.
func (v *TaskDiffView) TaskID() string { return v.d.ID }

// Diff is the change shown.
func (v *TaskDiffView) Diff() controller.TaskDiff { return v.d }

// Picked is the file the cursor is on among the files, "" on the unplaced findings or with no files.
func (v *TaskDiffView) Picked() string {
	if v.mode == diffPick && v.cursor < len(v.d.Files) {
		return v.d.Files[v.cursor].Path
	}
	return ""
}

// OnUnplaced reports whether the cursor is on the findings no line of the change shows.
func (v *TaskDiffView) OnUnplaced() bool { return v.mode == diffPick && v.cursor == len(v.d.Files) }

// InFile reports whether a file's patch is open.
func (v *TaskDiffView) InFile() bool { return v.mode == diffFile }

// Back goes from a file or the unplaced findings back to the files; false on the files, where Esc closes the view.
func (v *TaskDiffView) Back() bool {
	if v.mode == diffPick {
		return false
	}
	v.mode, v.scroll, v.focus = diffPick, 0, -1
	return true
}

// KeysHint is the keys of what is shown, for the header and the footer.
func (v *TaskDiffView) KeysHint() string {
	switch v.mode {
	case diffFile:
		return "j/k:scroll  n/N:next/previous finding  Esc:files"
	case diffUnplaced:
		return "j/k:scroll  Esc:files"
	}
	return "j/k:nav  Enter:open  Esc:back"
}

// rows is how many rows the files list has: the files, and the unplaced findings when there are any.
func (v *TaskDiffView) rows() int {
	if len(v.d.Unplaced) > 0 {
		return len(v.d.Files) + 1
	}
	return len(v.d.Files)
}

// HandleKey moves through what is shown; false for a key it does not take (Enter on a file, which the app reads).
func (v *TaskDiffView) HandleKey(key string) bool {
	switch v.mode {
	case diffPick:
		switch key {
		case "j", "down":
			v.cursor = min(v.cursor+1, max(v.rows()-1, 0))
		case "k", "up":
			v.cursor = max(v.cursor-1, 0)
		case "g":
			v.cursor = 0
		case "G":
			v.cursor = max(v.rows()-1, 0)
		case "enter":
			if !v.OnUnplaced() {
				return false
			}
			v.mode, v.scroll, v.want = diffUnplaced, 0, "" // a file asked for before is not opened over this
		default:
			return false
		}
		return true
	case diffFile:
		switch key {
		case "n":
			v.jump(1)
			return true
		case "N":
			v.jump(-1)
			return true
		}
	}
	last := max(0, len(v.lines())-v.room())
	switch key {
	case "j", "down":
		v.scroll = min(v.scroll+1, last)
	case "k", "up":
		v.scroll = max(v.scroll-1, 0)
	case "g":
		v.scroll = 0
	case "G":
		v.scroll = last
	default:
		return false
	}
	return true
}

// jump moves the focus to the next (dir 1) or previous (dir -1) line with a finding, round from the end, and
// scrolls so it shows with its summary.
func (v *TaskDiffView) jump(dir int) {
	var marked []int
	for i, l := range v.patch.Lines {
		if len(l.Findings) > 0 {
			marked = append(marked, i)
		}
	}
	if len(marked) == 0 {
		return
	}
	at := slices.Index(marked, v.focus)
	switch {
	case at < 0 && dir > 0:
		at = 0
	case at < 0:
		at = len(marked) - 1
	default:
		at = (at + dir + len(marked)) % len(marked)
	}
	v.focus = marked[at]
	if room := v.room(); v.focus < v.scroll || v.focus >= v.scroll+room-3 {
		v.scroll = max(0, v.focus-room/3)
	}
}

// room is the rows under the view's title.
func (v *TaskDiffView) room() int { return max(v.height-2, 1) }

// View draws what is shown.
func (v *TaskDiffView) View() string {
	title := v.title()
	lines := v.lines()
	if v.mode == diffPick { // a window over the files that keeps the selected one in it
		room := max(v.height-strings.Count(title, "\n")-1, 1)
		if len(lines) > room {
			start := max(0, min(v.cursor-room+1, len(lines)-room))
			lines = lines[start : start+room]
		}
		return title + "\n" + strings.Join(lines, "\n")
	}
	end := min(len(lines), v.scroll+v.room())
	return title + "\n" + strings.Join(lines[min(v.scroll, end):end], "\n")
}

// title is the view's first lines: what is compared, and why the findings are not placed when they are not.
func (v *TaskDiffView) title() string {
	head := fmt.Sprintf(" task/%s · %s..%s · %s", v.d.ID, short12(v.d.Base), short12(v.d.Head), countOf(len(v.d.Files), "file", "files"))
	if v.d.Round > 0 {
		head = fmt.Sprintf(" task/%s · what round %d changed: %s..%s · %s", v.d.ID, v.d.Round, short12(v.d.Base), short12(v.d.Head), countOf(len(v.d.Files), "file", "files"))
	}
	if v.mode == diffFile {
		head = " " + printableLine(v.patch.Path) + " · " + countOf(len(v.fileFindings()), "finding", "findings")
		if n := len(v.patch.Unplaced); n > 0 {
			head += fmt.Sprintf(" · %d more on lines this patch does not show", n)
		}
		if v.patch.Cut {
			head += " · cut: too big to show whole"
		}
	}
	out := diffHeadStyle.Render(v.clip(head))
	if v.d.Note != "" && v.mode != diffFile {
		out += "\n" + diffNoteStyle.Render(v.clip(" "+v.d.Note))
	}
	return out
}

// lines is the body of what is shown, before scrolling.
func (v *TaskDiffView) lines() []string {
	switch v.mode {
	case diffFile:
		return v.fileLines()
	case diffUnplaced:
		var out []string
		for _, f := range v.d.Unplaced {
			out = append(out, v.findingLines(f, " ")...)
		}
		return out
	}
	var out []string
	for i, f := range v.d.Files {
		row := fmt.Sprintf("  %-2s %s", f.Status, printableLine(f.Path))
		if n := len(f.Findings); n > 0 {
			row += "   " + severityOf(f.Findings).Render(countOf(n, "finding", "findings"))
		}
		out = append(out, v.pickRow(i, row))
	}
	if len(v.d.Unplaced) > 0 {
		out = append(out, v.pickRow(len(v.d.Files), fmt.Sprintf("  Findings on no line of the change (%d)", len(v.d.Unplaced))))
	}
	if len(out) == 0 {
		out = append(out, findingDim.Render("  The branch changes nothing against main."))
	}
	return out
}

// pickRow highlights row i when the cursor is on it.
func (v *TaskDiffView) pickRow(i int, row string) string {
	row = v.clip(row)
	if i == v.cursor {
		return agentSelectedStyle.Render(padTo(ansi.Strip(row), v.width))
	}
	return row
}

// fileLines is the open patch, each finding's severity in the gutter and the focused one's summary under it.
func (v *TaskDiffView) fileLines() []string {
	var out []string
	for i, l := range v.patch.Lines {
		gutter := "    "
		if len(l.Findings) > 0 {
			gutter = severityOf(l.Findings).Render(fmt.Sprintf("%-2s▌ ", worst(l.Findings)))
		}
		out = append(out, gutter+diffLineStyle(v.clipTo(printableLine(l.Text), v.width-4)))
		if i == v.focus {
			for _, f := range l.Findings {
				for _, s := range wrapText(f.Summary, max(v.width-10, 20)) {
					out = append(out, "      "+severityOf([]controller.TaskFinding{f}).Render("╰ "+s))
				}
			}
		}
	}
	if len(v.patch.Unplaced) > 0 { // this file's findings on lines the patch does not show, after it
		out = append(out, "", diffHeadStyle.Render(" On lines this patch does not show"))
		for _, f := range v.patch.Unplaced {
			out = append(out, v.findingLines(f, " ")...)
		}
	}
	return out
}

// findingLines is one finding listed apart: its severity and place, then its summary wrapped under them.
func (v *TaskDiffView) findingLines(f controller.TaskFinding, indent string) []string {
	place := f.File
	if f.Line > 0 {
		place = fmt.Sprintf("%s:%d", f.File, f.Line)
	}
	if place == "" {
		place = "no file named"
	}
	out := []string{indent + severityOf([]controller.TaskFinding{f}).Render(f.Severity) + "  " + place}
	for _, s := range wrapText(f.Summary, max(v.width-8, 20)) {
		out = append(out, indent+"    "+s)
	}
	return out
}

// fileFindings is every finding placed in the open patch.
func (v *TaskDiffView) fileFindings() []controller.TaskFinding {
	var out []controller.TaskFinding
	for _, l := range v.patch.Lines {
		out = append(out, l.Findings...)
	}
	return out
}

func (v *TaskDiffView) clip(s string) string { return v.clipTo(s, v.width) }

func (v *TaskDiffView) clipTo(s string, w int) string {
	if w <= 0 {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

// worst is the most severe of findings, P0 first.
func worst(findings []controller.TaskFinding) string {
	w := ""
	for _, f := range findings {
		if w == "" || f.Severity < w {
			w = f.Severity
		}
	}
	return w
}

// severityOf colours by the most severe finding: P0 and P1 block (red), P2 is advice (yellow), P3 a nit.
func severityOf(findings []controller.TaskFinding) lipgloss.Style {
	switch worst(findings) {
	case "P0", "P1":
		return findingRed
	case "P2":
		return findingYellow
	}
	return findingDim
}

// printableLine replaces control characters in a line from a file, so it cannot move the cursor or recolour.
func printableLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}

// wrapText breaks text into lines of at most width columns, at spaces.
func wrapText(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(printableLine(text)) {
		switch {
		case line == "":
			line = word
		case ansi.StringWidth(line)+1+ansi.StringWidth(word) > width:
			lines = append(lines, line)
			line = word
		default:
			line += " " + word
		}
	}
	return append(lines, line)
}

func short12(sha string) string { return sha[:min(len(sha), 12)] }

func countOf(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
