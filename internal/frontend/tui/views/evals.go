package views

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
)

// The Evals view's levels: the patterns (its front page), one pattern's corrections, the review queue.
const (
	EvalsPatterns = "patterns"
	EvalsPattern  = "pattern"
	EvalsQueue    = "queue"
	EvalsFix      = "fix" // a failure type's fixes: past ones, notes, the open proposal
)

// evalsWindows are the windows w cycles through; 30d is where the view starts.
var evalsWindows = []struct {
	label  string
	window time.Duration
}{{"7d", 7 * 24 * time.Hour}, {"30d", 30 * 24 * time.Hour}, {"90d", 90 * 24 * time.Hour}, {"all", 0}}

// EvalsView shows corrections patterns first: a row per failure type, Enter opens its corrections with the
// selected one whole below, and the review queue walks every new correction. It holds what the app read for it
// and draws it; the app reads off the UI thread and records decisions through the controller.
type EvalsView struct {
	width, height int
	now           func() time.Time
	window        int // index in evalsWindows

	report  *controller.PatternReport
	cursor  int // on the patterns
	offset  int
	level   string
	pattern controller.Pattern // the open pattern

	items   []evals.Correction
	reviews map[string]evals.Review
	unread  int
	row     int // on the corrections
	rowOff  int
	detail  int // the detail pane's scroll
	marked  map[string]bool
	picking []string // the types offered, while choosing one
	pickRow int
	loaded  bool // corrections read for the open level

	reading bool                          // the selected correction is open to read, full screen
	ctx     *controller.CorrectionContext // its context, once read
	ctxKey  string                        // the correction the context was read for
	advance string                        // a correction just decided while reading: move past it once the list is read again

	fix fixState // the fix page
}

// NewEvalsView starts on the patterns, window 30d, waiting for a reading.
func NewEvalsView() *EvalsView {
	return &EvalsView{now: time.Now, window: 1, level: EvalsPatterns, marked: map[string]bool{}}
}

func (v *EvalsView) SetSize(w, h int)            { v.width, v.height = w, h }
func (v *EvalsView) SetNow(now func() time.Time) { v.now = now }
func (v *EvalsView) Level() string               { return v.level }
func (v *EvalsView) Window() time.Duration       { return evalsWindows[v.window].window }
func (v *EvalsView) DetailOffset() int           { return v.detail }
func (v *EvalsView) Picking() bool               { return v.picking != nil }
func (v *EvalsView) PatternID() string           { return v.pattern.ID }
func (v *EvalsView) CycleWindow()                { v.window = (v.window + 1) % len(evalsWindows) }

// SetPatterns takes a reading of the patterns, keeping the selection on the same pattern when it is still there.
func (v *EvalsView) SetPatterns(r controller.PatternReport) {
	selected := ""
	if v.report != nil && v.cursor < len(v.report.Patterns) {
		selected = v.report.Patterns[v.cursor].ID
	}
	v.report = &r
	v.cursor = 0
	for i, p := range r.Patterns {
		if p.ID == selected {
			v.cursor = i
		}
	}
	if v.level == EvalsPattern {
		for _, p := range r.Patterns {
			if p.ID == v.pattern.ID {
				v.pattern = p
			}
		}
	}
}

// OpenSelected opens the selected pattern; the app then reads its corrections. False when there is none.
func (v *EvalsView) OpenSelected() (string, bool) {
	if v.level != EvalsPatterns || v.report == nil || v.cursor >= len(v.report.Patterns) {
		return "", false
	}
	v.pattern = v.report.Patterns[v.cursor]
	v.enter(EvalsPattern)
	return v.pattern.ID, true
}

// OpenQueue opens the review queue; the app then reads it.
func (v *EvalsView) OpenQueue() { v.enter(EvalsQueue) }

func (v *EvalsView) enter(level string) {
	v.level, v.items, v.reviews, v.loaded = level, nil, nil, false
	v.row, v.rowOff, v.detail, v.picking = 0, 0, 0, nil
	v.marked = map[string]bool{}
	v.reading, v.ctx, v.ctxKey = false, nil, ""
}

