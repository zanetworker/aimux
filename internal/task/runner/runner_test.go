package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// fakeHarness stands in for claude: a real process that records its arguments and, by FAKE_MODE, edits a
// tracked file (edit), changes nothing (none), fails (crash) or runs past any deadline (hang).
const fakeHarness = `#!/bin/sh
printf '%s\0' "$@" > "$FAKE_ARGS"
prev=""; for a in "$@"; do [ "$prev" = "--settings" ] && cp "$a" "$FAKE_ARGS.settings"; prev="$a"; done
pwd > "$FAKE_ARGS.cwd"
env > "$FAKE_ARGS.env"
cat > "$FAKE_ARGS.stdin"
case "$FAKE_MODE" in
edit) printf 'package app // fixed\n' > app.go ;;
editcrash) printf 'package app // half done\n' > app.go; exit 3 ;;
orphan) sleep 30 & echo $! > "$FAKE_ARGS.child" ;;
hangchild) sleep 30 & echo $! > "$FAKE_ARGS.child"; wait ;;
breakgit) rm .git; printf 'x\n' > app.go ;;
revert) printf 'package app\n' > app.go ;;
leakcrash) echo "cannot reach ${FAKE_LEAK:-$ANTHROPIC_BASE_URL}" >&2; exit 3 ;;
crash) echo "boom" >&2; exit 3 ;;
hang) sleep 30 ;;
stubborn) trap '' TERM; sleep 30 ;;
esac
`

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) // #nosec G204 -- test helper running git with fixed arguments
	cmd.Dir = dir
	cmd.Env = worktree.CleanGitEnv(os.Environ()) // a test run from a git hook must not touch the caller's repository
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type rig struct {
	r     *Runner
	store *store.Store
	args  string
	clone string
}

