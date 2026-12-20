package views

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/frontend/taskscreen"
	"github.com/zanetworker/aimux/internal/task"
)

// Columns of the queue section, and the width from which a queue task's screen shows beside the list.
const (
	colQueueStatus = 22
	colQueuePri    = 4
	colQueueIssue  = 7
	splitFrom      = 110 // narrower: the list alone, Enter opens a task
	listShare      = 45  // percent of the width the list keeps beside a task's screen
)

var (
	sectionStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#E5E7EB"))
	queueNeedsStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#F59E0B")) // yellow: needs the owner
	queueReadyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#22C55E")) // green: ready to merge
)

// rows is how many rows the cursor runs over: the queue's, then the Kubernetes tasks'.
func (v *TasksView) rows() int { return len(v.queue) + len(v.tasks) }

// SetQueue gives the view this machine's task queue, each task's status word in words. The selection stays on the
// task it was on when that task is still there, and on the nearest row when it is not.
func (v *TasksView) SetQueue(tasks []task.Task, words map[string]string) {
	queueID, k8s := v.SelectedQueueID(), v.selected
	v.queue, v.words = tasks, words
	switch {
	case queueID != "":
		for i, t := range tasks {
			if t.ID == queueID {
				v.cursor = i
			}
		}
	case k8s != nil:
		for i, t := range v.tasks {
			if t.ID == k8s.ID {
				v.cursor = len(tasks) + i
			}
		}
	}
	if v.cursor >= v.rows() {
		v.cursor = max(0, v.rows()-1)
	}
	v.updateSelected()
	if v.SelectedQueueID() == "" {
		v.open = false
	}
}

// SetKubernetes says whether the Kubernetes environment is on: its section shows, empty or not.
func (v *TasksView) SetKubernetes(on bool) { v.k8sOn = on }

// SetHomeDir is the owner's home folder, written ~ in the paths a task's screen shows.
func (v *TasksView) SetHomeDir(home string) { v.homeDir = home }

// SelectedQueueID is the id of the highlighted queue task, "" on a Kubernetes row or an empty list.
func (v *TasksView) SelectedQueueID() string {
	if v.cursor >= 0 && v.cursor < len(v.queue) {
		return v.queue[v.cursor].ID
	}
	return ""
}

// SelectedQueueTask is the highlighted queue task, nil on a Kubernetes row or an empty list.
func (v *TasksView) SelectedQueueTask() *task.Task {
	if v.cursor >= 0 && v.cursor < len(v.queue) {
		return &v.queue[v.cursor]
	}
	return nil
}

// SetDetail gives the view a queue task's screen; it shows only while that task is the one selected.
func (v *TasksView) SetDetail(d controller.TaskDetail) { v.detail = &d }

// shownDetail is the selected queue task's screen, nil when it is not read yet.
func (v *TasksView) shownDetail() *controller.TaskDetail {
	if id := v.SelectedQueueID(); id != "" && v.detail != nil && v.detail.Task.ID == id {
		return v.detail
	}
	return nil
}

// OpenDetail opens the selected queue task's screen (Enter); false when there is none to open.
func (v *TasksView) OpenDetail() bool {
	if v.shownDetail() == nil {
		return false
	}
	v.open, v.scroll = true, 0
	return true
}

// DetailOpen reports whether a task's screen fills the view, so Esc closes it before it leaves the view.
func (v *TasksView) DetailOpen() bool { return v.open }

// CloseDetail goes back from a task's screen to the list.
func (v *TasksView) CloseDetail() { v.open = false }

