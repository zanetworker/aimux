package controller

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/diff"
	"github.com/zanetworker/aimux/internal/discovery"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

const viewID = "t-510a994e1bdec236"

// The shape of the owner's #348: three rounds, each fix answered by a review that asked for changes, then blocked.
func roundsFixture() (task.Task, []store.AttemptRecord, []store.Review) {
	t := task.Task{ID: viewID, Repo: "zanetworker/aimux", Issue: 348, Kind: task.KindBug, Priority: task.P2,
		Status: task.StatusBlocked, Prompt: "System view: footer says Esc:back while an action preview is open",
		Description: "The footer says Esc:back while an action preview is open.\n\nEsc should cancel the preview."}
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var h []store.AttemptRecord
	var reviews []store.Review
	heads := []string{"87dfcc9b2a1c55aa", "880a0891bb11cc22", "e2cabbeb33dd44ee"}
	for i, head := range heads {
		fix := store.AttemptRecord{ID: "fix-" + head[:4], Generation: 2*i + 1, Model: "vertex:claude-opus-5-5", Head: head,
			Step: store.StepFix, Session: "fix-session-" + head[:4], EndReason: store.EndBranchReady, Started: at}
		rev := store.AttemptRecord{ID: "rev-" + head[:4], Generation: 2*i + 2, Model: "codex:gpt-6.3-astra",
			Step: store.StepReview, Session: "rev-session-" + head[:4], EndReason: store.EndReviewed, Started: at}
		h = append(h, fix, rev)
		reviews = append(reviews, store.Review{Attempt: rev.ID, Head: head, TaskID: viewID, Round: i + 1, Model: rev.Model, ReplaceFree: true,
			Verdict: store.VerdictChanges, Findings: []store.Finding{
				{Severity: "P1", File: "internal/frontend/tui/app.go", Line: 1689 + i, Summary: "Esc changes on a page"},
				{Severity: "P3", File: "internal/frontend/tui/render.go", Line: 337, Summary: "a label splits"},
			}})
	}
	return t, h, reviews
}

func TestTaskView_ABlockedTaskSaysWhyAndHowToAct(t *testing.T) {
	tk, h, reviews := roundsFixture()
	branch := TaskBranch{Name: "task/" + viewID, Worktree: "/wt/" + viewID, Exists: true, Tip: "e2cabbeb33dd44ee",
		Stat: diff.RangeStat{Commits: 3, Files: 3, Insertions: 119, Deletions: 13}}
	prices := map[string]Price{"fix-session-87df": {USD: 0.84, Priced: true}, "rev-session-87df": {USD: 0.10, Priced: true}}
	v := TaskView(tk, h, reviews, branch, prices)

	if v.Status != "needs you" || !strings.Contains(v.Why, "round 3") || !strings.Contains(v.Why, "1 P0/P1") {
		t.Errorf("status %q, why %q", v.Status, v.Why)
	}
	if len(v.Rounds) != 3 || v.Rounds[0].Fix.Commit != "87dfcc9b2a1c55aa" || v.Rounds[0].Fix.Cost.USD != 0.84 ||
		v.Rounds[2].Review == nil || v.Rounds[2].Verdict != "changes requested" || v.Rounds[2].Counts != [4]int{0, 1, 0, 1} {
		t.Errorf("rounds = %+v", v.Rounds)
	}
	if v.Sessions != 6 || v.Spent.USD < 0.939 || v.Spent.USD > 0.941 {
		t.Errorf("spent %+v over %d sessions; want $0.94 over 6", v.Spent, v.Sessions)
	}
	if v.OpenRound != 3 || len(v.Open) != 2 || v.Open[0].Line != 1691 || v.Open[0].Show != "git diff origin/main...task/"+viewID+" -- ':(top,literal)internal/frontend/tui/app.go'" {
		t.Errorf("open findings = round %d, %+v", v.OpenRound, v.Open)
	}
	want := map[string]string{
		"The whole change":     "git diff origin/main...task/" + viewID, // run in the clone, where the branch is
		"What round 3 changed": "git diff 880a0891bb11cc22..e2cabbeb33dd44ee",
		"The last fix":         "aimux timeline fix-session-e2ca",
		"The last review":      "aimux timeline rev-session-e2ca",
	}
	for label, command := range want {
		if got := commandOf(v.Read, label); got != command {
			t.Errorf("read %q = %q, want %q", label, got, command)
		}
	}
	if commandOf(v.Actions, "Put it back in its queue") != "aimux tasks retry "+viewID || commandOf(v.Actions, "Drop it") != "aimux tasks drop "+viewID {
		t.Errorf("actions = %+v", v.Actions)
	}
}