func newRig(t *testing.T, mode string) rig {
	t.Helper()
	base := t.TempDir()
	remote, clone := filepath.Join(base, "remote.git"), filepath.Join(base, "clone")
	gitRun(t, base, "init", "-q", "--bare", "-b", "main", remote)
	gitRun(t, base, "clone", "-q", remote, clone)
	if err := os.WriteFile(filepath.Join(clone, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "add", ".")
	gitRun(t, clone, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")
	gitRun(t, clone, "push", "-q", "origin", "HEAD:main")
	gitRun(t, clone, "config", "user.email", "owner@example.com")
	gitRun(t, clone, "config", "user.name", "Owner")

	bin := filepath.Join(base, "fake-claude")
	if err := os.WriteFile(bin, []byte(fakeHarness), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	args := filepath.Join(base, "args")
	t.Setenv("FAKE_ARGS", args)
	t.Setenv("FAKE_MODE", mode)

	st, err := store.Open(filepath.Join(base, "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	host, _ := harnessconfig.HostFor("claude-code")
	return rig{
		r: &Runner{Store: st, Repo: "zanetworker/aimux", Worktrees: &worktree.Manager{Root: filepath.Join(base, "worktrees"), Clone: clone},
			Host: host, Binary: bin, Guard: harnessconfig.Guard{Hosts: []string{"proxy.golang.org"}}, Timeout: time.Minute,
			PassEnv: []string{"FAKE_"}},
		store: st, args: args, clone: clone,
	}
}

func (g rig) add(t *testing.T, issue int, p task.Priority) task.Task {
	t.Helper()
	tk, err := g.store.Add(context.Background(), store.NewTask{Repo: "zanetworker/aimux", Issue: issue,
		Title: "Esc clears a hidden filter", Kind: task.KindBug, Priority: p, Outcome: "Esc in Costs acts on Costs only"})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (g rig) status(t *testing.T, id string) task.Status {
	t.Helper()
	all, _ := g.store.List(context.Background(), store.Filter{})
	for _, tk := range all {
		if tk.ID == id {
			return tk.Status
		}
	}
	t.Fatalf("task %s not found", id)
	return ""
}

func TestRunNext_FixesTheHighestPriorityTaskAndCommitsItsChange(t *testing.T) {
	g := newRig(t, "edit")
	g.add(t, 1, task.P2)
	urgent := g.add(t, 2, task.P1)

	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatalf("RunNext: %v", err)
	}
	if res.Task.ID != urgent.ID || res.Reason != store.EndBranchReady {
		t.Fatalf("result = task %s, %s; want %s, branch_ready", res.Task.ID, res.Reason, urgent.ID)
	}
	if got := g.status(t, urgent.ID); got != task.StatusInProgress {
		t.Fatalf("task status = %s, want in_progress", got)
	}
	wt := res.Worktree.Path
	if got := gitRun(t, wt, "status", "--porcelain"); got != "" {
		t.Fatalf("worktree not clean after the commit:\n%s", got)
	}
	if got := gitRun(t, wt, "log", "-1", "--format=%H %an %s"); !strings.HasPrefix(got, res.Commit+" Owner Esc clears a hidden filter") {
		t.Fatalf("last commit = %q, want the runner's commit %s by the owner's identity", got, res.Commit)
	}
	if got := gitRun(t, wt, "show", res.Commit+":app.go"); got != "package app // fixed" {
		t.Fatalf("committed app.go = %q", got)
	}
	if got := gitRun(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != "task/"+urgent.ID {
		t.Fatalf("branch = %q, want task/%s", got, urgent.ID)
	}

	raw, _ := os.ReadFile(g.args)
	args := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	cwd, _ := os.ReadFile(g.args + ".cwd")
	ran, _ := filepath.EvalSymlinks(strings.TrimSpace(string(cwd)))
	if want, _ := filepath.EvalSymlinks(wt); ran != want {
		t.Fatalf("session ran in %q, want the worktree %q", cwd, want)
	}
	joined := strings.Join(args, "\x00")
	for _, want := range []string{"--permission-mode\x00dontAsk", "--session-id\x00" + res.Attempt.Session, "--strict-mcp-config"} {
		if !strings.Contains(joined, want) {
			t.Errorf("arguments lack %q: %q", want, args)
		}
	}
	if !strings.Contains(settingsOf(t, g), "Read(/"+wt+"/**)") {
		t.Errorf("guard settings do not name the worktree %s", wt)
	}
	stdin, _ := os.ReadFile(g.args + ".stdin")
	prompt := string(stdin)
	if args[len(args)-1] != "-p" || strings.Contains(joined, "Esc in Costs") || !strings.Contains(prompt, "Esc clears a hidden filter") || !strings.Contains(prompt, "Esc in Costs acts on Costs only") ||
		!strings.Contains(prompt, "zanetworker/aimux#2") {
		t.Errorf("the task is not in the prompt: %q", prompt)
	}
}

func TestRunNext_NoChangeIsBlockedAndNothingIsCommitted(t *testing.T) {
	g := newRig(t, "none")
	tk := g.add(t, 1, task.P2)
	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatalf("RunNext: %v", err)
	}
	if res.Reason != store.EndBlocked || res.Commit != "" || g.status(t, tk.ID) != task.StatusBlocked {
		t.Fatalf("result %s, commit %q, status %s; want blocked, none, blocked", res.Reason, res.Commit, g.status(t, tk.ID))
	}
	if got, main := gitRun(t, res.Worktree.Path, "rev-parse", "HEAD"), gitRun(t, g.clone, "rev-parse", "origin/main"); got != main {
		t.Fatalf("a commit was made with nothing changed: HEAD %s, main %s", got, main)
	}
}

func TestRunNext_ACrashIsRetriedInTheSameWorktreeUnderTheNextGeneration(t *testing.T) {
	g := newRig(t, "crash")
	tk := g.add(t, 1, task.P2)
	first, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatalf("RunNext: %v", err)
	}
	if first.Reason != store.EndCrashed || g.status(t, tk.ID) != task.StatusPending {
		t.Fatalf("after a crash: %s, %s; want crashed, pending", first.Reason, g.status(t, tk.ID))
	}
	if !strings.Contains(first.Detail, "boom") || !strings.Contains(first.Detail, "exit status 3") {
		t.Fatalf("detail = %q; want the exit and the end of its error output", first.Detail)
	}
	t.Setenv("FAKE_MODE", "edit")
	second, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatalf("second RunNext: %v", err)
	}
	if second.Reason != store.EndBranchReady || second.Worktree.Path != first.Worktree.Path || second.Attempt.Generation != 2 {
		t.Fatalf("retry = %s in %s, generation %d; want branch_ready in %s, generation 2",
			second.Reason, second.Worktree.Path, second.Attempt.Generation, first.Worktree.Path)
	}
}

func TestRunNext_ASessionPastItsDeadlineIsStoppedAndRetriedLater(t *testing.T) {
	g := newRig(t, "hang")
	g.r.Timeout = 500 * time.Millisecond
	tk := g.add(t, 1, task.P2)
	start := time.Now()
	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatalf("RunNext: %v", err)
	}
	if res.Reason != store.EndDeadline || g.status(t, tk.ID) != task.StatusPending {
		t.Fatalf("result %s, status %s; want deadline, pending", res.Reason, g.status(t, tk.ID))
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the session ran %s; it should be stopped at its deadline", took)
	}
}

func TestRunNext_NothingWaiting(t *testing.T) {
	g := newRig(t, "edit")
	if _, err := g.r.RunNext(context.Background()); !errors.Is(err, ErrNoTask) {
		t.Fatalf("err = %v, want ErrNoTask", err)
	}
}

func TestRunNext_RefusesAHarnessThatCannotBeGuardedBeforeClaiming(t *testing.T) {
	g := newRig(t, "edit")
	codex, ok := harnessconfig.HostFor("codex")
	if !ok {
		t.Skip("no codex host")
	}
	g.r.Host = codex
	tk := g.add(t, 1, task.P2)
	if _, err := g.r.RunNext(context.Background()); !errors.Is(err, ErrHarness) {
		t.Fatalf("err = %v, want ErrHarness", err)
	}
	if got := g.status(t, tk.ID); got != task.StatusPending {
		t.Fatalf("task status = %s; a refused harness must not claim it", got)
	}
}

func TestPrompt_ATaskWithoutAnIssueNamesNone(t *testing.T) {
	got := Prompt(task.Task{Prompt: "Tidy the README", Repo: "zanetworker/aimux", Kind: task.KindChore, Priority: task.P3})
	if strings.Contains(got, "Issue:") || strings.Contains(got, "#0") {
		t.Fatalf("prompt names an issue the task does not have:\n%s", got)
	}
	if !strings.Contains(got, "Task: Tidy the README") || !strings.Contains(got, "Kind: chore, priority p3") || strings.Contains(got, "Done when:") {
		t.Fatalf("prompt = %q", got)
	}
}

func TestRunNext_ASessionThatIgnoresSIGTERMIsStillStoppedAtItsDeadline(t *testing.T) {
	g := newRig(t, "stubborn")
	g.r.Timeout = 500 * time.Millisecond
	g.add(t, 1, task.P2)
	start := time.Now()
	res, err := g.r.RunNext(context.Background())
	if err != nil || res.Reason != store.EndDeadline {
		t.Fatalf("RunNext = %s, %v; want deadline", res.Reason, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the runner waited %s for a session that ignores SIGTERM", took)
	}
}

func TestRunNext_TakesOnlyItsOwnRepositoryAndFixableKinds(t *testing.T) {
	g := newRig(t, "edit")
	ctx := context.Background()
	for _, nt := range []store.NewTask{
		{Repo: "someone/else", Issue: 1, Title: "x", Kind: task.KindBug, Priority: task.P0},
		{Repo: "zanetworker/aimux", Issue: 2, Title: "y", Kind: task.KindResearch, Priority: task.P0},
		{Repo: "zanetworker/aimux", Issue: 3, Title: "z", Kind: task.KindSpike, Priority: task.P0},
	} {
		if _, err := g.store.Add(ctx, nt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.r.RunNext(ctx); !errors.Is(err, ErrNoTask) {
		t.Fatalf("err = %v, want ErrNoTask: another repository's task, research and a spike are not fixes here", err)
	}
}

func TestRunNext_ARetryCountsOnlyItsOwnChanges(t *testing.T) {
	g := newRig(t, "editcrash")
	tk := g.add(t, 1, task.P2)
	first, err := g.r.RunNext(context.Background())
	if err != nil || first.Reason != store.EndCrashed {
		t.Fatalf("first = %s, %v; want crashed", first.Reason, err)
	}
	t.Setenv("FAKE_MODE", "none")
	second, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.Reason != store.EndBlocked || second.Commit != "" || g.status(t, tk.ID) != task.StatusBlocked {
		t.Fatalf("a retry that changed nothing = %s (commit %q); want blocked: the crashed attempt's leftovers are not its work", second.Reason, second.Commit)
	}
	log := gitRun(t, second.Worktree.Path, "log", "--format=%s", "origin/main..HEAD")
	if !strings.Contains(log, "left by an earlier attempt") {
		t.Fatalf("the leftovers were not kept as their own commit; log:\n%s", log)
	}
	if got := gitRun(t, second.Worktree.Path, "show", "HEAD:app.go"); got != "package app // half done" {
		t.Fatalf("kept leftovers = %q", got)
	}
}

func TestRunNext_AWorktreeOnAnotherBranchIsBlockedNotUsed(t *testing.T) {
	g := newRig(t, "crash")
	tk := g.add(t, 1, task.P2)
	first, _ := g.r.RunNext(context.Background())
	gitRun(t, first.Worktree.Path, "checkout", "-q", "-b", "owners-branch")
	_ = os.Remove(g.args)
	t.Setenv("FAKE_MODE", "edit")
	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != store.EndBlocked || !strings.Contains(res.Detail, "owners-branch") || g.status(t, tk.ID) != task.StatusBlocked {
		t.Fatalf("result %s, detail %q; want blocked naming the branch", res.Reason, res.Detail)
	}
	if _, err := os.Stat(g.args); err == nil {
		t.Fatal("the session ran on the wrong branch")
	}
}

func TestRunNext_ABackgroundChildHoldingTheOutputDoesNotHoldTheRunner(t *testing.T) {
	g := newRig(t, "orphan")
	g.add(t, 1, task.P2)
	start := time.Now()
	if _, err := g.r.RunNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("RunNext took %s; a child left holding the pipes kept it waiting", took)
	}
}

func TestRunNext_RepositoryHooksNeverRunForTheRunnersCommits(t *testing.T) {
	g := newRig(t, "edit")
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(g.clone, ".git", "hooks", "post-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil { // #nosec G306 -- a test hook
		t.Fatal(err)
	}
	g.add(t, 1, task.P2)
	if res, err := g.r.RunNext(context.Background()); err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v", res.Reason, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a repository hook ran during the runner's commit")
	}
}

func TestRunNext_InheritedGitVariablesDoNotRedirectTheWork(t *testing.T) {
	g := newRig(t, "edit")
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, filepath.Dir(other), "init", "-q", other)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	g.add(t, 1, task.P2)
	res, err := g.r.RunNext(context.Background())
	if err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v (%s)", res.Reason, err, res.Detail)
	}
	t.Setenv("GIT_DIR", "")
	t.Setenv("GIT_INDEX_FILE", "")
	_ = os.Unsetenv("GIT_DIR")
	_ = os.Unsetenv("GIT_INDEX_FILE")
	if got := gitRun(t, res.Worktree.Path, "show", res.Commit+":app.go"); got != "package app // fixed" {
		t.Fatalf("the change was not committed in the worktree: %q", got)
	}
	env, _ := os.ReadFile(g.args + ".env")
	if strings.Contains(string(env), "GIT_DIR=") || strings.Contains(string(env), "GIT_INDEX_FILE=") {
		t.Fatal("the session inherited the caller's git variables")
	}
}

