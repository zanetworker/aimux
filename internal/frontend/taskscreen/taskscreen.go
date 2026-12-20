// Package taskscreen draws aimux's task list and a task's screen as text, coloured with ANSI codes when asked:
// the same screen for aimux tasks and the TUI's Tasks view.
package taskscreen

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/mattn/go-runewidth"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

// findingIndent is where a finding's text starts, under its severity and place.
const findingIndent = 6

// minTitle is the fewest columns a cut title keeps; with less room the list drops columns, then cuts nothing.
const minTitle = 16

// Options is how a task is drawn: Width is the columns (0 when piped, which wraps nothing), Color paints with ANSI
// codes, and AllRounds shows every round's findings, not only the last's.
type Options struct {
	Width     int
	Color     bool
	AllRounds bool
	Reviews   []store.Review // every review, for AllRounds
	HomeDir   string         // shown as ~ in paths; "" shows them whole
}

// Home writes the owner's home folder in s as ~, as a shell reads it back.
func (o Options) Home(s string) string {
	if o.HomeDir == "" {
		return s
	}
	return strings.ReplaceAll(s, o.HomeDir+string(filepath.Separator), "~"+string(filepath.Separator))
}

// styleCyan marks what can be acted on: file places and commands.
const styleCyan = "36"

// labelWidth is the column the values of Branch, Worktree and the command lists start at.
const labelWidth = 10