// A runner that blocked a task said why; the screen says it again.
func TestTaskView_BlockedWithTheRunnersWords(t *testing.T) {
	tk, h, reviews := roundsFixture()
	h = append(h, store.AttemptRecord{ID: "fix-4", Generation: 7, Step: store.StepFix, EndReason: store.EndBlocked,
		Detail: "the worktree has changes no attempt made (notes.txt)"})
	v := TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil)
	if !strings.Contains(v.Why, "notes.txt") {
		t.Errorf("why = %q, want the runner's words", v.Why)
	}
}

// An approval covers the commit it reviewed: a branch that moved since is no longer ready to merge, and one that
// is gone cannot be merged.
func TestTaskView_ApprovalIsBoundToTheReviewedCommit(t *testing.T) {
	tk, h, reviews := roundsFixture()
	tk.Status = task.StatusApproved
	reviews[2].Verdict, reviews[2].Findings = store.VerdictApprove, nil

	v := TaskView(tk, h, reviews, TaskBranch{Name: "task/" + viewID, Exists: true, Tip: "e2cabbeb33dd44ee"}, nil)
	// The screen names the commit the review read (the branch may move after it); merging stays the owner's own
	// git command, which no copied line can run in the wrong checkout or over an ignored file.
	if v.Status != "ready to merge" || v.Moved || commandOf(v.Actions, "Or merge this reviewed commit yourself") != "e2cabbeb33dd44ee" ||
		commandOf(v.Actions, "Open its pull request (you merge it on GitHub)") != "aimux tasks accept "+viewID ||
		commandOf(v.Actions, "Ask for changes") != "aimux tasks revise "+viewID+` "<what to change>"` {
		t.Errorf("tip reviewed: status %q, moved %v, actions %+v", v.Status, v.Moved, v.Actions)
	}
	// An approval from a review made before reviews ignored git replace refs needs another review.
	older := slices.Clone(reviews)
	older[2].ReplaceFree = false
	if v := TaskView(tk, h, older, TaskBranch{Name: "task/" + viewID, Exists: true, Tip: "e2cabbeb33dd44ee"}, nil); !v.Moved ||
		commandOf(v.Actions, "Have it reviewed again") != "aimux tasks retry "+viewID {
		t.Errorf("an older approval: moved %v, actions %+v", v.Moved, v.Actions)
	}
	v = TaskView(tk, h, reviews, TaskBranch{Name: "task/" + viewID, Exists: true, Tip: "ffff0000aaaa"}, nil)
	if v.Status != "changed since review" || !v.Moved || !strings.Contains(v.Why, "ffff0000aaaa") ||
		commandOf(v.Actions, "Have it reviewed again") != "aimux tasks retry "+viewID || commandOf(v.Actions, "Merge this reviewed commit into main yourself") != "" {
		t.Errorf("tip moved: status %q, why %q, actions %+v", v.Status, v.Why, v.Actions)
	}
	v = TaskView(tk, h, reviews, TaskBranch{Name: "task/" + viewID}, nil)
	if v.Status != "changed since review" || !strings.Contains(v.Why, "not in this clone") || commandOf(v.Actions, "Merge this reviewed commit into main yourself") != "" {
		t.Errorf("branch gone: status %q, why %q", v.Status, v.Why)
	}
}