// SetCorrections takes the corrections of the open level, keeping the selection on the same correction when it is
// still there (a reviewed correction leaves the queue, so the next one takes its place).
func (v *EvalsView) SetCorrections(list controller.CorrectionList, reviews map[string]evals.Review) {
	selected := ""
	if v.row < len(v.items) {
		selected = v.items[v.row].CaseKey
	}
	v.items, v.reviews, v.unread, v.loaded = list.Items, reviews, list.Unreadable, true
	for i, c := range v.items {
		if c.CaseKey == selected {
			v.row = i
		}
	}
	v.row = min(v.row, max(len(v.items)-1, 0))
	if v.advance != "" && v.picking == nil && v.row < len(v.items) && v.items[v.row].CaseKey == v.advance && v.row+1 < len(v.items) {
		v.row++
	}
	v.advance = ""
	if v.row >= len(v.items) || v.items[v.row].CaseKey != selected {
		v.ctx, v.ctxKey, v.detail = nil, "", 0 // another correction took the row
		v.picking = nil                        // a type chosen now would land on it
	}
	for k := range v.marked {
		if !v.has(k) {
			delete(v.marked, k)
		}
	}
}

func (v *EvalsView) has(key string) bool {
	for _, c := range v.items {
		if c.CaseKey == key {
			return true
		}
	}
	return false
}

// Move moves the selection: the type being chosen, the correction, or the pattern.
func (v *EvalsView) Move(n int) {
	switch {
	case v.picking != nil:
		v.pickRow = clamp(v.pickRow+n, 0, len(v.picking)-1)
	case v.level == EvalsPatterns:
		if v.report != nil {
			v.cursor = clamp(v.cursor+n, 0, len(v.report.Patterns)-1)
		}
	default:
		if row := clamp(v.row+n, 0, len(v.items)-1); row != v.row {
			v.row, v.detail = row, 0
			v.ctx, v.ctxKey = nil, ""
		}
	}
}

func (v *EvalsView) Top()    { v.Move(-1 << 20) }
func (v *EvalsView) Bottom() { v.Move(1 << 20) }

// ScrollDetail scrolls the selected correction's pane; it starts at the top for each correction.
func (v *EvalsView) ScrollDetail(n int) { v.detail = max(0, v.detail+n) }

// ToggleMark marks or unmarks the selected correction, for one decision on several.
func (v *EvalsView) ToggleMark() {
	if v.level == EvalsPatterns || v.row >= len(v.items) {
		return
	}
	key := v.items[v.row].CaseKey
	if v.marked[key] {
		delete(v.marked, key)
	} else {
		v.marked[key] = true
	}
}

func (v *EvalsView) ClearMarks() { v.marked = map[string]bool{} }

// Targets is what a decision applies to: the marked corrections, in list order, else the selected one.
func (v *EvalsView) Targets() []string {
	if key := v.ReadingKey(); key != "" {
		return []string{key} // reading, a decision is about the correction on screen only
	}
	var out []string
	for _, c := range v.items {
		if v.marked[c.CaseKey] {
			out = append(out, c.CaseKey)
		}
	}
	if len(out) == 0 && v.row < len(v.items) && v.level != EvalsPatterns {
		out = []string{v.items[v.row].CaseKey}
	}
	return out
}

// StartTypePick offers the types to choose from; Move picks one, Picked returns it.
func (v *EvalsView) StartTypePick(types []string) {
	if len(types) > 0 {
		v.picking, v.pickRow = types, 0
	}
}

// Picked ends the choice with the highlighted type.
func (v *EvalsView) Picked() (string, bool) {
	if v.picking == nil {
		return "", false
	}
	t := v.picking[v.pickRow]
	v.picking = nil
	return t, true
}