func TestRunNext_TokensNeverReachTheSession(t *testing.T) {
	g := newRig(t, "edit")
	t.Setenv("GITHUB_TOKEN", "fake-gh-token")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-aws-secret")
	g.add(t, 1, task.P2)
	if _, err := g.r.RunNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(g.args + ".env")
	for _, v := range []string{"fake-gh-token", "fake-aws-secret"} {
		if strings.Contains(string(env), v) {
			t.Errorf("%s reached the session's environment", v)
		}
	}
	// Only an allowlist of variables reaches the session (TestRunNext_OnlyTheVariablesTheSessionNeedsReachIt).
}

func TestRunNext_NoHarness(t *testing.T) {
	g := newRig(t, "edit")
	g.r.Host = nil
	if _, err := g.r.RunNext(context.Background()); !errors.Is(err, ErrHarness) {
		t.Fatalf("err = %v, want ErrHarness", err)
	}
}

// childGone waits briefly for the process whose pid the fake session wrote to have been killed.
func childGone(t *testing.T, pidFile string) bool {
	t.Helper()
	raw, err := os.ReadFile(pidFile) // #nosec G304 -- a file in the test's temp folder
	if err != nil {
		t.Fatalf("the fake session did not record its child: %v", err)
	}
	pid := strings.TrimSpace(string(raw))
	for range 50 {
		if exec.Command("kill", "-0", pid).Run() != nil { // #nosec G204 -- a pid the test's own script wrote
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = exec.Command("kill", "-9", pid).Run() // #nosec G204 -- clean up after a failing test
	return false
}

func TestRunNext_AtItsDeadlineTheSessionsChildrenAreKilledToo(t *testing.T) {
	g := newRig(t, "hangchild")
	g.r.Timeout = 500 * time.Millisecond
	g.add(t, 1, task.P2)
	start := time.Now()
	if res, err := g.r.RunNext(context.Background()); err != nil || res.Reason != store.EndDeadline {
		t.Fatalf("RunNext = %s, %v; want deadline", res.Reason, err)
	}
	// Killing only the session's leader would leave the child holding the output, and the runner would wait out
	// the 2 s grace before returning.
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("RunNext took %s after a 500ms deadline; the whole group should be killed at once", took)
	}
	if !childGone(t, g.args+".child") {
		t.Fatal("a child of the session outlived its deadline")
	}
}

func TestRunNext_WhatTheSessionLeftRunningIsKilledWhenItEnds(t *testing.T) {
	g := newRig(t, "orphan")
	g.add(t, 1, task.P2)
	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The session itself exited cleanly; a child holding the output past the grace is not a crash.
	if res.Reason != store.EndBlocked {
		t.Fatalf("reason = %s (%s); want blocked (it changed nothing), not crashed", res.Reason, res.Detail)
	}
	if !childGone(t, g.args+".child") {
		t.Fatal("a process the session started was still running after it ended")
	}
}

func TestRunNext_ASessionThatBreaksTheWorktreeIsACrashNotAFix(t *testing.T) {
	g := newRig(t, "breakgit")
	tk := g.add(t, 1, task.P2)
	res, err := g.r.RunNext(context.Background())
	if err == nil || res.Reason != store.EndCrashed || res.Commit != "" || g.status(t, tk.ID) != task.StatusPending {
		t.Fatalf("RunNext = %s, commit %q, %v; want crashed with an error and no commit", res.Reason, res.Commit, err)
	}
}

func TestRunNext_CredentialFilesAnywhereInTheWorktreeAreDeniedAndNeverCommitted(t *testing.T) {
	g := newRig(t, "crash")
	g.add(t, 1, task.P2)
	first, _ := g.r.RunNext(context.Background())
	wt := first.Worktree.Path
	private := filepath.Join(wt, "config", "private.json")
	g.r.Guard.DenyFiles = []string{private} // the caller's own
	for name, body := range map[string]string{"services/api/.env": "DB=x", ".env.local": "K=y", "certs/server.pem": "pem", ".env.example": "K=",
		".aws/credentials": "[default]", "deploy/auth.json": "{}", "config/private.json": "{}", ".config/gcloud/access_tokens.db": "t", "tools/gc/application_default_credentials.json": "{}",
		"tools/gc/legacy_credentials/me/.boto": "refresh", "tools/gc/adc.json": "{}"} {
		p := filepath.Join(wt, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_MODE", "edit")
	res, err := g.r.RunNext(context.Background())
	if err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v (%s)", res.Reason, err, res.Detail)
	}
	settings := settingsOf(t, g)
	// .env is denied at the root whether or not one exists yet; a credential folder is denied whole.
	for _, name := range []string{"services/api/.env", ".env.local", "certs/server.pem", ".env", ".aws", "deploy/auth.json", "config/private.json", ".config/gcloud"} {
		if !strings.Contains(settings, "Read(/"+filepath.Join(wt, name)+")") {
			t.Errorf("%s is not denied", name)
		}
	}
	committed := gitRun(t, wt, "log", "--name-only", "--format=", "origin/main..HEAD")
	for _, name := range []string{"services/api/.env", ".env.local", "certs/server.pem", ".aws/credentials", "deploy/auth.json", "config/private.json", ".config/gcloud",
		"tools/gc/application_default_credentials.json", "tools/gc/legacy_credentials", "tools/gc/adc.json"} {
		if strings.Contains(committed, name) {
			t.Errorf("%s was committed:\n%s", name, committed)
		}
	}
	if !strings.Contains(committed, ".env.example") {
		t.Errorf(".env.example is documentation, not a credential, and should be kept:\n%s", committed)
	}
}

func TestRunNext_OnlyTheVariablesTheSessionNeedsReachIt(t *testing.T) {
	g := newRig(t, "edit")
	for name, v := range map[string]string{"GITHUB_ENTERPRISE_TOKEN": "fake-ghe", "BILLING_API_KEY": "fake-billing", "PGPASSWORD": "fake-pg",
		"TOKEN": "fake-plain", "SOME_SETTING": "fake-other", "ANTHROPIC_AUTH_TOKEN": "proxy-key-kept",
		"ANTHROPIC_BASE_URL": "http://127.0.0.1:7386/k/proxy-key-kept", "CLAUDE_CODE_OAUTH_TOKEN": "login-kept", "LANG": "en_US.UTF-8"} {
		t.Setenv(name, v)
	}
	g.add(t, 1, task.P2)
	if _, err := g.r.RunNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(g.args + ".env")
	env := string(raw)
	if !strings.Contains(env, "FAKE_MODE=edit") {
		t.Error("a variable the caller passes with PassEnv is missing")
	}
	for _, v := range []string{"fake-ghe", "fake-billing", "fake-pg", "fake-plain", "fake-other"} {
		if strings.Contains(env, v) {
			t.Errorf("%s reached the session", v)
		}
	}
	for _, kv := range []string{"ANTHROPIC_AUTH_TOKEN=proxy-key-kept", "CLAUDE_CODE_OAUTH_TOKEN=login-kept", "LANG=en_US.UTF-8", "PATH=", "HOME="} {
		if !strings.Contains(env, kv) {
			t.Errorf("%s is missing; the session needs it", kv)
		}
	}
	settings := settingsOf(t, g)
	for _, name := range []string{"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if !strings.Contains(settings, `"name":"`+name+`"`) {
			t.Errorf("%s is not denied to the session's commands", name)
		}
	}
}

// settingsOf reads the guard settings the fake session was started with.
func settingsOf(t *testing.T, g rig) string {
	t.Helper()
	raw, err := os.ReadFile(g.args + ".settings")
	if err != nil {
		t.Fatalf("no settings file was passed: %v", err)
	}
	return string(raw)
}

func TestRunNext_ARetryThatOnlyUndoesTheLeftoversIsNotReady(t *testing.T) {
	g := newRig(t, "editcrash")
	g.add(t, 1, task.P2)
	if first, _ := g.r.RunNext(context.Background()); first.Reason != store.EndCrashed {
		t.Fatalf("first = %s", first.Reason)
	}
	t.Setenv("FAKE_MODE", "revert")
	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != store.EndBlocked {
		t.Fatalf("reason = %s; the branch is the same as main, so nothing is ready", res.Reason)
	}
}

func TestRunNext_RelativeDenyFilesAndDotDotNamedFoldersAreStillLeftOut(t *testing.T) {
	g := newRig(t, "crash")
	g.add(t, 1, task.P2)
	first, _ := g.r.RunNext(context.Background())
	wt := first.Worktree.Path
	g.r.Guard.DenyFiles = []string{"config/private.json", "~/.ssh", "~backup/private.json"} // relative: to the worktree; ~/: the home folder
	for _, name := range []string{"config/private.json", "..cache/.env", "~backup/private.json"} {
		p := filepath.Join(wt, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_MODE", "edit")
	res, err := g.r.RunNext(context.Background())
	if err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v (%s)", res.Reason, err, res.Detail)
	}
	settings := settingsOf(t, g)
	if !strings.Contains(settings, "Read(/"+filepath.Join(wt, "config/private.json")+")") {
		t.Error("a relative DenyFiles entry is not denied")
	}
	if !strings.Contains(settings, "Read(~/.ssh)") || strings.Contains(settings, filepath.Join(wt, "~", ".ssh")) {
		t.Error("~/.ssh did not stay a home-folder path")
	}
	if !strings.Contains(settings, "Read(/"+filepath.Join(wt, "~backup", "private.json")+")") {
		t.Error("~backup/private.json is a worktree path and should be denied there")
	}
	committed := gitRun(t, wt, "log", "--name-only", "--format=", "origin/main..HEAD")
	for _, name := range []string{"config/private.json", "..cache/.env", "~backup/private.json"} {
		if strings.Contains(committed, name) {
			t.Errorf("%s was committed:\n%s", name, committed)
		}
	}
}

func TestRunNext_ACredentialAlreadyStagedBlocksTheTaskInsteadOfRetryingForever(t *testing.T) {
	g := newRig(t, "crash")
	tk := g.add(t, 1, task.P2)
	first, _ := g.r.RunNext(context.Background())
	wt := first.Worktree.Path
	p := filepath.Join(wt, " café", ".env") // a leading space and a non-ASCII letter: both must survive git's output
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, wt, "add", "-f", " café/.env")
	t.Setenv("FAKE_MODE", "edit")
	res, err := g.r.RunNext(context.Background())
	if res.Reason != store.EndBlocked || g.status(t, tk.ID) != task.StatusBlocked || !strings.Contains(res.Detail, ".env") {
		t.Fatalf("RunNext = %s, %v (%s); want blocked naming the staged credential", res.Reason, err, res.Detail)
	}
	if log := gitRun(t, wt, "log", "--name-only", "--format=", "origin/main..HEAD"); strings.Contains(log, ".env") {
		t.Fatalf("the staged credential was committed:\n%s", log)
	}
}

func TestRunNext_TheEnvironmentIsExactNamesNotFamilies(t *testing.T) {
	g := newRig(t, "edit")
	g.r.PassEnv = []string{"FAKE_", "GIT_"}
	for name, v := range map[string]string{"CLAUDE_BACKUP_TOKEN": "fake-claude-family", "LC_SECRET": "fake-lc", "LC_ALL": "C",
		"GIT_CONFIG_PARAMETERS": "'http.extraHeader=Authorization: fake-header'", "GIT_DIR": "/nowhere", "GIT_AUTHOR_NAME": "Owner",
		"CLAUDE_CODE_USE_ANTHROPIC_AWS": "1", "ANTHROPIC_AWS_BASE_URL": "https://aws.example", "ANTHROPIC_ADMIN_API_KEY": "fake-admin"} {
		t.Setenv(name, v)
	}
	g.add(t, 1, task.P2)
	if res, err := g.r.RunNext(context.Background()); err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v (%s)", res.Reason, err, res.Detail)
	}
	raw, _ := os.ReadFile(g.args + ".env")
	env := string(raw)
	for _, v := range []string{"fake-claude-family", "fake-lc", "fake-header", "GIT_DIR=", "fake-admin"} {
		if strings.Contains(env, v) {
			t.Errorf("%s reached the session", v)
		}
	}
	// A provider switch and its endpoint follow the harness's own patterns, so a new provider is not dropped.
	for _, kv := range []string{"LC_ALL=C", "GIT_AUTHOR_NAME=Owner", "CLAUDE_CODE_USE_ANTHROPIC_AWS=1", "ANTHROPIC_AWS_BASE_URL=https://aws.example"} {
		if !strings.Contains(env, kv) {
			t.Errorf("%s is missing", kv)
		}
	}
}

