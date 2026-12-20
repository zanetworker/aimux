package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zanetworker/aimux/internal/controller"
)

// taskDiffMsg is a read of a task's change with its findings; taskPatchMsg one file of it.
type taskDiffMsg struct {
	diff controller.TaskDiff
	err  error
}

type taskPatchMsg struct {
	task, head string // the change the patch is of: a patch of another one is dropped
	file       string // the file asked for, so a failed read is matched to its ask too
	patch      controller.TaskFilePatch
	err        error
}

// readTaskDiff reads queue task id's change from the clone aimux was started in.
func (a App) readTaskDiff(id string) tea.Cmd {
	home, place := a.taskHome, a.taskPlace
	return func() tea.Msg {
		ctx := context.Background()
		d, err := controller.ReadTaskDiff(ctx, home, place(ctx), id)
		return taskDiffMsg{diff: d, err: err}
	}
}

// readTaskRoundDiff reads what queue task id's last fix changed since the review before it.
func (a App) readTaskRoundDiff(id string) tea.Cmd {
	home, place := a.taskHome, a.taskPlace
	return func() tea.Msg {
		ctx := context.Background()
		d, err := controller.ReadTaskRoundDiff(ctx, home, place(ctx), id)
		return taskDiffMsg{diff: d, err: err}
	}
}

// readTaskPatch reads one file of the change d.
func (a App) readTaskPatch(d controller.TaskDiff, file string) tea.Cmd {
	place := a.taskPlace
	return func() tea.Msg {
		ctx := context.Background()
		p, err := controller.ReadTaskFilePatch(ctx, place(ctx), d, file)
		return taskPatchMsg{task: d.ID, head: d.Head, file: file, patch: p, err: err}
	}
}

// openTaskDiff shows a task's change, once read.
func (a App) openTaskDiff(msg taskDiffMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		a.statusHint = "Diff: " + msg.err.Error()
		return a, nil
	}
	if a.currentView != viewTasks || msg.diff.ID != a.tasksView.SelectedQueueID() { // the owner moved on meanwhile
		return a, nil
	}
	a.taskDiffView.SetDiff(msg.diff)
	a.statusHint = ""
	a.taskAction = nil // a question asked on the list is not answered on another screen
	return a.navigateTo(viewTaskDiff, "Task diff")
}

// openTaskPatch opens one file of the change shown, unless the owner left it or the change is another one now.
func (a App) openTaskPatch(msg taskPatchMsg) (tea.Model, tea.Cmd) {
	d := a.taskDiffView.Diff()
	if a.currentView != viewTaskDiff || msg.task != d.ID || msg.head != d.Head || !a.taskDiffView.Wants(msg.file) {
		return a, nil // the owner left, the change is another one now, or another file was asked for since
	}
	if msg.err != nil {
		a.statusHint = "Diff: " + msg.err.Error()
		return a, nil
	}
	a.taskDiffView.SetPatch(msg.patch)
	return a, nil
}
