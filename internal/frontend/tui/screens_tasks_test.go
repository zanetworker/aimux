package tui

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

// seedQueue puts three tasks in the queue under home: one ready for review, one that needs the owner, one waiting.
// Their dates are fixed, so a screen reads the same on any day.
func seedQueue(t *testing.T, home string) {
	t.Helper()
	ctx := context.Background()
	dir, _ := controller.TaskPaths(home, "")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	add := func(issue int, title string, p task.Priority) task.Task {
		tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: issue, Title: title, Kind: task.KindBug, Priority: p,
			Description: "The footer of the System view says Esc:back while an action preview is open, where Esc cancels."})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	ready := add(348, "System view: footer says Esc:back while an action preview is open", task.P1)
	stuck := add(12, "Starred list: Enter resumes the wrong session", task.P2)
	waiting := add(7, "Costs view: totals include hidden sessions", task.P3)
	next := store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "0f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "vertex:claude-opus-5-5"}
	_, a, err := st.ClaimNext(ctx, next) // the P1
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EndFix(ctx, a.ID, a.Generation, "3f7ef82b85c60ef5b7a46059d0d8eccae1878351"); err != nil {
		t.Fatal(err)
	}
	_, b, err := st.ClaimNext(ctx, next) // the P2
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EndAttemptWith(ctx, b.ID, b.Generation, store.EndBlocked, "the worktree has changes no attempt made (notes.txt)"); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	// Fixed ids too: a task's id is random, and the screen shows it.
	for _, tk := range []task.Task{ready, stuck, waiting} {
		id := fmt.Sprintf("t-%016d", tk.Issue)
		for _, q := range []string{`UPDATE task SET id = ? WHERE id = ?`, `UPDATE attempt SET task = ? WHERE task = ?`,
			`UPDATE review SET task = ? WHERE task = ?`, `UPDATE event SET task = ? WHERE task = ?`} {
			if _, err := db.Exec(q, id, tk.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC).UnixNano()
	for _, q := range []string{`UPDATE task SET created_at = ?`, `UPDATE attempt SET started_at = ?, ended_at = CASE WHEN ended_at = 0 THEN 0 ELSE ? END`} {
		args := []any{at}
		if strings.Count(q, "?") == 2 {
			args = append(args, at)
		}
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
}

// TestScreen_TasksQueue: the queue on this machine, the selected task's screen beside it, and that screen alone
// once opened; Esc goes back to the list before it leaves the view.
func TestScreen_TasksQueue(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.golden("tasks-queue-140x34")
	list := h.screen()

	h.settle(h.press("enter"))
	h.golden("tasks-open-140x34")

	h.settle(h.press("esc"))
	if h.screen() != list {
		t.Errorf("Esc on an open task did not go back to the list:\n%s", h.screen())
	}
	h.settle(h.press("j")) // the next task: its own screen is read and shown
	if !strings.Contains(h.screen(), "notes.txt") {
		t.Errorf("the second task's screen is not shown:\n%s", h.screen())
	}
	h.settle(h.press("esc"))
	if strings.Contains(h.screen(), "On this machine") {
		t.Errorf("Esc on the list did not leave the view:\n%s", h.screen())
	}
}

// On a narrow terminal the list is alone; Enter opens a task.
func TestScreen_TasksQueueNarrow(t *testing.T) {
	h := newHarness(t, 90, 30)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.golden("tasks-queue-90x30")
}

// A task screen read before another is never shown over it: reads of the same task can finish out of order.
func TestTasksQueue_AnOlderScreenReadIsDropped(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	id := h.app.tasksView.SelectedQueueID()
	newer := controller.TaskDetail{Task: task.Task{ID: id}, Status: "ready for review", Why: "the newer read"}
	older := controller.TaskDetail{Task: task.Task{ID: id}, Status: "ready for review", Why: "the older read"}
	h.app.detailSeq += 2
	h.send(queueDetailMsg{detail: newer, seq: h.app.detailSeq})
	h.send(queueDetailMsg{detail: older, seq: h.app.detailSeq - 1})
	if out := h.screen(); !strings.Contains(out, "the newer read") || strings.Contains(out, "the older read") {
		t.Errorf("the older read replaced the newer:\n%s", out)
	}
}

// A screen read for a task that is no longer selected never replaces the selected task's screen.
func TestTasksQueue_AReadForAnotherTaskIsDropped(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	first := h.app.tasksView.SelectedQueueID()
	h.settle(h.press("j")) // the second task, its screen read
	h.app.detailSeq++
	h.send(queueDetailMsg{detail: controller.TaskDetail{Task: task.Task{ID: first}, Why: "the first task's late read"}, seq: h.app.detailSeq})
	if out := h.screen(); strings.Contains(out, "the first task's late read") || !strings.Contains(out, "notes.txt") {
		t.Errorf("a read of the first task replaced the second's screen:\n%s", out)
	}
	h.press("enter")
	if !h.app.tasksView.DetailOpen() {
		t.Error("the selected task's screen was lost: Enter opens nothing")
	}
}