func TestRunNext_AFolderNamedGcloudInTheSourceIsNotACredential(t *testing.T) {
	g := newRig(t, "crash")
	g.add(t, 1, task.P2)
	first, _ := g.r.RunNext(context.Background())
	wt := first.Worktree.Path
	src := filepath.Join(wt, "internal", "gcloud", "client.go")
	if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("package gcloud\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_MODE", "edit")
	if res, err := g.r.RunNext(context.Background()); err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v", res.Reason, err)
	}
	if strings.Contains(settingsOf(t, g), "internal/gcloud") {
		t.Error("internal/gcloud is denied as if it held credentials")
	}
	if log := gitRun(t, wt, "log", "--name-only", "--format=", "origin/main..HEAD"); !strings.Contains(log, "internal/gcloud/client.go") {
		t.Errorf("the source change in internal/gcloud was not committed:\n%s", log)
	}
}

func TestRunNext_InheritedPathspecAndShallowSettingsDoNotBreakTheCommit(t *testing.T) {
	g := newRig(t, "edit")
	g.add(t, 1, task.P2)
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")
	t.Setenv("GIT_SHALLOW_FILE", filepath.Join(t.TempDir(), "shallow"))
	if res, err := g.r.RunNext(context.Background()); err != nil || res.Reason != store.EndBranchReady {
		t.Fatalf("RunNext = %s, %v (%s); want branch_ready", res.Reason, err, res.Detail)
	}
}