// Each status says what it waits for, with the command that moves it on.
func TestTaskView_EachStatus(t *testing.T) {
	tk, h, reviews := roundsFixture()
	for _, tc := range []struct {
		status        task.Status
		history       []store.AttemptRecord
		reviews       []store.Review
		why, action   string
		statusWord    string
		pendingReview bool
	}{
		{task.StatusPending, nil, nil, "first fix", "aimux tasks start", "waiting", false},
		{task.StatusPending, h, reviews, "round 3's findings", "aimux tasks start", "waiting", false},
		{task.StatusInProgress, h[:5], reviews[:2], "review of commit e2cabbeb33dd", "aimux tasks start", "ready for review", true},
		{task.StatusClaimed, h[:1], nil, "working on it", "", "running", false},
		{task.StatusDead, h, reviews, "Dropped", "", "dropped", false},
		{task.StatusCompleted, h, reviews, "Done", "", "done", false},
	} {
		tk.Status = tc.status
		v := TaskView(tk, tc.history, tc.reviews, TaskBranch{Exists: true}, nil)
		if !strings.Contains(v.Why, tc.why) || v.Status != tc.statusWord {
			t.Errorf("%s: status %q, why %q; want %q, naming %q", tc.status, v.Status, v.Why, tc.statusWord, tc.why)
		}
		if got := len(v.Actions) > 0 && v.Actions[0].Command == tc.action; tc.action != "" && !got {
			t.Errorf("%s: actions %+v, want first %q", tc.status, v.Actions, tc.action)
		}
		if tc.action == "" && commandOf(v.Actions, "Drop it") != "" {
			t.Errorf("%s: offers drop: %+v", tc.status, v.Actions)
		}
		if tc.pendingReview && (len(v.Rounds) != 3 || v.Rounds[2].Review != nil) {
			t.Errorf("%s: want a third round waiting for its review: %+v", tc.status, v.Rounds)
		}
	}
}

func commandOf(cmds []TaskCommand, label string) string {
	for _, c := range cmds {
		if c.Label == label {
			return c.Command
		}
	}
	return ""
}

