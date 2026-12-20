package controller

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// fakeGh plays GitHub for accept. list.json is what `gh pr list` prints (none at first); create opens pull request
// 7 into main at $FAKE_GH_HEAD and writes list.json; every call is appended to calls.
const fakeGh = `#!/bin/sh
D="$FAKE_GH_DIR"
echo "$*" >> "$D/calls"
case "$1 $2" in
"pr list") cat "$D/list.json" 2>/dev/null || echo '[]' ;;
"pr create")
  printf '[{"number":7,"state":"OPEN","headRefOid":"%s","baseRefName":"main","isCrossRepository":false}]' "$FAKE_GH_HEAD" > "$D/list.json"
  echo "https://github.com/zanetworker/aimux/pull/7" ;;
"pr view")
  if [ -e "$D/view.json" ]; then cat "$D/view.json"; else
    printf '{"number":7,"state":"OPEN","headRefOid":"%s","baseRefName":"main","isCrossRepository":false}' "$FAKE_GH_HEAD"; fi ;;
*) echo "fake gh: $*" >&2; exit 2 ;;
esac
`

// acceptRig is an approved task in a clone whose pushes go to a local bare repository (AcceptOptions.remote, the
// tests' stand-in for the task's repository on github.com), with a pre-push hook that
// records any push it sees (accept's must not run it), the fake gh, and a home of its own, so no global git setting
// of the owner's reaches it.
type acceptRig struct {
	boardRig
	remote, ghDir, head string
	opts                AcceptOptions
}

func newAcceptRig(t *testing.T) acceptRig {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	g := acceptRig{boardRig: newBoardRig(t)}
	g.remote = filepath.Join(t.TempDir(), "remote.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", g.remote).CombinedOutput(); err != nil { // #nosec G204 -- test
		t.Fatalf("%v: %s", err, out)
	}
	hook := "#!/bin/sh\necho pushed >> \"$(git rev-parse --git-common-dir)/../pre-push.log\"\n" +
		"[ -e \"$(git rev-parse --git-common-dir)/../hook.fail\" ] && { echo 'fatal: https://owner:ghp_secret123@github.com/x.git refused' >&2; exit 1; }\nexit 0\n"
	if err := os.WriteFile(filepath.Join(g.clone, ".git", "hooks", "pre-push"), []byte(hook), 0o700); err != nil { // #nosec G306 -- an executable hook
		t.Fatal(err)
	}
	g.ghDir = t.TempDir()
	gh := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(gh, []byte(fakeGh), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	g.head = g.git("rev-parse", "task/"+g.approved.ID)
	t.Setenv("FAKE_GH_DIR", g.ghDir)
	t.Setenv("FAKE_GH_HEAD", g.head)
	g.opts = AcceptOptions{GH: gh, remote: g.remote}
	return g
}

func (g acceptRig) place() TaskPlace { return TaskPlace{Clone: g.clone, Repo: "zanetworker/aimux"} }

func (g acceptRig) calls(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(g.ghDir, "calls"))
	return string(b)
}

func (g acceptRig) setList(t *testing.T, json string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(g.ghDir, "list.json"), []byte(json), 0o600); err != nil {
		t.Fatal(err)
	}
}