func TestRunNext_TheModelAndTheExplicitEnvironmentReachTheSession(t *testing.T) {
	g := newRig(t, "edit")
	g.r.Model = "vertex:claude-opus-5-5"
	g.r.Env = []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/the-proxy", "ANTHROPIC_API_KEY"} // no =: removed
	t.Setenv("ANTHROPIC_BASE_URL", "https://somewhere-else.example")
	t.Setenv("ANTHROPIC_API_KEY", "stale-key")
	g.add(t, 1, task.P2)
	if _, err := g.r.RunNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(g.args)
	if !strings.Contains(string(raw), "--model\x00vertex:claude-opus-5-5") {
		t.Errorf("the model is not passed: %q", raw)
	}
	env, _ := os.ReadFile(g.args + ".env")
	if !strings.Contains(string(env), "ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/the-proxy") || strings.Contains(string(env), "somewhere-else") {
		t.Errorf("the explicit environment did not win over the inherited one:\n%s", env)
	}
	if strings.Contains(string(env), "ANTHROPIC_API_KEY") {
		t.Error("a name without = in Env should remove that variable")
	}
	if !strings.Contains(settingsOf(t, g), `"name":"ANTHROPIC_BASE_URL"`) {
		t.Error("the proxy address, which holds its key, is not denied to the session's commands")
	}
}