// Back closes a type choice, then a pattern or the queue; false on the patterns, where Esc leaves the view.
func (v *EvalsView) Back() bool {
	switch {
	case v.picking != nil:
		v.picking = nil
	case v.fix.input != "":
		v.fix.input = ""
		v.fix.text.Reset()
	case v.level == EvalsFix:
		v.level, v.fix = EvalsPatterns, fixState{}
	case v.reading:
		v.reading, v.detail = false, 0
	case v.level != EvalsPatterns:
		v.level, v.items, v.marked = EvalsPatterns, nil, map[string]bool{}
	default:
		return false
	}
	return true
}

// View draws the open level, never wider than the screen.
func (v *EvalsView) View() string {
	var lines []string
	switch {
	case v.report == nil:
		lines = []string{healthDimStyle.Render("  Reading your corrections...")}
	case v.level == EvalsPatterns:
		lines = v.patternLines()
	case v.level == EvalsFix:
		lines = v.fixLines()
	case v.reading && v.picking == nil:
		lines = v.readingLines()
	default:
		lines = v.correctionLines()
	}
	if v.width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(v.width)
		for i, l := range lines {
			if lipgloss.Width(l) > v.width {
				lines[i] = fit.Render(l)
			}
		}
	}
	if v.height > 0 && len(lines) > v.height {
		lines = lines[:v.height]
	}
	return strings.Join(lines, "\n")
}

func (v *EvalsView) patternLines() []string {
	r := v.report
	// The counts are the window's; r opens every correction not reviewed yet, whatever its age.
	head := fmt.Sprintf("EVALS · %s (w) · %d corrections · %d not reviewed · r: review queue", v.windowWords(), r.Total, r.New)
	lines := []string{healthTitleStyle.Render(head), ""}
	if len(r.Patterns) == 0 {
		lines = append(lines, healthDimStyle.Render("  No corrections in this window. aimux evals detect reads your finished sessions and records where you corrected the agent."))
		return lines
	}
	labelW := 12
	for _, p := range r.Patterns {
		labelW = max(labelW, len([]rune(p.Label)))
	}
	// Under 100 columns the week strip goes, so the names keep their room.
	// Under 100 columns the week strip goes, under 80 the LAST column too, so the names keep their room.
	strip := v.width == 0 || v.width >= 100
	last := v.width == 0 || v.width >= 80
	fixed := 43 // cursor 2, CORRECTIONS 12, REVIEWED 10, a gap 2, the longest FIX words 18 ("applied · 24 since")
	if strip {
		fixed += 15
	}
	if last {
		fixed += 9
	}
	labelW = min(labelW, max(12, v.width-fixed))
	header := fmt.Sprintf("  %-*s %11s %9s  ", labelW, "PATTERN", "CORRECTIONS", "REVIEWED")
	if strip {
		header += fmt.Sprintf("%-13s  ", "13 WEEKS")
	}
	if last {
		header += fmt.Sprintf("%-8s ", "LAST")
	}
	header += "FIX"
	lines = append(lines, healthDimStyle.Render(header))
	rows := make([]string, len(r.Patterns))
	for i, p := range r.Patterns {
		cursor := "  "
		if i == v.cursor {
			cursor = "❯ "
		}
		// Each cell is padded first and coloured after, so the colour codes never shift a column.
		label := fmt.Sprintf("%-*s", labelW, clipRunes(plain(p.Label), labelW))
		if i == v.cursor {
			label = evalsBold.Render(label)
		}
		reviewed := fmt.Sprintf("%9s", fmt.Sprintf("%d/%d", p.All-p.New, p.All))
		switch {
		case p.New > 0:
			reviewed = systemWarnStyle.Render(reviewed) // waits for you
		case p.All > 0:
			reviewed = healthOKStyle.Render(reviewed) // all reviewed
		default:
			reviewed = healthDimStyle.Render(reviewed)
		}
		row := fmt.Sprintf("%s%s %11d %s  ", cursor, label, p.All, reviewed)
		if strip {
			row += fmt.Sprintf("%-13s  ", controller.WeekStrip(p.Weeks[:]))
		}
		if last {
			row += fmt.Sprintf("%-8s ", controller.Ago(p.Newest, v.now()))
		}
		row += fixStyled(p)
		if p.All == 0 {
			row = healthDimStyle.Render(row) // nothing in the window: listed for its week strip only
		}
		rows[i] = row
	}
	// The table, then a rule and a sentence about the selected row.
	room := v.height - len(lines) - 4
	v.offset = scrollTo(v.offset, v.cursor, len(rows), room)
	end := len(rows)
	if room > 0 {
		end = min(len(rows), v.offset+room)
	}
	lines = append(lines, rows[v.offset:end]...)
	if r.Unreadable > 0 {
		lines = append(lines, healthDimStyle.Render(fmt.Sprintf("  %d lines could not be read and are not counted.", r.Unreadable)))
	}
	if v.cursor < len(r.Patterns) {
		lines = append(lines, healthDimStyle.Render(" "+strings.Repeat("─", max(10, v.width-2))))
		sentence := controller.PatternSentence(r.Patterns[v.cursor], v.windowWords())
		width := max(20, v.width-2)
		for _, l := range strings.Split(lipgloss.NewStyle().Width(width).Render(sentence), "\n") {
			lines = append(lines, " "+strings.TrimRight(l, " "))
		}
	}
	return lines
}