// reapprove moves the approved task's branch to a new commit made by change, and has it approved there.
func (g acceptRig) reapprove(t *testing.T, change func(wt string, git func(...string))) {
	t.Helper()
	ctx := context.Background()
	wt := filepath.Join(t.TempDir(), "wt")
	g.git("worktree", "add", "-q", wt, "task/"+g.approved.ID)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
		cmd.Dir, cmd.Env = wt, worktree.CleanGitEnv(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	change(wt, git)
	g.git("worktree", "remove", "--force", wt)
	head := g.git("rev-parse", "task/"+g.approved.ID)
	if _, err := RetryTask(ctx, g.home, g.place(), g.approved.ID, false); err != nil { // the approval no longer covers it
		t.Fatal(err)
	}
	withStore(t, g.home, func(st *store.Store) {
		_, r, err := st.ClaimNext(ctx, store.Next{Repo: "zanetworker/aimux", Kinds: []task.Kind{task.KindBug}, Session: "6f1e2d3c-4b5a-4697-8889-aabbccddeeff", Model: "m", Step: store.StepReview})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.EndReview(ctx, r.ID, r.Generation, head, nil); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAcceptTask_OpensThePullRequest(t *testing.T) {
	g := newAcceptRig(t)
	ctx := context.Background()
	r, err := AcceptTask(ctx, g.home, g.place(), g.approved.ID, g.opts)
	if err != nil || r.Status != "pull request open" || !strings.Contains(r.Note, "#7") || !strings.Contains(r.Note, "merge it on GitHub") {
		t.Fatalf("accept: %+v, %v", r, err)
	}
	if got := strings.TrimSpace(gitOut(t, g.remote, "rev-parse", "task/"+g.approved.ID)); got != g.head {
		t.Errorf("the remote's task branch is %q, want the reviewed %s", got, g.head)
	}
	// The owner's hooks build and run the code being pushed: accept's push skips them, and CI checks it on GitHub.
	if _, err := os.Stat(filepath.Join(g.clone, "pre-push.log")); err == nil {
		t.Error("accept's push ran the owner's pre-push hook")
	}
	calls := g.calls(t)
	for _, want := range []string{"pr create --repo github.com/zanetworker/aimux", "--base main", "--head task/" + g.approved.ID, "Closes #1"} {
		if !strings.Contains(calls, want) {
			t.Errorf("gh was not asked %q:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "pr merge") {
		t.Error("accept merged: the owner merges on GitHub")
	}
	if st := statusIn(t, g.home, g.approved.ID); st != task.StatusApproved {
		t.Errorf("the task is %s; it stays approved until the merge is recorded", st)
	}
	if b, _ := ReadTaskBoard(ctx, g.home, g.place()); b.Words[g.approved.ID] != "pull request open" {
		t.Errorf("the list reads %q", b.Words[g.approved.ID])
	}

	// Run again while it is open: the same pull request, nothing published again.
	if r, err := AcceptTask(ctx, g.home, g.place(), g.approved.ID, g.opts); err != nil || r.Status != "pull request open" {
		t.Errorf("again while open: %+v, %v", r, err)
	}
	if n := strings.Count(g.calls(t), "pr create"); n != 1 {
		t.Errorf("pull requests opened: %d", n)
	}

	// The owner merges it on GitHub: run again, and the merge is recorded, nothing published.
	g.setList(t, `[{"number":7,"state":"MERGED","headRefOid":"`+g.head+`","baseRefName":"main","isCrossRepository":false,"mergeCommit":{"oid":"m-1"}}]`)
	r, err = AcceptTask(ctx, g.home, g.place(), g.approved.ID, g.opts)
	if err != nil || r.Status != "done" || !strings.Contains(r.Note, "m-1") {
		t.Fatalf("after the merge: %+v, %v", r, err)
	}
	if statusIn(t, g.home, g.approved.ID) != task.StatusCompleted {
		t.Error("the merged task is not completed")
	}
}

// A merge that is not the reviewed change into main is never recorded as the task's.
func TestAcceptTask_OnlyTheReviewedChangeIntoMainCounts(t *testing.T) {
	for name, list := range map[string]string{
		"merged at another commit": `[{"number":7,"state":"MERGED","headRefOid":"0000000000000000000000000000000000000000","baseRefName":"main","isCrossRepository":false,"mergeCommit":{"oid":"m"}}]`,
		"into another branch":      `[{"number":7,"state":"MERGED","headRefOid":"HEAD","baseRefName":"release","isCrossRepository":false,"mergeCommit":{"oid":"m"}}]`,
		"from a fork":              `[{"number":7,"state":"OPEN","headRefOid":"HEAD","baseRefName":"main","isCrossRepository":true}]`,
	} {
		t.Run(name, func(t *testing.T) {
			g := newAcceptRig(t)
			g.setList(t, strings.ReplaceAll(list, `"HEAD"`, `"`+g.head+`"`))
			var refusal *TaskRefusal
			if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) {
				t.Errorf("%s: %v, want a refusal", name, err)
			}
			if statusIn(t, g.home, g.approved.ID) == task.StatusCompleted {
				t.Error("recorded as done")
			}
		})
	}
}

// What accept publishes is checked first: no credential file in any commit it pushes, and no change to what the
// owner's hooks run (they run with the owner's rights).
func TestAcceptTask_RefusesWhatShouldNotBePublished(t *testing.T) {
	t.Run("a credential in the history", func(t *testing.T) {
		g := newAcceptRig(t)
		g.reapprove(t, func(wt string, git func(...string)) {
			_ = os.MkdirAll(filepath.Join(wt, ".aws"), 0o700)
			_ = os.WriteFile(filepath.Join(wt, ".aws", "credentials"), []byte("secret"), 0o600)
			git("add", ".")
			git("commit", "-qm", "oops")
			git("rm", "-q", ".aws/credentials")
			git("commit", "-qm", "removed again")
		})
		var refusal *TaskRefusal
		if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), ".aws/credentials") {
			t.Errorf("a credential in an earlier commit: %v", err)
		}
		if strings.Contains(g.calls(t), "pr create") {
			t.Error("a pull request was opened")
		}
	})
	t.Run("a credential added in a merge", func(t *testing.T) {
		g := newAcceptRig(t)
		g.reapprove(t, func(wt string, git func(...string)) {
			git("checkout", "-q", "-b", "side")
			_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a"), 0o600)
			git("add", ".")
			git("commit", "-qm", "side")
			git("checkout", "-q", "task/"+g.approved.ID)
			git("merge", "-q", "--no-commit", "--no-ff", "side")
			_ = os.WriteFile(filepath.Join(wt, ".env"), []byte("TOKEN=x"), 0o600)
			git("add", "-f", ".env")
			git("commit", "-qm", "merge, with a credential")
			git("rm", "-q", "--cached", ".env")
			git("commit", "-qm", "removed again")
		})
		var refusal *TaskRefusal
		if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), ".env") {
			t.Errorf("a credential in a merge commit: %v", err)
		}
	})
	t.Run("a credential in a merge, with merge diffs off in the owner's config", func(t *testing.T) {
		g := newAcceptRig(t)
		g.git("config", "log.diffMerges", "off")
		g.git("config", "log.showSignature", "true")
		g.reapprove(t, func(wt string, git func(...string)) {
			git("checkout", "-q", "-b", "side")
			_ = os.WriteFile(filepath.Join(wt, "a.txt"), []byte("a"), 0o600)
			git("add", ".")
			git("commit", "-qm", "side")
			git("checkout", "-q", "task/"+g.approved.ID)
			git("merge", "-q", "--no-commit", "--no-ff", "side")
			_ = os.WriteFile(filepath.Join(wt, ".npmrc"), []byte("x"), 0o600)
			git("add", "-f", ".npmrc")
			git("commit", "-qm", "merge")
			git("rm", "-q", "--cached", ".npmrc")
			git("commit", "-qm", "removed again")
		})
		var refusal *TaskRefusal
		if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), ".npmrc") {
			t.Errorf("a credential in a merge with log.diffMerges=off: %v", err)
		}
	})
	t.Run("a name a trim would change", func(t *testing.T) {
		g := newAcceptRig(t)
		g.reapprove(t, func(wt string, git func(...string)) {
			_ = os.WriteFile(filepath.Join(wt, ".env.example "), []byte("TOKEN=x"), 0o600)
			git("add", "-f", ".")
			git("commit", "-qm", "oops")
		})
		var refusal *TaskRefusal
		if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) {
			t.Errorf(`".env.example " (a credential by its name): %v`, err)
		}
	})
	for _, dir := range []string{"café", "my dir"} {
		t.Run("a credential in "+dir, func(t *testing.T) {
			g := newAcceptRig(t)
			g.reapprove(t, func(wt string, git func(...string)) {
				_ = os.MkdirAll(filepath.Join(wt, dir), 0o700)
				_ = os.WriteFile(filepath.Join(wt, dir, ".env"), []byte("TOKEN=x"), 0o600)
				git("add", "-f", ".")
				git("commit", "-qm", "oops")
				git("rm", "-q", dir+"/.env")
				git("commit", "-qm", "removed again")
			})
			var refusal *TaskRefusal
			if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), dir+"/.env") {
				t.Errorf("a credential in %s: %v", dir, err)
			}
		})
	}
}