func TestPrompt_CarriesTheDescriptionCutToItsLimit(t *testing.T) {
	short := Prompt(task.Task{Prompt: "Esc clears a hidden filter", Kind: task.KindBug, Priority: task.P2, Description: "Open Costs, press Esc."})
	if !strings.Contains(short, "Description:\nOpen Costs, press Esc.") {
		t.Fatalf("prompt lacks the description:\n%s", short)
	}
	long := Prompt(task.Task{Prompt: "x", Kind: task.KindBug, Priority: task.P2, Description: strings.Repeat("é", descriptionLimit+50)})
	if !strings.Contains(long, "[cut at 20000 characters]") || strings.Count(long, "é") != descriptionLimit {
		t.Fatalf("a long description is not cut at %d characters (%d kept)", descriptionLimit, strings.Count(long, "é"))
	}
	if none := Prompt(task.Task{Prompt: "x", Kind: task.KindBug, Priority: task.P2}); strings.Contains(none, "Description:") {
		t.Fatalf("an empty description is shown:\n%s", none)
	}
}

func TestRunNext_AFailedSessionsOutputNeverShowsTheExplicitEnvironmentsValues(t *testing.T) {
	g := newRig(t, "leakcrash")
	g.r.Env = []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/secret-proxy-key"}
	g.add(t, 1, task.P2)
	res, err := g.r.RunNext(context.Background())
	if err != nil || res.Reason != store.EndCrashed {
		t.Fatalf("RunNext = %s, %v", res.Reason, err)
	}
	if strings.Contains(res.Detail, "secret-proxy-key") || !strings.Contains(res.Detail, "cannot reach [ANTHROPIC_BASE_URL]") {
		t.Fatalf("detail = %q; want the address named, not shown", res.Detail)
	}
}