// ReadTaskDetail gathers the screen's inputs: the task and its history from the store, its branch from the clone
// (tip, what it changes against origin/main, its worktree), each session's spend from the ledger.
func TestReadTaskDetail(t *testing.T) {
	ctx := context.Background()
	clone := t.TempDir()
	gitT := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
		cmd.Dir = clone
		cmd.Env = worktree.CleanGitEnv(os.Environ()) // never the repository a caller's GIT_DIR names
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitT("init", "-q", "-b", "main")
	gitT("config", "user.email", "t@example.com")
	gitT("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(clone, "a.go"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT("add", ".")
	gitT("commit", "-qm", "base")
	gitT("update-ref", "refs/remotes/origin/main", "HEAD")

	st, err := store.Open(filepath.Join(t.TempDir(), "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	tk, err := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 348, Title: "footer", Kind: task.KindBug, Priority: task.P2})
	if err != nil {
		t.Fatal(err)
	}
	gitT("checkout", "-q", "-b", "task/"+tk.ID)
	if err := os.WriteFile(filepath.Join(clone, "a.go"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT("commit", "-qam", "fix")
	tip := gitT("rev-parse", "HEAD")
	gitT("checkout", "-q", "main")
	_, a, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "fix-session", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EndFix(ctx, a.ID, a.Generation, tip); err != nil {
		t.Fatal(err)
	}
	worktrees := t.TempDir()
	if err := os.MkdirAll(filepath.Join(worktrees, tk.ID), 0o700); err != nil {
		t.Fatal(err)
	}

	v, err := ReadTaskDetail(ctx, st, tk.ID, clone, worktrees, filepath.Join(t.TempDir(), "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	if !v.Branch.Exists || v.Branch.Tip != tip || v.Branch.Stat != (diff.RangeStat{Commits: 1, Files: 1, Insertions: 1}) ||
		v.Branch.Worktree != filepath.Join(worktrees, tk.ID) || len(v.Rounds) != 1 || v.Rounds[0].Fix.Commit != tip || v.Status != "ready for review" {
		t.Errorf("detail = %+v", v)
	}
	// Outside a clone of the task's repository: no branch, but the rest.
	v, err = ReadTaskDetail(ctx, st, tk.ID, "", worktrees, "")
	if err != nil || v.Branch.Exists || v.Branch.Worktree != "" || len(v.Rounds) != 1 {
		t.Errorf("no clone: %+v, %v", v, err)
	}
	if _, err := ReadTaskDetail(ctx, st, "t-nope", clone, worktrees, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown task: %v, want ErrNotFound", err)
	}
}

// A fix from before attempts recorded their commit still has its round: its model and cost, no commit.
func TestTaskView_FixesWithNoRecordedCommit(t *testing.T) {
	tk, h, reviews := roundsFixture()
	h[0].Head, h[2].Head = "", "" // rounds 1 and 2
	v := TaskView(tk, h, reviews, TaskBranch{Exists: true}, map[string]Price{"fix-session-87df": {USD: 0.84, Priced: true}})
	if len(v.Rounds) != 3 || v.Rounds[0].Fix.Model != "vertex:claude-opus-5-5" || v.Rounds[0].Fix.Commit != "" ||
		v.Rounds[0].Fix.Cost.USD != 0.84 || v.Rounds[2].Fix.Commit != "e2cabbeb33dd44ee" {
		t.Errorf("rounds = %+v", v.Rounds)
	}
	// Round 3 is read from what round 2's review read, which it recorded, not from round 2's fix.
	if got := commandOf(v.Read, "What round 3 changed"); got != "git diff 880a0891bb11cc22..e2cabbeb33dd44ee" {
		t.Errorf("round 3's command = %q", got)
	}
}

// A finding's file comes from the reviewer's output: the command that shows it quotes it for the shell, and a
// finding with no file gets no command.
func TestTaskView_FindingCommandsQuoteTheFile(t *testing.T) {
	tk, h, reviews := roundsFixture()
	reviews[2].Findings = []store.Finding{{Severity: "P1", File: "a b; rm -rf ~", Line: 1, Summary: "x"}, {Severity: "P2", Summary: "no file"}}
	v := TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil)
	if got := v.Open[0].Show; got != "git diff origin/main...task/"+viewID+" -- ':(top,literal)a b; rm -rf ~'" {
		t.Errorf("show = %q", got)
	}
	reviews[2].Findings[0].File = "a\x1b[2Jb" // a name the screen would have to change: no command for it
	if got := TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil).Open[0].Show; got != "" {
		t.Errorf("a file name with control characters: %q, want no command", got)
	}
	reviews[2].Findings[0].File = "-x"
	if got := TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil).Open[0].Show; !strings.HasSuffix(got, "-- ':(top,literal)-x'") {
		t.Errorf("a path that reads as a flag: %q", got)
	}
	if v.Open[1].Show != "" {
		t.Errorf("a finding with no file: %q", v.Open[1].Show)
	}
}

// ApprovalCurrent says whether an approved task's branch is still at the commit its review read, without
// building the screen: what the list needs for each approved task.
func TestApprovalCurrent(t *testing.T) {
	ctx := context.Background()
	clone := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
		cmd.Dir, cmd.Env = clone, worktree.CleanGitEnv(os.Environ())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "t")
	run("commit", "-q", "--allow-empty", "-m", "base")
	st, err := store.Open(filepath.Join(t.TempDir(), "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	tk, _ := st.Add(ctx, store.NewTask{Repo: "zanetworker/aimux", Issue: 1, Title: "t", Kind: task.KindBug, Priority: task.P2})
	run("branch", "task/"+tk.ID)
	tip := run("rev-parse", "task/"+tk.ID)
	n := store.Next{Repo: tk.Repo, Kinds: []task.Kind{task.KindBug}, Session: "s", Model: "m"}
	_, a, _ := st.ClaimNext(ctx, n)
	_ = st.EndFix(ctx, a.ID, a.Generation, tip)
	n.Step = store.StepReview
	_, r, _ := st.ClaimNext(ctx, n)
	if _, err := st.EndReview(ctx, r.ID, r.Generation, tip, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := ApprovalCurrent(ctx, st, tk.ID, clone); err != nil || !ok {
		t.Errorf("at the reviewed commit: %v, %v", ok, err)
	}
	run("commit", "-q", "--allow-empty", "-m", "on main")
	run("branch", "-f", "task/"+tk.ID, "HEAD")
	if ok, _ := ApprovalCurrent(ctx, st, tk.ID, clone); ok {
		t.Error("a moved branch counted as current")
	}
	if ok, _ := ApprovalCurrent(ctx, st, tk.ID, ""); ok {
		t.Error("no clone counted as current")
	}
}

// A loop that stopped with P0 or P1 findings open says why: stuck, the budget, or the ceiling.
func TestTaskView_WhyTheLoopStopped(t *testing.T) {
	tk, h, reviews := roundsFixture()
	for stop, want := range map[store.Stop]string{
		store.StopStuck:   "came back",
		store.StopCeiling: "10 rounds",
	} {
		reviews[2].Stop = stop
		v := TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil)
		if !strings.Contains(v.Why, want) || !strings.Contains(v.Why, "round 3") {
			t.Errorf("%s: why = %q, want it to say %q", stop, v.Why, want)
		}
	}
}

// RunnerAlive: a runner is alive while its process runs and is the one that claimed (it started no later than the
// claim); a process gone, or one that reused the pid later, is not.
func TestRunnerAlive(t *testing.T) {
	if !RunnerAlive(os.Getpid(), time.Now()) {
		t.Error("this process, claiming now, is not alive")
	}
	if RunnerAlive(os.Getpid(), time.Now().Add(-24*time.Hour)) {
		t.Error("a process that started after the claim (a reused pid) counted as the claimer")
	}
	done := exec.Command("true")
	if err := done.Run(); err != nil {
		t.Fatal(err)
	}
	if RunnerAlive(done.Process.Pid, time.Now()) {
		t.Error("a process that exited counted as alive")
	}
	if RunnerAlive(0, time.Now()) || RunnerAlive(-1, time.Now()) {
		t.Error("no pid counted as alive")
	}
}

// RunnerAlive allows two seconds between a claim and the start ps reports for the process that made it (ps
// reports whole seconds), and no more.
func TestRunnerAlive_TheTwoSecondBoundary(t *testing.T) {
	started := discovery.ProcessStartTime(os.Getpid())
	if started.IsZero() {
		t.Skip("ps gives no start time here")
	}
	if !RunnerAlive(os.Getpid(), started.Add(-time.Second)) {
		t.Error("a process that started a second after the claim was taken for another")
	}
	if RunnerAlive(os.Getpid(), started.Add(-5*time.Second)) {
		t.Error("a process that started five seconds after the claim was taken for the claimer")
	}
}

// AttemptAlive: an attempt lives while its runner does, or anything of its session's process group (a command the
// agent started lives on without the session on its command line); a claim from a build that recorded neither is
// weighed by a process naming its session.
func TestAttemptAlive(t *testing.T) {
	gone := exec.Command("true")
	_ = gone.Run()
	// A session's group whose leader is gone but a child it started still runs, naming nothing.
	group := exec.Command("sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!")
	group.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := group.Output() // the leader exits at once; its child stays in the group
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	defer func() { _ = syscall.Kill(child, syscall.SIGKILL) }()
	c := store.Claim{PID: gone.Process.Pid, Group: group.Process.Pid, ClaimedAt: time.Now(), Session: "s-unnamed"}
	if !AttemptAlive(c) {
		t.Error("a session group with a child still running counted as dead")
	}
	_ = syscall.Kill(child, syscall.SIGKILL)
	for i := 0; i < 50 && syscall.Kill(-group.Process.Pid, 0) == nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if AttemptAlive(c) {
		t.Error("runner and the whole group gone, counted as alive")
	}

	// A process that names the session (one following it, say) does not keep an attempt with a group alive.
	const session = "6d0c1f3e-1111-4222-8333-944445555666"
	watcher := exec.Command("sh", "-c", "sleep 30; true", "watch", "--session-id", session) // two commands: sh stays, with its arguments
	if err := watcher.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watcher.Process.Kill(); _ = watcher.Wait() }()
	if AttemptAlive(store.Claim{PID: gone.Process.Pid, Group: group.Process.Pid, ClaimedAt: time.Now(), Session: session}) {
		t.Error("a process naming the session kept an attempt whose group is gone alive")
	}
	// A runner killed before its session's group was recorded: a process naming the session still counts.
	if !AttemptAlive(store.Claim{PID: gone.Process.Pid, ClaimedAt: time.Now(), Session: session}) {
		t.Error("a claim with no group yet, its session running, counted as dead")
	}
	// A claim from a build that recorded no runner and no group: the session's name is all there is.
	if !AttemptAlive(store.Claim{ClaimedAt: time.Now(), Session: session}) {
		t.Error("a claim with nothing recorded, its session named by a running process, counted as dead")
	}
	_ = watcher.Process.Kill()
	_ = watcher.Wait()
	if AttemptAlive(store.Claim{ClaimedAt: time.Now(), Session: session}) || AttemptAlive(store.Claim{}) {
		t.Error("nothing running counted as alive")
	}
}

// Nothing of a claim made before the machine last started can still run: a group or pid with the same number now
// is another's.
func TestAttemptAlive_NothingSurvivesARestart(t *testing.T) {
	booted := bootTime
	t.Cleanup(func() { bootTime = booted })
	claimed := time.Now().Add(-time.Hour)
	alive := store.Claim{PID: os.Getpid(), Group: syscall.Getpgrp(), ClaimedAt: claimed}
	bootTime = func() (time.Time, error) { return claimed.Add(-time.Hour), nil } // started before the claim
	if !AttemptAlive(alive) {
		t.Fatal("this process's own claim counted as dead")
	}
	bootTime = func() (time.Time, error) { return time.Now(), nil } // the machine started after the claim
	if AttemptAlive(alive) {
		t.Error("a claim from before the machine started counted as alive")
	}
	bootTime = func() (time.Time, error) { return time.Time{}, errors.New("unreadable") }
	if !AttemptAlive(alive) {
		t.Error("an unreadable boot time made a running claim dead")
	}
}

func TestParseBootTime(t *testing.T) {
	got, err := parseBootTime("{ sec = 1734567890, usec = 123456 } Wed Dec 18 23:44:50 2024\n")
	if err != nil || got.Unix() != 1734567890 || got.Nanosecond() != 123456000 {
		t.Errorf("parseBootTime = %v, %v", got, err)
	}
	if _, err := parseBootTime("nonsense"); err == nil {
		t.Error("nonsense parsed")
	}
}

// What a round changed is from the commit the review before it read to the round's fix: when the branch moved after
// that review (the owner's commit), the command starts where the review left off, not at the previous fix.
func TestTaskView_WhatARoundChangedStartsWhereItsReviewRead(t *testing.T) {
	tk, h, reviews := roundsFixture()
	reviews[1].Head = "aaaaaaaa00000000" // round 2's review read a commit after round 2's fix
	v := TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil)
	if got := commandOf(v.Read, "What round 3 changed"); got != "git diff aaaaaaaa00000000..e2cabbeb33dd44ee" {
		t.Errorf("round 3's command = %q", got)
	}
	if v.Rounds[1].Read != "aaaaaaaa00000000" {
		t.Errorf("round 2 read %q", v.Rounds[1].Read)
	}
	reviews[1].Head = "" // a review from before the commit it read was recorded
	v = TaskView(tk, h, reviews, TaskBranch{Exists: true}, nil)
	if got := commandOf(v.Read, "What round 3 changed"); got != "" {
		t.Errorf("with no commit the review read, a command anyway: %q", got)
	}
}

// Two rounds is the first time a round's change can be named: round 2 from what round 1's review read.
func TestTaskView_TheSecondRoundIsTheFirstWithAChange(t *testing.T) {
	tk, h, reviews := roundsFixture()
	v := TaskView(tk, h[:3], reviews[:1], TaskBranch{Exists: true}, nil) // round 1 fixed and reviewed, round 2 fixed
	if len(v.Rounds) != 2 {
		t.Fatalf("rounds = %+v", v.Rounds)
	}
	if got := commandOf(v.Read, "What round 2 changed"); got != "git diff 87dfcc9b2a1c55aa..880a0891bb11cc22" {
		t.Errorf("round 2's command = %q", got)
	}
	v = TaskView(tk, h[:2], reviews[:1], TaskBranch{Exists: true}, nil) // one round only
	for _, c := range v.Read {
		if strings.HasPrefix(c.Label, "What round") {
			t.Errorf("one round has a round change: %+v", c)
		}
	}
}