// The pull request just opened is read back: one that is not the reviewed commit into main (the branch moved on
// GitHub between the push and the opening, say) is not recorded, and the owner is told not to merge it.
func TestAcceptTask_ThePullRequestOpenedIsReadBack(t *testing.T) {
	g := newAcceptRig(t)
	if err := os.WriteFile(filepath.Join(g.ghDir, "view.json"), []byte(`{"number":7,"state":"OPEN","headRefOid":"1111111111111111111111111111111111111111","baseRefName":"main","isCrossRepository":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var refusal *TaskRefusal
	_, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts)
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "#7") || !strings.Contains(err.Error(), "do not merge") {
		t.Errorf("a pull request at another commit: %v", err)
	}
	if b, _ := ReadTaskBoard(context.Background(), g.home, g.place()); b.Words[g.approved.ID] == "pull request open" {
		t.Error("the pull request was recorded")
	}
}

// A pull request gh reports as anything but open at the reviewed commit is not reported open.
func TestAcceptTask_ANewPullRequestMustBeOpen(t *testing.T) {
	g := newAcceptRig(t)
	if err := os.WriteFile(filepath.Join(g.ghDir, "view.json"), []byte(`{"number":7,"state":"CLOSED","headRefOid":"`+g.head+`","baseRefName":"main","isCrossRepository":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var refusal *TaskRefusal
	if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "closed") {
		t.Errorf("a closed pull request: %v", err)
	}
}


// One accept of a task at a time: a second while the first runs is refused, never run alongside it.
func TestAcceptTask_OneAtATime(t *testing.T) {
	g := newAcceptRig(t)
	unlock, err := lockAccept(g.home, g.approved.ID)
	if err != nil {
		t.Fatal(err)
	}
	var refusal *TaskRefusal
	if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "already") {
		t.Errorf("a second accept: %v", err)
	}
	unlock()
	if _, err := lockAccept(g.home, "../x"); err == nil {
		t.Error("a lock for a task id with a path in it")
	}
	if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); err != nil {
		t.Errorf("once the first ended: %v", err)
	}
}

