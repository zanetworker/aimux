package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/mattn/go-runewidth"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

// findingIndent is where a finding's text starts, under its severity and place.
const findingIndent = 6

// minTitle is the fewest columns a cut title keeps; with less room the list drops columns, then cuts nothing.
const minTitle = 16

// writeTaskDetail prints a task the way aimux tasks get shows it: its title, its repository and issue, kind,
// priority and status, a block per review round, then what to do next with the command on a line of its own.
// width is the terminal's columns, 0 when piped, which wraps nothing; color paints only on a terminal.
func writeTaskDetail(out io.Writer, t task.Task, reviews []store.Review, width int, color bool) error {
	var b strings.Builder
	for _, line := range wrapAt(t.Prompt, width, 0) {
		b.WriteString(paint(color, styleBold, line) + "\n")
	}
	facts := fmt.Sprintf("%s#%d · %s · %s · ", t.Repo, t.Issue, t.Kind, t.Priority)
	b.WriteString(paint(color, styleDim, facts) + paint(color, statusStyle(t.Status), controller.TaskStatusWord(t.Status)) + "\n\n")

	if len(reviews) == 0 {
		b.WriteString("No reviews yet.\n\n")
	}
	for _, r := range reviews {
		writeRoundTo(&b, r, width, color)
		b.WriteString("\n")
	}
	say, run := controller.TaskNextStep(t)
	for _, line := range wrapAt(say, width, 0) {
		if line != "" {
			b.WriteString(line + "\n")
		}
	}
	if run != "" {
		b.WriteString("  " + run + "\n") // whole, so it can be copied
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// writeRound prints one review round (see writeRoundTo); aimux tasks start prints the round it ran.
func writeRound(out io.Writer, r store.Review, width int, color bool) error {
	var b strings.Builder
	writeRoundTo(&b, r, width, color)
	_, err := io.WriteString(out, b.String())
	return err
}

// writeRoundTo writes one review round: its model, verdict and the commit it reviewed, then each finding's
// severity and place on one line with its text wrapped under them.
func writeRoundTo(b *strings.Builder, r store.Review, width int, color bool) {
	round := fmt.Sprintf("Round %d · %s · %s", r.Round, r.Model, controller.ReviewVerdictWord(string(r.Verdict)))
	if r.Head != "" { // reviews from before the reviewed commit was recorded name none
		round += " · commit " + r.Head[:min(len(r.Head), 12)]
	}
	b.WriteString(paint(color, styleBold, round) + "\n")
	if len(r.Findings) == 0 {
		b.WriteString("  No findings.\n")
	}
	text := width
	if text > 0 {
		text = max(text-findingIndent, minTitle)
	}
	for _, f := range r.Findings {
		fmt.Fprintf(b, "  %s  %s:%d\n", paint(color, severityStyle(f.Severity), f.Severity), f.File, f.Line)
		for _, line := range wrapAt(f.Summary, text, 0) {
			b.WriteString(strings.Repeat(" ", findingIndent) + line + "\n")
		}
	}
}

// wrapAt is wrapWords, except that a width of 0 (piped output) wraps nothing.
func wrapAt(text string, width, hang int) []string {
	if width <= 0 {
		return []string{text}
	}
	return wrapWords(text, width, hang)
}

// statusStyle colours the statuses that ask for the owner: yellow when a task needs them, green when it is ready
// to merge.
func statusStyle(s task.Status) string {
	switch s {
	case task.StatusBlocked:
		return styleYellow
	case task.StatusApproved:
		return styleGreen
	}
	return ""
}

// severityStyle colours a finding by what it does to the task: P0 and P1 block (red), P2 is advice (yellow).
func severityStyle(severity string) string {
	switch severity {
	case "P0", "P1":
		return styleRed
	case "P2":
		return styleYellow
	}
	return styleDim
}

// taskColumn is one column of aimux tasks: its header, each task's cell, and whether a narrow terminal may drop it.
type taskColumn struct {
	header   string
	cell     func(t task.Task) string
	optional bool
}

// writeTaskList prints aimux tasks: a line per task, its columns aligned by display width (colour codes take
// none), the issue as #N when every task is in one repository. On a terminal the title is cut at a word to fit;
// when the other columns leave it less than minTitle, kind and priority are dropped first. Only when no column is
// left for it at all is it printed whole.
func writeTaskList(out io.Writer, tasks []task.Task, width int, color bool) error {
	oneRepo := true
	for _, t := range tasks {
		oneRepo = oneRepo && t.Repo == tasks[0].Repo
	}
	columns := []taskColumn{
		{"ID", func(t task.Task) string { return t.ID }, false},
		{"ISSUE", func(t task.Task) string {
			if oneRepo {
				return fmt.Sprintf("#%d", t.Issue)
			}
			return fmt.Sprintf("%s#%d", t.Repo, t.Issue)
		}, false},
		{"STATUS", func(t task.Task) string { return controller.TaskStatusWord(t.Status) }, false},
		{"PRI", func(t task.Task) string { return string(t.Priority) }, true},
		{"KIND", func(t task.Task) string { return string(t.Kind) }, true},
	}
	const gap = 2
	widthsOf := func(cols []taskColumn) ([]int, int) {
		widths, used := make([]int, len(cols)), 0
		for c, col := range cols {
			widths[c] = runewidth.StringWidth(col.header)
			for _, t := range tasks {
				widths[c] = max(widths[c], runewidth.StringWidth(col.cell(t)))
			}
			used += widths[c] + gap
		}
		return widths, used
	}
	widths, used := widthsOf(columns)
	if width > 0 && width-used < minTitle {
		var kept []taskColumn
		for _, col := range columns {
			if !col.optional {
				kept = append(kept, col)
			}
		}
		columns = kept
		widths, used = widthsOf(columns)
	}
	room := 0 // 0: the title is not cut (piped, or no room left at all)
	if width > 0 && width-used > 0 {
		room = width - used
	}

	var b strings.Builder
	line := func(cells []string, status string, title string) {
		for c, cell := range cells {
			pad := strings.Repeat(" ", widths[c]-runewidth.StringWidth(cell)+gap)
			if columns[c].header == "STATUS" {
				cell = paint(color, status, cell)
			}
			b.WriteString(cell + pad)
		}
		if room > 0 {
			title = cutAtWord(title, room)
		}
		b.WriteString(title + "\n")
	}
	headers := make([]string, len(columns))
	for c, col := range columns {
		headers[c] = col.header
	}
	line(headers, "", "TITLE")
	for _, t := range tasks {
		cells := make([]string, len(columns))
		for c, col := range columns {
			cells[c] = col.cell(t)
		}
		line(cells, statusStyle(t.Status), t.Prompt)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// ellipsis closes a cut title.
const ellipsis = "…"

// cutAtWord cuts text to at most width columns, closing with the ellipsis (which may take two columns), at the end
// of a word when one ends in the second half of what fits.
func cutAtWord(text string, width int) string {
	if runewidth.StringWidth(text) <= width {
		return text
	}
	mark := runewidth.StringWidth(ellipsis)
	if width <= mark {
		return runewidth.Truncate(text, width, "")
	}
	cut := runewidth.Truncate(text, width-mark, "")
	if i := strings.LastIndex(cut, " "); i > len(cut)/2 && !strings.HasPrefix(text[len(cut):], " ") {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ") + ellipsis
}