// scrollKey moves through an open task's screen.
func (v *TasksView) scrollKey(key string) bool {
	last := max(0, len(v.screenLines(v.width))-v.height)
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

// screenLines is the selected task's screen as aimux tasks get prints it, at width columns.
func (v *TasksView) screenLines(width int) []string {
	d := v.shownDetail()
	if d == nil {
		return nil
	}
	var b strings.Builder
	_ = taskscreen.WriteDetail(&b, *d, taskscreen.Options{Width: max(width-2, 20), Color: true, HomeDir: v.homeDir})
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	for i, l := range lines {
		lines[i] = " " + ansi.Truncate(l, width-1, "…") // a command printed whole may be wider than the pane
	}
	return lines
}

// openView is the selected task's screen alone, from the scrolled-to line.
func (v *TasksView) openView() string {
	lines := v.screenLines(v.width)
	v.scroll = min(v.scroll, max(0, len(lines)-v.height))
	end := len(lines)
	if v.height > 0 {
		end = min(end, v.scroll+v.height)
	}
	return strings.Join(lines[v.scroll:end], "\n")
}

// listView is the queue section, then the Kubernetes section, with the selected queue task's screen beside them
// when the view is wide enough.
func (v *TasksView) listView() string {
	listWidth := v.width
	screen := []string(nil)
	if v.width >= splitFrom && v.shownDetail() != nil {
		listWidth = v.width * listShare / 100
		screen = v.screenLines(v.width - listWidth - 1)
	}
	var b strings.Builder
	queue := v.queueSection(listWidth)
	b.WriteString(queue)
	cursorLine := 0
	if v.cursor < len(v.queue) {
		cursorLine = 2 + v.cursor // under the section's title and the column header
	}
	if v.k8sOn || len(v.tasks) > 0 {
		b.WriteString("\n" + v.renderSummary() + "\n") // the section's title, with its counts
		if v.cursor >= len(v.queue) { // under the queue, a blank line, the title, its rule and its header
			cursorLine = strings.Count(queue, "\n") + 4 + v.cursor - len(v.queue)
		}
		b.WriteString(v.k8sTable())
	}
	list := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if v.height > 0 && len(list) > v.height { // a window over the list that keeps the selected row in it
		start := max(0, min(cursorLine-v.height+1, len(list)-v.height))
		list = list[start : start+v.height]
	}
	if screen == nil {
		for i, l := range list {
			if v.width > 0 {
				list[i] = ansi.Truncate(l, v.width, "…") // the Kubernetes table's columns are fixed
			}
		}
		return strings.Join(list, "\n")
	}
	sep := lipgloss.NewStyle().Foreground(lipgloss.Color("#374151")).Render("│")
	n := len(list)
	if v.height > 0 {
		n = max(n, min(len(screen), v.height))
	} else {
		n = max(n, len(screen))
	}
	out := make([]string, n)
	for i := range n {
		left, right := "", ""
		if i < len(list) {
			left = ansi.Truncate(list[i], listWidth, "…")
		}
		if i < len(screen) {
			right = screen[i]
		}
		out[i] = left + strings.Repeat(" ", max(0, listWidth-ansi.StringWidth(left))) + sep + right
	}
	return strings.Join(out, "\n")
}

// queueSection is this machine's task queue: a line per task with its status word, priority, issue and title.
func (v *TasksView) queueSection(width int) string {
	var b strings.Builder
	b.WriteString(sectionStyle.Render(" On this machine") + v.queueCounts() + "\n")
	if len(v.queue) == 0 {
		b.WriteString(taskPendingStyle.Render("  No tasks yet. Add an issue with: aimux tasks create <issue>") + "\n")
		return b.String()
	}
	header := "  " + padRight("STATUS", colQueueStatus) + padRight("PRI", colQueuePri) + padRight("ISSUE", colQueueIssue) + "TITLE"
	b.WriteString(tableHeaderStyle.Render(padTo(header, width)) + "\n")
	for i, t := range v.queue {
		word := v.words[t.ID]
		if word == "" {
			word = controller.TaskStatusWord(t.Status)
		}
		titleRoom := max(width-2-colQueueStatus-colQueuePri-colQueueIssue, 8)
		plainRow := "  " + padRight(truncate(word, colQueueStatus-1), colQueueStatus) + padRight(string(t.Priority), colQueuePri) +
			padRight(fmt.Sprintf("#%d", t.Issue), colQueueIssue) + truncate(oneLine(t.Prompt), titleRoom)
		if i == v.cursor {
			b.WriteString(agentSelectedStyle.Render(padTo(plainRow, width)) + "\n")
			continue
		}
		b.WriteString("  " + queueWordStyle(t, word).Render(padRight(truncate(word, colQueueStatus-1), colQueueStatus)) +
			plainRow[2+colQueueStatus:] + "\n")
	}
	return b.String()
}

// queueCounts is what of the queue asks for the owner, " · 1 needs you · 1 ready to merge"; "" when nothing does.
func (v *TasksView) queueCounts() string {
	needs, ready := 0, 0
	for _, t := range v.queue {
		switch word := v.words[t.ID]; {
		case t.Status == task.StatusBlocked || word == "changed since review":
			needs++
		case word == controller.TaskStatusWord(task.StatusApproved): // checked against its branch here
			ready++
		}
	}
	out := ""
	if needs > 0 {
		out += queueNeedsStyle.Render(fmt.Sprintf(" · %d need you", needs))
	}
	if ready > 0 {
		out += queueReadyStyle.Render(fmt.Sprintf(" · %d ready to merge", ready))
	}
	return out
}

// queueWordStyle colours a queue task's status as aimux tasks does: yellow when it needs the owner, green when it
// is ready to merge.
func queueWordStyle(t task.Task, word string) lipgloss.Style {
	switch {
	case t.Status == task.StatusBlocked || word == "changed since review":
		return queueNeedsStyle
	case word == controller.TaskStatusWord(task.StatusApproved): // an approval checked against its branch here
		return queueReadyStyle
	}
	return lipgloss.NewStyle()
}

// oneLine is text on one line, its line breaks and runs of spaces made single spaces: a row is one line.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// padTo pads s with spaces to width columns.
func padTo(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}