func TestAcceptTask_Refusals(t *testing.T) {
	g := newAcceptRig(t)
	ctx := context.Background()
	var refusal *TaskRefusal
	if _, err := AcceptTask(ctx, g.home, g.place(), g.waiting.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "not approved") {
		t.Errorf("a task not approved: %v", err)
	}
	g.git("commit", "-q", "--allow-empty", "-m", "moved")
	g.git("branch", "-f", "task/"+g.approved.ID, "HEAD")
	if _, err := AcceptTask(ctx, g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "retry") {
		t.Errorf("a moved branch: %v", err)
	}
	if _, err := AcceptTask(ctx, g.home, TaskPlace{}, g.approved.ID, g.opts); err == nil {
		t.Error("accepted outside a clone of the task's repository")
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
	cmd.Dir, cmd.Env = dir, worktree.CleanGitEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// While accept runs, retry, drop and revise of that task wait their turn: they are refused, so the task cannot
// change between accept's checks and what it publishes.
func TestTaskActions_RefusedWhileAcceptRuns(t *testing.T) {
	g := newAcceptRig(t)
	ctx := context.Background()
	unlock, err := lockAccept(g.home, g.approved.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	var refusal *TaskRefusal
	if _, err := RetryTask(ctx, g.home, g.place(), g.approved.ID, false); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "accept") {
		t.Errorf("retry: %v", err)
	}
	if _, err := DropTask(ctx, g.home, g.place(), g.approved.ID); !errors.As(err, &refusal) {
		t.Errorf("drop: %v", err)
	}
	if _, err := ReviseTask(ctx, g.home, g.approved.ID, "x"); !errors.As(err, &refusal) {
		t.Errorf("revise: %v", err)
	}
	if statusIn(t, g.home, g.approved.ID) != task.StatusApproved {
		t.Error("the task changed")
	}
}


// The push never goes through the clone's git config: an origin, a rewrite, a transport helper or a hook set there
// (a task's session shares that config through its worktree) changes nothing about where the reviewed commit goes.
func TestAcceptTask_IgnoresTheClonesGitConfig(t *testing.T) {
	g := newAcceptRig(t)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", elsewhere).CombinedOutput(); err != nil { // #nosec G204 -- test
		t.Fatalf("%v: %s", err, out)
	}
	g.git("config", "remote.origin.pushurl", elsewhere)
	g.git("config", "remote.origin.vcs", "evil")
	g.git("config", "url."+elsewhere+".insteadOf", g.remote)
	g.git("config", "url."+elsewhere+".pushInsteadOf", g.remote)
	g.git("config", "core.hooksPath", filepath.Join(g.clone, ".git", "hooks"))
	if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if got := strings.TrimSpace(gitOut(t, g.remote, "rev-parse", "task/"+g.approved.ID)); got != g.head {
		t.Errorf("the task's repository holds %q, want %s", got, g.head)
	}
	if out, _ := exec.Command("git", "-C", elsewhere, "rev-parse", "--verify", "-q", "task/"+g.approved.ID).Output(); len(out) > 0 { // #nosec G204 -- test
		t.Error("the clone's config sent the push elsewhere")
	}
	if _, err := os.Stat(filepath.Join(g.clone, "pre-push.log")); err == nil {
		t.Error("a hook ran")
	}
}

// A clone with replace refs is refused: what a review read through them may not be what a push sends.
func TestAcceptTask_RefusesReplaceRefs(t *testing.T) {
	g := newAcceptRig(t)
	g.git("replace", g.head, g.git("rev-parse", "HEAD"))
	var refusal *TaskRefusal
	if _, err := AcceptTask(context.Background(), g.home, g.place(), g.approved.ID, g.opts); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "replace") {
		t.Errorf("replace refs: %v", err)
	}
}