// fixStyled is the FIX column in colour: red while corrections keep coming after the last fix (not holding),
// green when none have, dim for none and for the rows that are not a failure type.
func fixStyled(p controller.Pattern) string {
	text := controller.FixLine(p)
	switch {
	case len(p.Fixes) > 0 && p.Fixes[0].Since > 0:
		return healthFailStyle.Render(text)
	case len(p.Fixes) > 0 && !p.Fixes[0].Settled:
		return text // too new to say it holds: neither red nor green
	case len(p.Fixes) > 0:
		return healthOKStyle.Render(text)
	default:
		return healthDimStyle.Render(text)
	}
}

// windowWords is the window as a reader says it.
func (v *EvalsView) windowWords() string {
	switch evalsWindows[v.window].label {
	case "all":
		return "all time"
	default:
		return "the last " + strings.TrimSuffix(evalsWindows[v.window].label, "d") + " days"
	}
}

// evalsBold marks the selected pattern.
var evalsBold = lipgloss.NewStyle().Bold(true)

func (v *EvalsView) correctionLines() []string {
	var title string
	if v.level == EvalsQueue {
		title = fmt.Sprintf("REVIEW QUEUE · %d of %d new", min(v.row+1, len(v.items)), len(v.items))
	} else {
		title = fmt.Sprintf("%s · %d corrections · %d new", plain(v.pattern.Label), len(v.items), v.newCount())
	}
	if n := len(v.Targets()); len(v.marked) > 0 {
		title += fmt.Sprintf(" · %d marked", n)
	}
	lines := []string{healthTitleStyle.Render(title)}
	if !v.loaded {
		return append(lines, healthDimStyle.Render("  Reading..."))
	}
	if v.unread > 0 {
		lines = append(lines, healthDimStyle.Render(fmt.Sprintf("  %d lines could not be read and are not shown.", v.unread)))
	}
	if len(v.items) == 0 {
		return append(lines, healthDimStyle.Render("  Nothing here in this window."))
	}
	showProject := v.width == 0 || v.width >= 100
	rows := make([]string, len(v.items))
	for i, c := range v.items {
		cursor, mark := "  ", " "
		if i == v.row {
			cursor = "❯ "
		}
		if v.marked[c.CaseKey] {
			mark = "●"
		}
		status := v.status(c)
		project := ""
		if showProject {
			project = fmt.Sprintf("%-16s ", clipRunes(plain(c.Project), 16))
		}
		saidW := max(10, v.width-len([]rune(cursor))-2-13-len([]rune(project))-10)
		rows[i] = fmt.Sprintf("%s%s %-12s %s%-*s  %s", cursor, mark, c.CapturedAt.Local().Format("Jan 02 15:04"), project, saidW,
			clipRunes(plain(controller.SaidText(c.Said.Text)), saidW), statusStyled(status))
	}
	listRoom := max(3, (v.height-3)/2)
	v.rowOff = scrollTo(v.rowOff, v.row, len(rows), listRoom)
	lines = append(lines, rows[v.rowOff:min(len(rows), v.rowOff+listRoom)]...)
	sep := strings.Repeat("─", max(10, v.width-2))
	lines = append(lines, healthDimStyle.Render(" "+sep))
	detailRoom := v.height - len(lines)
	if v.height == 0 {
		detailRoom = 1 << 20
	}
	pane := v.detailLines()
	v.detail = min(v.detail, max(0, len(pane)-detailRoom))
	lines = append(lines, pane[v.detail:min(len(pane), v.detail+max(0, detailRoom))]...)
	return lines
}