// WriteDetail prints the task screen: its title and facts, the issue, why it is in its state, its branch,
// its rounds and what they cost, the open findings, how to read the change and what the owner can do next.
func WriteDetail(out io.Writer, v controller.TaskDetail, o Options) error {
	var b strings.Builder
	t := v.Task
	bold := func(s string) string { return paint(o.Color, styleBold, s) }
	dim := func(s string) string { return paint(o.Color, styleDim, s) }
	section := func(name string) { b.WriteString("\n" + bold(name) + "\n") }
	para := func(text string, indent int) {
		w := o.Width
		if w > 0 {
			w = max(w-indent, minTitle)
		}
		for _, line := range wrapAt(text, w, 0) {
			b.WriteString(strings.Repeat(" ", indent) + line + "\n")
		}
	}

	// Text from the issue, the reviewer and the runner is shown with control characters replaced, so none of it
	// can move the cursor or recolour the screen.
	for _, line := range wrapAt(printable(t.Prompt), o.Width, 0) {
		b.WriteString(bold(line) + "\n")
	}
	facts := fmt.Sprintf("%s#%d · %s · %s · ", t.Repo, t.Issue, t.Kind, t.Priority)
	added := ""
	if !t.CreatedAt.IsZero() {
		added = dim(" · added " + t.CreatedAt.Local().Format("Jan 2"))
	}
	b.WriteString(dim(facts) + paint(o.Color, statusStyleOf(v), v.Status) + added + "\n")

	if desc := strings.TrimSpace(t.Description); desc != "" {
		section("The issue")
		lines := strings.Split(desc, "\n")
		shown := strings.Join(lines[:min(len(lines), 4)], " ")
		para(printable(shown), 2)
		if len(lines) > 4 && t.Issue > 0 {
			b.WriteString("  " + dim(fmt.Sprintf("(the rest: gh issue view %d -R %s)", t.Issue, t.Repo)) + "\n")
		}
	}

	section("Why")
	para(printable(v.Why), 2)

	if v.Branch.Exists {
		st := v.Branch.Stat
		change := fmt.Sprintf("%s on main · %s, %s %s", plural(st.Commits, "commit", "commits"), plural(st.Files, "file", "files"),
			paint(o.Color, styleGreen, fmt.Sprintf("+%d", st.Insertions)), paint(o.Color, styleRed, fmt.Sprintf("−%d", st.Deletions)))
		if v.Branch.StatErr != nil {
			change = dim("what it changes is unknown here (no origin/main?)")
		}
		b.WriteString("\n" + bold(pad("Branch", labelWidth)) + v.Branch.Name + dim(" · ") + change + "\n")
		tip := "tip " + shortSHA(v.Branch.Tip)
		switch v.Reviewed {
		case "": // no review recorded the commit it read
		case v.Branch.Tip:
			tip += dim(", the commit the last review read")
		default:
			tip += ", " + paint(o.Color, styleYellow, "moved since the last review read "+shortSHA(v.Reviewed))
		}
		b.WriteString(pad("", labelWidth) + tip + "\n")
	} else {
		b.WriteString("\n" + bold(pad("Branch", labelWidth)) + v.Branch.Name + dim(" · not in this clone") + "\n")
	}
	if v.Branch.Worktree != "" {
		b.WriteString(bold(pad("Worktree", labelWidth)) + o.Home(v.Branch.Worktree) + "\n")
	}

	if len(v.Rounds) > 0 {
		section("Rounds")
		rows := [][2]string{}
		for _, r := range v.Rounds {
			commit := shortSHA(r.Fix.Commit)[:min(8, len(r.Fix.Commit))]
			if commit == "" {
				commit = dim("no commit recorded")
			}
			model := ModelName(r.Fix.Model)
			if model == "" {
				model = dim("model not recorded")
			}
			fix := fmt.Sprintf("%s · %s · %s", model, commit, dollars(r.Fix.Cost))
			review := dim("waiting for its review")
			if r.Review != nil {
				review = fmt.Sprintf("%s · %s · %s", ModelName(r.Review.Model), dollars(r.Review.Cost), r.Verdict) + counts(r.Counts, o.Color)
			}
			rows = append(rows, [2]string{fmt.Sprintf("%d  %s", r.N, fix), review})
		}
		w := 0
		for _, row := range rows {
			w = max(w, visibleWidth(row[0]))
		}
		for _, row := range rows {
			b.WriteString("  " + row[0] + strings.Repeat(" ", w-visibleWidth(row[0])+3) + row[1] + "\n")
		}
		spent := dollars(v.Spent)
		if !v.Spent.Priced {
			spent = "unknown" // the ledger holds none of these sessions
		}
		b.WriteString("  " + dim(fmt.Sprintf("Spent %s over %s", spent, plural(v.Sessions, "session", "sessions"))) + "\n")
	}

	rounds := []struct {
		n     int
		found []controller.TaskFinding
	}{{v.OpenRound, v.Open}}
	if o.AllRounds {
		rounds = rounds[:0]
		for _, r := range o.Reviews {
			var found []controller.TaskFinding
			for _, f := range r.Findings {
				found = append(found, controller.TaskFinding{Finding: f})
			}
			rounds = append(rounds, struct {
				n     int
				found []controller.TaskFinding
			}{r.Round, found})
		}
	}
	for _, r := range rounds {
		if len(r.found) == 0 {
			continue
		}
		section(fmt.Sprintf("Findings of round %d", r.n))
		for _, f := range r.found {
			fmt.Fprintf(&b, "  %s  %s\n", paint(o.Color, severityStyle(f.Severity), printable(f.Severity)),
				paint(o.Color, styleCyan, fmt.Sprintf("%s:%d", printable(f.File), f.Line)))
			para(printable(f.Summary), findingIndent)
			if f.Show != "" {
				b.WriteString(strings.Repeat(" ", findingIndent) + dim("→ "+printable(f.Show)) + "\n")
			}
		}
	}
	if !o.AllRounds && len(v.Rounds) > 1 && len(v.Open) > 0 {
		b.WriteString("  " + dim("Every round's findings: aimux tasks get "+t.ID+" --rounds") + "\n")
	}

	commands := func(name string, list []controller.TaskCommand) {
		if len(list) == 0 {
			return
		}
		section(name)
		w := 0
		for _, c := range list {
			w = max(w, runewidth.StringWidth(c.Label))
		}
		for _, c := range list {
			c.Command = o.Home(c.Command)
			if o.Width > 0 && 2+w+2+runewidth.StringWidth(c.Command) > o.Width {
				b.WriteString("  " + c.Label + "\n    " + paint(o.Color, styleCyan, c.Command) + "\n") // whole, so it can be copied
				continue
			}
			b.WriteString("  " + c.Label + strings.Repeat(" ", w-runewidth.StringWidth(c.Label)+2) + paint(o.Color, styleCyan, c.Command) + "\n")
		}
	}
	commands("Read it", v.Read)
	commands("What you can do", v.Actions)
	_, err := io.WriteString(out, b.String())
	return err
}