func TestRunNext_AnInterruptedRunStopsTheSessionAndFreesTheTask(t *testing.T) {
	g := newRig(t, "hangchild")
	tk := g.add(t, 1, task.P2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel once the session has started its child, however long claiming and the worktree took.
	go func() {
		for range 600 {
			if _, err := os.Stat(g.args + ".child"); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
	}()
	res, err := g.r.RunNext(ctx)
	if err != nil || res.Reason != store.EndCrashed || g.status(t, tk.ID) != task.StatusPending {
		t.Fatalf("RunNext = %s, %v, status %s; want crashed and the task waiting again", res.Reason, err, g.status(t, tk.ID))
	}
	if !childGone(t, g.args+".child") {
		t.Fatal("the session's child outlived the interrupted run")
	}
}

func TestRunNext_AnEscapedValueIsHiddenInItsDecodedFormToo(t *testing.T) {
	g := newRig(t, "leakcrash")
	g.r.Env = []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/se%2Fcret-key"}
	t.Setenv("FAKE_LEAK", "http://127.0.0.1:7385/k/se/cret-key") // the harness printed it decoded
	g.add(t, 1, task.P2)
	res, _ := g.r.RunNext(context.Background())
	if strings.Contains(res.Detail, "cret-key") {
		t.Fatalf("detail = %q; the decoded key shows", res.Detail)
	}
}

func TestPrompt_ADescriptionOfExactlyTheLimitIsNotCut(t *testing.T) {
	got := Prompt(task.Task{Prompt: "x", Kind: task.KindBug, Priority: task.P2, Description: strings.Repeat("a", descriptionLimit)})
	if strings.Contains(got, "[cut at") || strings.Count(got, "a") < descriptionLimit {
		t.Fatalf("a description of exactly %d characters was cut", descriptionLimit)
	}
}

func TestRunNext_AHiddenValueIsHiddenWhereverItAppears(t *testing.T) {
	g := newRig(t, "leakcrash")
	g.r.Hidden = []string{"proxy-key-1234"}
	t.Setenv("FAKE_LEAK", "POST /k/proxy-key-1234/v1/messages") // a path, not the whole address
	g.add(t, 1, task.P2)
	res, _ := g.r.RunNext(context.Background())
	if strings.Contains(res.Detail, "proxy-key-1234") || !strings.Contains(res.Detail, "/k/[hidden]/v1/messages") {
		t.Fatalf("detail = %q", res.Detail)
	}
}

func TestTail_DropsAPartialFirstLineWhenItCuts(t *testing.T) {
	cut := &tail{max: 16}
	_, _ = cut.Write([]byte("0123456789-proxy-key\nlast line\n"))
	if got := cut.String(); got != "last line\n" {
		t.Fatalf("tail = %q; a line cut at its start could hold part of a hidden value", got)
	}
	whole := &tail{max: 64}
	_, _ = whole.Write([]byte("one\ntwo\n"))
	if got := whole.String(); got != "one\ntwo\n" {
		t.Fatalf("an uncut tail = %q", got)
	}
}
