package tui

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task"
)

// taskAction is an action on a queue task waiting for the owner's y: what it does, to which task, and the question
// asked, shown in the header and the footer until it is answered. Any key but y cancels it.
type taskAction struct {
	kind     string // retry, release or drop
	id       string
	question string
}

// taskActionMsg is what an action did.
type taskActionMsg struct {
	kind, id string
	result   controller.TaskActionResult
	err      error
}

// askTaskAction asks before acting on the selected queue task: R retries it (or, running, releases it once its
// runner is gone), D drops it.
func (a App) askTaskAction(key string) (tea.Model, tea.Cmd) {
	t := a.tasksView.SelectedQueueTask()
	if t == nil {
		a.statusHint = "R and D act on a task on this machine"
		return a, nil
	}
	name := fmt.Sprintf("#%d (%s)", t.Issue, t.ID)
	switch {
	case key == "D":
		a.taskAction = &taskAction{kind: "drop", id: t.ID, question: "Drop " + name + "? It is never run again; its branch is kept. y:drop  n:cancel"}
	case t.Status == task.StatusClaimed:
		a.taskAction = &taskAction{kind: "release", id: t.ID, question: "Release " + name + "? Only once its runner is gone and nothing of it runs. y:release  n:cancel"}
	default:
		a.taskAction = &taskAction{kind: "retry", id: t.ID, question: "Retry " + name + "? y:retry  n:cancel"}
	}
	return a, nil
}

// answerTaskAction takes the owner's answer: y does the action, any other key cancels it.
func (a App) answerTaskAction(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	act := *a.taskAction
	a.taskAction = nil
	// Only on the Tasks view, with the task asked about still selected: a question never acts where it is not shown.
	if msg.String() != "y" || a.currentView != viewTasks || a.tasksView.DetailOpen() || a.tasksView.SelectedQueueID() != act.id {
		a.statusHint = "Cancelled"
		return a, nil
	}
	a.statusHint = "Working on it…"
	home, place := a.taskHome, a.taskPlace
	return a, func() tea.Msg {
		ctx := context.Background()
		var r controller.TaskActionResult
		var err error
		switch act.kind {
		case "drop":
			r, err = controller.DropTask(ctx, home, place(ctx), act.id)
		default:
			r, err = controller.RetryTask(ctx, home, place(ctx), act.id, act.kind == "release")
		}
		return taskActionMsg{kind: act.kind, id: act.id, result: r, err: err}
	}
}

// taskActionDone says what an action did, and reads the queue again.
func (a App) taskActionDone(msg taskActionMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.err != nil:
		a.statusHint = msg.err.Error()
	case msg.kind == "drop":
		a.statusHint = fmt.Sprintf("%s is dropped: %s", msg.id, msg.result.Note)
	case msg.result.Released:
		a.statusHint = fmt.Sprintf("%s is released and %s again: aimux tasks start", msg.id, msg.result.Status)
	default:
		a.statusHint = fmt.Sprintf("%s is %s again: aimux tasks start", msg.id, msg.result.Status)
	}
	a.stickyHint = true // until the next key: a tick does not wipe what an action did
	a.queueSeq++
	detail := a.readQueueDetail(a.tasksView.SelectedQueueID()) // the screen beside the list too, not only its row
	return a, tea.Batch(a.readQueue(a.queueSeq), detail)
}