// colourCode is an ANSI colour sequence, which takes no columns on a terminal.
var colourCode = regexp.MustCompile("\x1b\\[[0-9;]*m")

// visibleWidth is the columns s takes on a terminal.
func visibleWidth(s string) int { return runewidth.StringWidth(colourCode.ReplaceAllString(s, "")) }

// statusStyleOf colours a task's status as the list does, and a task whose approval no longer covers it yellow.
func statusStyleOf(v controller.TaskDetail) string {
	if v.Moved {
		return styleYellow
	}
	return statusStyle(v.Task.Status)
}

// counts is a review's findings by severity, " · 1 P1 1 P3", P0 and P1 in red.
func counts(c [4]int, color bool) string {
	var parts []string
	for i, n := range c {
		if n == 0 {
			continue
		}
		sev := fmt.Sprintf("P%d", i)
		parts = append(parts, paint(color, severityStyle(sev), fmt.Sprintf("%d %s", n, sev)))
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, ", ")
}

// dollars is a spend in dollars, ≥ when part of it is not known, - when none of it is.
func dollars(p controller.Price) string {
	switch {
	case !p.Priced:
		return "-"
	case p.Floor:
		return fmt.Sprintf("≥$%.2f", p.USD)
	}
	return fmt.Sprintf("$%.2f", p.USD)
}

// ModelName is a model without its engine: vertex:claude-opus-5-5 is claude-opus-5-5.
func ModelName(model string) string {
	if _, name, ok := strings.Cut(model, ":"); ok {
		return name
	}
	return model
}

func shortSHA(sha string) string { return sha[:min(len(sha), 12)] }

func pad(s string, w int) string { return s + strings.Repeat(" ", max(w-runewidth.StringWidth(s), 1)) }

// WriteRound prints one review round (see writeRoundTo); aimux tasks start prints the round it ran.
func WriteRound(out io.Writer, r store.Review, width int, color bool) error {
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

// WriteList prints aimux tasks: a line per task (its status from words when given there), its columns aligned by display width (colour codes take
// none), the issue as #N when every task is in one repository. On a terminal the title is cut at a word to fit;
// when the other columns leave it less than minTitle, kind and priority are dropped first. Only when no column is
// left for it at all is it printed whole.
func WriteList(out io.Writer, tasks []task.Task, words map[string]string, width int, color bool) error {
	word := func(t task.Task) string {
		if w, ok := words[t.ID]; ok {
			return w
		}
		return controller.TaskStatusWord(t.Status)
	}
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
		{"STATUS", word, false},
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
		style := statusStyle(t.Status)
		if word(t) != controller.TaskStatusWord(t.Status) { // an approval that no longer covers its branch
			style = styleYellow
		}
		line(cells, style, t.Prompt)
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

// The ANSI styles the screen uses.
const (
	styleDim    = "2"
	styleBold   = "1"
	styleGreen  = "32"
	styleRed    = "31"
	styleYellow = "33"
)

// paint wraps s in style when on.
func paint(on bool, style, s string) string {
	if !on || style == "" || s == "" {
		return s
	}
	return "\x1b[" + style + "m" + s + "\x1b[0m"
}

// printable replaces control characters, so text from an issue, a reviewer or a runner can neither move the cursor
// nor recolour the screen.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// plural is n with its noun.
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// wrapWords breaks text into lines of at most width columns, the lines after the first indented by hang.
func wrapWords(text string, width, hang int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case runewidth.StringWidth(line)+1+runewidth.StringWidth(word) > width:
			lines = append(lines, line)
			line = strings.Repeat(" ", hang) + word
		default:
			line += " " + word
		}
	}
	return append(lines, line)
}
