package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zanetworker/aimux/internal/controller"
)

// queueBoardMsg is a read of this machine's task queue; seq orders the reads, so an older one never replaces a
// newer one.
type queueBoardMsg struct {
	board controller.TaskBoard
	seq   int
	err   error
}

// queueDetailMsg is a read of one queue task's screen; seq orders the reads like queueBoardMsg's.
type queueDetailMsg struct {
	detail controller.TaskDetail
	seq    int
	err    error
}

// openTasks opens the Tasks view and reads both of its sources: the Kubernetes tasks now, as before, and the
// queue off the UI thread.
func (a App) openTasks() (tea.Model, tea.Cmd) {
	m, _ := a.navigateTo(viewTasks, "Tasks")
	a = m.(App)
	a.refreshTasks()
	a.tasksView.SetHomeDir(a.taskHome)
	a.queueSeq++
	detail := a.readQueueDetail(a.tasksView.SelectedQueueID())
	return a, tea.Batch(a.readQueue(a.queueSeq), detail)
}

// taskPlace is the clone aimux was started in, when it is one: approvals and branches are read there.
func (a App) taskPlace(ctx context.Context) controller.TaskPlace {
	place, _ := controller.TaskPlaceOf(ctx, a.launchDir, controller.GitOrigin) // none: listed, nothing checked
	return place
}

// readQueue reads the task queue kept under the app's home.
func (a App) readQueue(seq int) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		board, err := controller.ReadTaskBoard(ctx, a.taskHome, a.taskPlace(ctx))
		return queueBoardMsg{board: board, seq: seq, err: err}
	}
}

// readQueueDetail reads queue task id's screen, with what it cost; none for "". It numbers the read, so the app it
// returns is the one to keep.
func (a *App) readQueueDetail(id string) tea.Cmd {
	if id == "" {
		return nil
	}
	a.detailSeq++
	seq, home, place := a.detailSeq, a.taskHome, a.taskPlace
	return func() tea.Msg {
		ctx := context.Background()
		d, err := controller.ReadTaskScreenAt(ctx, home, place(ctx), id, true)
		return queueDetailMsg{detail: d, seq: seq, err: err}
	}
}

// applyDetail takes a task screen read, unless a newer read is already shown or it is of a task no longer selected
// (it would replace the selected task's screen).
func (a App) applyDetail(msg queueDetailMsg) (tea.Model, tea.Cmd) {
	if msg.seq < a.detailShown || msg.err != nil || msg.detail.Task.ID != a.tasksView.SelectedQueueID() {
		return a, nil
	}
	a.detailShown = msg.seq
	a.tasksView.SetDetail(msg.detail)
	return a, nil
}

// applyQueue takes a queue read, unless a newer one is already shown; it reads the screen of the task selected
// after it when the selection moved to another task.
func (a App) applyQueue(msg queueBoardMsg) (tea.Model, tea.Cmd) {
	if msg.seq < a.queueShown {
		return a, nil
	}
	a.queueShown = msg.seq
	if msg.err != nil {
		a.statusHint = "Tasks: " + msg.err.Error()
		return a, nil
	}
	before := a.tasksView.SelectedQueueID()
	a.tasksView.SetQueue(msg.board.Tasks, msg.board.Words)
	if after := a.tasksView.SelectedQueueID(); after != before {
		cmd := a.readQueueDetail(after)
		return a, cmd
	}
	return a, nil
}
