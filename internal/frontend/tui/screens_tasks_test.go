package tui

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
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

// gitForTests is git, found before any harness empties PATH.
var gitForTests, _ = exec.LookPath("git")

// diffClone makes the clone a task diff is read from: origin on GitHub, main, and the task's branch changing a.go
// with a review at its tip that found two things on it, one on a line the change shows. Its commits have fixed
// dates, so their ids, which the screens show, are the same on every run.
func diffClone(t *testing.T, home string) string {
	t.Helper()
	gitPath := gitForTests
	if gitPath == "" {
		t.Fatal("git is not installed, and a task's diff is read with it")
	}
	clone := filepath.Join(t.TempDir(), "aimux")
	if err := os.MkdirAll(clone, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(gitPath)+string(os.PathListSeparator)+os.Getenv("PATH"))
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(gitPath, args...) // #nosec G204 -- fixed test commands
		cmd.Dir = clone
		cmd.Env = append(worktree.CleanGitEnv(os.Environ()), "GIT_AUTHOR_DATE=2026-12-18T09:00:00Z", "GIT_COMMITTER_DATE=2026-12-18T09:00:00Z")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(clone, "a.go"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	git("remote", "add", "origin", "https://github.com/zanetworker/aimux.git")
	write("package app\n\nfunc one() {}\n\nfunc two() {}\n")
	git("add", ".")
	git("commit", "-qm", "base")
	git("update-ref", "refs/remotes/origin/main", "HEAD")

	ctx := context.Background()
	dir, _ := controller.TaskPaths(home, "")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 348, Title: "System view: footer says Esc:back", Kind: task.KindBug, Priority: task.P1})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	id := "t-0000000000000348"
	db, err := sql.Open("sqlite", filepath.Join(dir, store.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE task SET id = ?, created_at = ? WHERE id = ?`, id, time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC).UnixNano(), tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE event SET task = ? WHERE task = ?`, id, tk.ID); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	git("checkout", "-q", "-b", "task/"+id)
	write("package app\n\nfunc one() {}\n\nfunc two() { panic(\"todo\") }\n")
	git("commit", "-qam", "fix")
	tip := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	if st, err = store.Open(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	n := store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "0f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "vertex:claude-opus-5-5"}
	_, a, _ := st.ClaimNext(ctx, n)
	_ = st.EndFix(ctx, a.ID, a.Generation, tip)
	n.Step, n.Model = store.StepReview, "codex:gpt-6.3-astra"
	_, r, _ := st.ClaimNext(ctx, n)
	if _, err := st.EndReview(ctx, r.ID, r.Generation, tip, []store.Finding{
		{Severity: "P1", File: "a.go", Line: 5, Summary: "two() panics: the task asks for the footer to change, not this"},
		{Severity: "P2", File: "a.go", Line: 40, Summary: "a line the change does not show"},
	}); err != nil {
		t.Fatal(err)
	}
	return clone
}

// TestScreen_TaskDiff: d on a task shows its change's files with their findings; Enter opens a file with each
// finding's severity at its line, n shows the next one's summary; Esc goes back a step at a time.
func TestScreen_TaskDiff(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.app.launchDir = diffClone(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.settle(h.press("d"))
	h.golden("taskdiff-files-120x30")
	h.settle(h.press("enter"))
	h.settle(h.press("n"))
	h.golden("taskdiff-file-120x30")
	h.settle(h.press("esc"))
	if !strings.Contains(h.screen(), "a.go") || strings.Contains(h.screen(), "panic") {
		t.Errorf("Esc in a file did not go back to the files:\n%s", h.screen())
	}
	h.settle(h.press("esc"))
	if !strings.Contains(h.screen(), "On this machine") {
		t.Errorf("Esc on the files did not go back to the Tasks view (view %d):\n%s", h.app.currentView, h.screen())
	}
}

// A patch read for a file the owner has left is dropped: it never opens over what they went to.
func TestTaskDiff_APatchForAFileLeftIsDropped(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.app.launchDir = diffClone(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.settle(h.press("d"))
	d := h.app.taskDiffView.Diff()
	h.press("enter")                                                                                                    // asks for a.go; the read is not run
	h.send(taskPatchMsg{task: d.ID, head: d.Head, file: "other.go", patch: controller.TaskFilePatch{Path: "other.go"}}) // an earlier ask
	if h.app.taskDiffView.InFile() {
		t.Error("a patch read for another file than the one asked for last opened")
	}
	h.send(taskPatchMsg{task: d.ID, head: d.Head, file: "a.go", err: errors.New("git diff: the disk is full")})
	if h.app.taskDiffView.InFile() || !strings.Contains(h.screen(), "the disk is full") {
		t.Errorf("a failed read of the file asked for does not say why:\n%s", h.screen())
	}
	h.send(taskPatchMsg{task: d.ID, head: d.Head, file: "a.go", patch: controller.TaskFilePatch{Path: "a.go"}})
	if !h.app.taskDiffView.InFile() {
		t.Error("the patch asked for did not open")
	}
}

// TestScreen_TaskRound: r on a task shows what its last fix changed since the review before it read the branch,
// that review's findings listed apart.
func TestScreen_TaskRound(t *testing.T) {
	h := newHarness(t, 120, 30)
	clone := diffClone(t, h.home)
	h.app.launchDir = clone
	// A second fix answers the review: a commit on the branch, and its attempt.
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(gitForTests, args...) // #nosec G204 -- fixed test commands
		cmd.Dir = clone
		cmd.Env = append(worktree.CleanGitEnv(os.Environ()), "GIT_AUTHOR_DATE=2026-12-18T10:00:00Z", "GIT_COMMITTER_DATE=2026-12-18T10:00:00Z")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("checkout", "-q", "task/t-0000000000000348")
	if err := os.WriteFile(filepath.Join(clone, "a.go"), []byte("package app\n\nfunc one() {}\n\nfunc two() {}\n\nfunc three() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("commit", "-qam", "answer the review")
	tip := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	dir, _ := controller.TaskPaths(h.home, "")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, a, err := st.ClaimNext(context.Background(), store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "1f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "vertex:claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.EndFix(context.Background(), a.ID, a.Generation, tip)
	_ = st.Close()

	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.settle(h.press("r"))
	h.golden("taskdiff-round-120x30")
	h.settle(h.press("enter"))
	// The round took the panic out and added three(): from the reviewed fix, not from main.
	if out := h.screen(); !strings.Contains(out, "+func three() {}") || !strings.Contains(out, `-func two() { panic("todo") }`) {
		t.Errorf("the round's patch is not from the reviewed commit to the new fix:\n%s", out)
	}
}

// queueStatus is a seeded task's status in the store under home.
func queueStatus(t *testing.T, home, id string) task.Status {
	t.Helper()
	b, err := controller.ReadTaskBoard(context.Background(), home, controller.TaskPlace{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range b.Tasks {
		if tk.ID == id {
			return tk.Status
		}
	}
	t.Fatalf("no task %s", id)
	return ""
}

// R asks, naming the task, and y does it: a task that needs you goes back in its queue.
func TestTasksQueue_RetryAsksThenActs(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.settle(h.press("j")) // #12, which needs you
	stuck := "t-0000000000000012"
	h.press("R")
	if out := h.screen(); !strings.Contains(out, "Retry #12") || !strings.Contains(out, "y:retry") {
		t.Fatalf("R did not ask about #12:\n%s", out)
	}
	if queueStatus(t, h.home, stuck) != task.StatusBlocked {
		t.Fatal("R acted before y")
	}
	h.settle(h.press("y"))
	if got := queueStatus(t, h.home, stuck); got != task.StatusPending {
		t.Errorf("after y the task is %s, want waiting", got)
	}
	out := h.screen()
	if !strings.Contains(out, "waiting again") {
		t.Errorf("the result is not said:\n%s", out)
	}
	// The list is read again: #12's row now says waiting, not needs you.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, " #12 ") && !strings.Contains(line, "waiting") { // the list row, not the screen's "aimux#12"
			t.Errorf("#12's row after the retry: %q", line)
		}
	}
}

// Any key but y cancels: a confirmation never waits to act on a task the owner has moved away from.
func TestTasksQueue_AnyOtherKeyCancelsAnAction(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.settle(h.press("j"))
	h.press("D")
	if out := h.screen(); !strings.Contains(out, "Drop #12") {
		t.Fatalf("D did not ask:\n%s", out)
	}
	h.settle(h.press("j")) // moves on: the question goes
	if out := h.screen(); strings.Contains(out, "Drop #12") {
		t.Errorf("the question stayed after another key:\n%s", out)
	}
	h.settle(h.press("y"))
	if got := queueStatus(t, h.home, "t-0000000000000012"); got != task.StatusBlocked {
		t.Errorf("a cancelled drop acted anyway: %s", got)
	}
}

// An action that cannot be done says why, from the same words as the command.
func TestTasksQueue_AnActionThatCannotBeDoneSaysWhy(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T")) // #348, waiting for its review
	h.press("R")
	h.settle(h.press("y"))
	if out := h.screen(); !strings.Contains(out, "already waiting for a review") {
		t.Errorf("the refusal is not said:\n%s", out)
	}
}

// A question left when another screen opens (here, a diff read before D was pressed) is never answered there:
// y does nothing, and the question is gone.
func TestTasksQueue_AQuestionDoesNotFollowToAnotherScreen(t *testing.T) {
	h := newHarness(t, 140, 34)
	seedQueue(t, h.home)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.settle(h.press("j"))
	id := h.app.tasksView.SelectedQueueID()
	h.press("D")
	h.send(taskDiffMsg{diff: controller.TaskDiff{ID: id, Base: "a", Head: "b"}}) // the diff asked for before D lands
	h.settle(h.press("y"))
	if got := queueStatus(t, h.home, id); got != task.StatusBlocked {
		t.Errorf("y on another screen dropped the task: %s", got)
	}
	if h.app.taskAction != nil {
		t.Error("the question is still waiting")
	}
}

// On a running task R asks to release it, naming that its runner must be gone; with no task of this machine
// selected, R says what it is for.
func TestTasksQueue_RFitsTheTask(t *testing.T) {
	h := newHarness(t, 140, 34)
	h.refresh(fixtureSessions(time.Now())...)
	h.settle(h.press("T"))
	h.press("R")
	if out := h.screen(); !strings.Contains(out, "R and D act on a task on this machine") {
		t.Errorf("R with no task:\n%s", out)
	}
	seedQueue(t, h.home)
	dir, _ := controller.TaskPaths(h.home, "")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ClaimNext(context.Background(), store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "3f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	h.settle(h.press("esc"))
	h.settle(h.press("T"))
	for h.app.tasksView.SelectedQueueTask() != nil && h.app.tasksView.SelectedQueueTask().Status != task.StatusClaimed {
		h.settle(h.press("j"))
	}
	h.press("R")
	if out := h.screen(); !strings.Contains(out, "Release #7") || !strings.Contains(out, "runner is gone") {
		t.Errorf("R on a running task:\n%s", out)
	}
}