func (v *EvalsView) newCount() int {
	n := 0
	for _, c := range v.items {
		if v.reviews[c.CaseKey].Verdict == "" {
			n++
		}
	}
	return n
}

func (v *EvalsView) status(c evals.Correction) string {
	switch v.reviews[c.CaseKey].Verdict {
	case evals.VerdictKeep:
		return "kept"
	case evals.VerdictDrop:
		return "dropped"
	}
	return "new"
}

// detailLines is the selected correction whole, or the types to choose from.
func (v *EvalsView) detailLines() []string {
	if v.picking != nil {
		out := []string{healthTitleStyle.Render(" CHOOSE A TYPE   Enter picks · Esc cancels")}
		for i, t := range v.picking {
			cursor := "   "
			if i == v.pickRow {
				cursor = " ❯ "
			}
			out = append(out, cursor+plain(t))
		}
		return out
	}
	if v.row >= len(v.items) {
		return nil
	}
	c := v.items[v.row]
	ft := "no type yet"
	if c.FailureType != nil {
		ft = *c.FailureType
	}
	if c.Kind == evals.KindPreference {
		ft = "preference"
	}
	proposed := ""
	if v.reviews[c.CaseKey].By == "sort" { // sort only retypes; any decision of the owner's makes the owner the latest
		proposed = systemWarnStyle.Render(" (proposed)") // sort's proposal, until the owner confirms it (y) or corrects it (t)
	}
	out := []string{healthDimStyle.Render(fmt.Sprintf(" %s · %s · %s", c.CapturedAt.Local().Format("Jan 02 2006 15:04"), plain(c.Project), plain(ft))) +
		proposed + healthDimStyle.Render(" · session "+plain(c.SessionID))}
	textW := max(20, v.width-14)
	for _, part := range []struct{ label, text string }{
		{"YOU ASKED", controller.SaidText(c.Request)}, {"AGENT SAID", c.WrongResponse.Excerpt}, {"YOU SAID", controller.SaidText(c.Said.Text)},
	} {
		wrapped := strings.Split(lipgloss.NewStyle().Width(textW).Render(strings.Join(strings.Fields(plain(part.text)), " ")), "\n")
		for i, l := range wrapped {
			label := ""
			if i == 0 {
				label = part.label
			}
			out = append(out, fmt.Sprintf(" %-11s %s", label, strings.TrimRight(l, " ")))
		}
	}
	return out
}

// scrollTo is the first row to draw so that row stays in a window of room rows.
func scrollTo(offset, row, rows, room int) int {
	if room <= 0 || rows <= room {
		return 0
	}
	offset = min(offset, row)
	offset = max(offset, row-room+1)
	return clamp(offset, 0, rows-room)
}

func clamp(n, lo, hi int) int {
	if hi < lo {
		return lo
	}
	return max(lo, min(n, hi))
}

// SelectedSession is the session of the selected correction, for s (its timeline).
func (v *EvalsView) SelectedSession() string {
	if v.level == EvalsPatterns || v.row >= len(v.items) {
		return ""
	}
	return v.items[v.row].SessionID
}

// statusStyled colours a correction's state: new waits for you (amber), kept is settled (green), dropped is out
// of every count (dim).
func statusStyled(status string) string {
	switch status {
	case "new":
		return systemWarnStyle.Render(status)
	case "kept":
		return healthOKStyle.Render(status)
	}
	return healthDimStyle.Render(status)
}
