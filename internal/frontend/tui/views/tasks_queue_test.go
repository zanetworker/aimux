package views

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task"
)

func queueFixture() ([]task.Task, map[string]string) {
	tasks := []task.Task{
		{ID: "t-aaa", Repo: "zanetworker/aimux", Issue: 348, Prompt: "System view: footer says Esc:back", Status: task.StatusInProgress, Priority: task.P2, Kind: task.KindBug},
		{ID: "t-bbb", Repo: "zanetworker/aimux", Issue: 12, Prompt: "Starred list keys", Status: task.StatusBlocked, Priority: task.P1, Kind: task.KindBug},
	}
	return tasks, map[string]string{"t-aaa": "ready for review", "t-bbb": "needs you"}
}

func detailOf(t task.Task, why string) controller.TaskDetail {
	return controller.TaskDetail{Task: t, Status: "needs you", Why: why}
}

func stripped(s string) string { return ansi.Strip(s) }

func TestTasksView_TheQueueAndKubernetesHaveTheirOwnSections(t *testing.T) {
	v := NewTasksView()
	v.SetSize(120, 30)
	q, words := queueFixture()
	v.SetQueue(q, words)
	out := stripped(v.View())
	for _, want := range []string{"On this machine", "ready for review", "#348", "System view: footer says Esc:back", "needs you", "#12"} {
		if !strings.Contains(out, want) {
			t.Errorf("the queue section lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Kubernetes") {
		t.Errorf("a Kubernetes section with Kubernetes off and no tasks there:\n%s", out)
	}
	v.SetTasks([]task.Task{{ID: "k1", Prompt: "Research LangGraph", Status: task.StatusPending}})
	out = stripped(v.View())
	if !strings.Contains(out, "Kubernetes (agents)") || !strings.Contains(out, "Research LangGraph") {
		t.Errorf("the Kubernetes section is missing:\n%s", out)
	}
	if strings.Index(out, "On this machine") > strings.Index(out, "Kubernetes (agents)") {
		t.Errorf("the queue is not first:\n%s", out)
	}
}

func TestTasksView_AnEmptyQueueSaysHowToAddOne(t *testing.T) {
	v := NewTasksView()
	v.SetSize(120, 30)
	if out := stripped(v.View()); !strings.Contains(out, "No tasks yet") || !strings.Contains(out, "aimux tasks create <issue>") {
		t.Errorf("empty view:\n%s", out)
	}
	v.SetKubernetes(true)
	if out := stripped(v.View()); !strings.Contains(out, "Kubernetes (agents)") {
		t.Errorf("with Kubernetes on, its section shows even when empty:\n%s", out)
	}
}

func TestTasksView_TheCursorCrossesTheSections(t *testing.T) {
	v := NewTasksView()
	q, words := queueFixture()
	v.SetQueue(q, words)
	v.SetTasks([]task.Task{{ID: "k1", Prompt: "k8s one", Status: task.StatusPending}})
	if v.SelectedQueueID() != "t-aaa" || v.Selected() != nil {
		t.Fatalf("first row: queue %q, k8s %v", v.SelectedQueueID(), v.Selected())
	}
	v.HandleKey("j")
	v.HandleKey("j")
	if v.SelectedQueueID() != "" || v.Selected() == nil || v.Selected().ID != "k1" {
		t.Fatalf("third row: queue %q, k8s %v", v.SelectedQueueID(), v.Selected())
	}
	v.HandleKey("j") // past the end: stays
	if v.Selected() == nil || v.Selected().ID != "k1" {
		t.Error("the cursor left the list")
	}
	v.HandleKey("g")
	if v.SelectedQueueID() != "t-aaa" {
		t.Errorf("g: %q", v.SelectedQueueID())
	}
	v.HandleKey("G")
	if v.Selected() == nil || v.Selected().ID != "k1" {
		t.Error("G did not reach the last row")
	}
}

func TestTasksView_ASelectionOutlivesARefresh(t *testing.T) {
	v := NewTasksView()
	q, words := queueFixture()
	v.SetQueue(q, words)
	v.HandleKey("j") // t-bbb
	v.SetQueue([]task.Task{q[1], q[0]}, words)
	if v.SelectedQueueID() != "t-bbb" {
		t.Errorf("after the order changed: %q, want t-bbb", v.SelectedQueueID())
	}
	v.SetQueue(q[:1], words) // t-bbb gone: the nearest row
	if v.SelectedQueueID() != "t-aaa" {
		t.Errorf("after the selected task went: %q", v.SelectedQueueID())
	}
}

func TestTasksView_TheSelectedTaskShowsBesideTheListWhenThereIsRoom(t *testing.T) {
	v := NewTasksView()
	q, words := queueFixture()
	v.SetQueue(q, words)
	v.SetDetail(detailOf(q[0], "Its fix is ready; a review comes next."))
	v.SetSize(140, 30)
	out := stripped(v.View())
	if !strings.Contains(out, "Its fix is ready") {
		t.Errorf("wide: no detail beside the list:\n%s", out)
	}
	for _, line := range strings.Split(v.View(), "\n") {
		if w := ansi.StringWidth(line); w > 140 {
			t.Errorf("a line is %d columns wide, over 140: %q", w, stripped(line))
		}
	}
	v.SetSize(90, 30)
	if out := stripped(v.View()); strings.Contains(out, "Its fix is ready") {
		t.Errorf("narrow: the detail is squeezed beside the list:\n%s", out)
	}
	// A detail read for another task (the selection moved since) is never shown.
	v.SetSize(140, 30)
	v.HandleKey("j")
	if out := stripped(v.View()); strings.Contains(out, "Its fix is ready") {
		t.Errorf("t-aaa's detail shown with t-bbb selected:\n%s", out)
	}
}

func TestTasksView_EnterOpensTheTaskAndEscClosesIt(t *testing.T) {
	v := NewTasksView()
	v.SetSize(90, 12)
	q, words := queueFixture()
	v.SetQueue(q, words)
	long := make([]string, 200) // wraps to far more lines than the view's 12
	for i := range long {
		long[i] = fmt.Sprintf("reason%03d", i)
	}
	v.SetDetail(detailOf(q[0], strings.Join(long, " ")))
	if !v.OpenDetail() || !v.DetailOpen() {
		t.Fatal("Enter on a queue task with its detail read did not open it")
	}
	first := stripped(v.View())
	if !strings.Contains(first, "System view: footer says Esc:back") || strings.Contains(first, "Starred list keys") {
		t.Errorf("the open task is not shown alone:\n%s", first)
	}
	v.HandleKey("j")
	if stripped(v.View()) == first {
		t.Error("j did not scroll the open task")
	}
	v.HandleKey("k")
	if stripped(v.View()) != first {
		t.Error("k did not scroll back")
	}
	v.CloseDetail()
	if v.DetailOpen() || !strings.Contains(stripped(v.View()), "Starred list keys") {
		t.Error("Esc did not go back to the list")
	}
	// Nothing to open: a Kubernetes row, or a task whose detail is not read yet.
	v.HandleKey("j") // t-bbb, no detail read
	if v.OpenDetail() {
		t.Error("opened a task whose detail is not read")
	}
}

// A list taller than the view scrolls with the cursor, through both sections.
func TestTasksView_ALongListKeepsTheSelectionOnScreen(t *testing.T) {
	v := NewTasksView()
	v.SetSize(90, 10)
	var q []task.Task
	words := map[string]string{}
	for i := range 20 {
		q = append(q, task.Task{ID: fmt.Sprintf("t-%02d", i), Issue: i, Prompt: fmt.Sprintf("queue task %02d", i), Status: task.StatusPending})
		words[q[i].ID] = "waiting"
	}
	v.SetQueue(q, words)
	v.SetTasks([]task.Task{{ID: "k1", Prompt: "the kubernetes task", Status: task.StatusPending}})
	lines := func() []string { return strings.Split(stripped(v.View()), "\n") }
	if n := len(lines()); n > 10 {
		t.Fatalf("the view is %d lines, over its 10", n)
	}
	v.HandleKey("G")
	if out := strings.Join(lines(), "\n"); !strings.Contains(out, "the kubernetes task") || len(lines()) > 10 {
		t.Errorf("G: the last row is not on screen:\n%s", out)
	}
	v.HandleKey("g")
	for range 15 {
		v.HandleKey("j")
	}
	if out := strings.Join(lines(), "\n"); !strings.Contains(out, "queue task 15") {
		t.Errorf("the 16th queue row, selected, is not on screen:\n%s", out)
	}
}

// Only an approval checked against its branch counts as ready to merge, and only it is painted so.
func TestTasksView_OnlyACheckedApprovalIsReady(t *testing.T) {
	v := NewTasksView()
	v.SetSize(120, 20)
	approved := task.Task{ID: "t-a", Issue: 1, Prompt: "approved one", Status: task.StatusApproved}
	v.SetQueue([]task.Task{approved}, map[string]string{"t-a": "approved, not checked here"})
	if out := stripped(v.View()); strings.Contains(out, "ready to merge") {
		t.Errorf("an approval not checked here counted as ready:\n%s", out)
	}
	v.SetQueue([]task.Task{approved}, map[string]string{"t-a": "ready to merge"})
	if out := stripped(v.View()); !strings.Contains(out, "1 ready to merge") {
		t.Errorf("a checked approval is not counted:\n%s", out)
	}
}

// A title with line breaks takes one row, so the window over the list stays on the selected row.
func TestTasksView_ATitleWithLineBreaksTakesOneRow(t *testing.T) {
	v := NewTasksView()
	v.SetSize(90, 30)
	v.SetTasks([]task.Task{{ID: "k1", Prompt: "first line\nsecond line\nthird", Status: task.StatusPending}})
	v.SetQueue([]task.Task{{ID: "t-1", Issue: 1, Prompt: "queue\ntitle", Status: task.StatusPending}}, map[string]string{"t-1": "waiting"})
	out := stripped(v.View())
	if strings.Contains(out, "\nsecond line") || strings.Contains(out, "\ntitle") {
		t.Errorf("a title broke its row:\n%s", out)
	}
}

// SelectedQueueTask is the highlighted queue task itself, and nil on a Kubernetes row or an empty list.
func TestTasksView_SelectedQueueTask(t *testing.T) {
	v := NewTasksView()
	if v.SelectedQueueTask() != nil {
		t.Error("an empty list has a selected task")
	}
	q, words := queueFixture()
	v.SetQueue(q, words)
	v.SetTasks([]task.Task{{ID: "k1", Prompt: "k8s", Status: task.StatusPending}})
	if got := v.SelectedQueueTask(); got == nil || got.ID != "t-aaa" {
		t.Errorf("first row: %+v", got)
	}
	v.HandleKey("j")
	if got := v.SelectedQueueTask(); got == nil || got.ID != "t-bbb" {
		t.Errorf("last queue row: %+v", got)
	}
	v.HandleKey("j")
	if got := v.SelectedQueueTask(); got != nil {
		t.Errorf("a Kubernetes row: %+v", got)
	}
}
