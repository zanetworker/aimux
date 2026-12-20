package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/zanetworker/aimux/internal/task"
	taskrunner "github.com/zanetworker/aimux/internal/task/runner"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

// AcceptOptions is how AcceptTask reaches GitHub: GH is the gh command ("" is gh on PATH) and Progress, when set,
// hears what it is doing.
type AcceptOptions struct {
	GH       string
	Progress func(string)

	remote string // tests only: push here instead of the task's repository on github.com
}

// prState is a pull request as gh lists it.
type prState struct {
	Number      int                   `json:"number"`
	State       string                `json:"state"`
	HeadRefOid  string                `json:"headRefOid"`
	BaseRefName string                `json:"baseRefName"`
	CrossRepo   bool                  `json:"isCrossRepository"`
	MergeCommit *struct{ Oid string } `json:"mergeCommit"`
}

// AcceptTask publishes an approved task's change for the owner to merge: it pushes exactly the commit its review
// read to the task's branch, and opens the pull request into main that closes the issue. The owner's pre-push hooks
// do not run on that push: they build and run the code being pushed, which would execute an agent's change with the
// owner's rights outside its guard rails; the commit was reviewed, and CI checks it on GitHub before the merge. The owner merges it on GitHub, where CI runs; running accept
// again afterwards records the merge and completes the task, but only a merge of that commit into main, from the
// task's own repository. Running it again before is safe: an open pull request at that commit is reused, and nothing
// is pushed or opened twice.
//
// Before anything is pushed it refuses (a TaskRefusal): a task not approved, or whose branch moved since its review;
// a security task (published privately, not built yet); a credential file in any commit it would push, merges
// included; a push of origin that would go anywhere but the task's repository on github.com; and a second accept of
// the task while one runs.
func AcceptTask(ctx context.Context, home string, place TaskPlace, id string, opts AcceptOptions) (TaskActionResult, error) {
	if opts.GH == "" {
		opts.GH = "gh"
	}
	say := func(s string) {
		if opts.Progress != nil {
			opts.Progress(s)
		}
	}
	st, ok, err := openTasks(home)
	if err != nil {
		return TaskActionResult{}, err
	}
	if !ok {
		return TaskActionResult{}, fmt.Errorf("%w: no task %s; see: aimux tasks", store.ErrNotFound, id)
	}
	defer func() { _ = st.Close() }()
	unlock, err := lockAccept(home, id)
	if err != nil {
		return TaskActionResult{}, err
	}
	defer unlock()
	v, err := ReadTaskScreen(ctx, st, home, place, id, false)
	if err != nil {
		return TaskActionResult{}, err
	}
	t := v.Task
	clone := place.of(t)
	switch {
	case t.Status != task.StatusApproved:
		return TaskActionResult{}, refused("%s is not approved (it is %s); accept takes a change a review approved", id, TaskStatusWord(t.Status))
	case clone == "":
		return TaskActionResult{}, errNoTaskClone
	case !v.Branch.Exists || v.Reviewed == "" || v.Moved:
		return TaskActionResult{}, refused("%s's branch is not at the commit its review approved; have it reviewed again: aimux tasks retry %s", id, id)
	case t.Kind == task.KindSecurity:
		return TaskActionResult{}, refused("%s is a security task: its change is published privately, which accept does not do yet; publish it by hand", id)
	}
	head, branch, repo := v.Reviewed, "task/"+id, "github.com/"+t.Repo
	// The push goes to this fixed address from a repository of its own (see pushReviewed), never through the
	// clone's config, which a task's session shares through its worktree.
	dest := opts.remote
	if dest == "" {
		dest = "https://github.com/" + t.Repo + ".git"
	}
	refs, err := taskGitRaw(ctx, clone, "for-each-ref", "--count=1", "refs/replace/")
	if err != nil {
		return TaskActionResult{}, fmt.Errorf("listing the clone's replace refs: %w", err)
	}
	if strings.TrimSpace(refs) != "" {
		return TaskActionResult{}, refused("this clone has git replace refs (refs/replace/): what a review read through them may not be what a push sends; remove them (git replace -d) first")
	}
	base, err := taskGitRaw(ctx, clone, "merge-base", "refs/remotes/origin/main", head)
	base = strings.TrimSpace(base)
	if err != nil {
		return TaskActionResult{}, fmt.Errorf("where %s left origin/main is unknown here (no origin/main?): %w", branch, err)
	}
	if err := checkHistory(ctx, clone, base, head); err != nil {
		return TaskActionResult{}, err
	}
	if _, err := st.BeginAccept(ctx, id, head); err != nil {
		return TaskActionResult{}, err
	}

	// What GitHub holds decides what is left: the merge (recorded), the open pull request (reused), or nothing yet.
	prs, err := ghPRs(ctx, opts.GH, clone, repo, branch)
	if err != nil {
		return TaskActionResult{}, err
	}
	for _, p := range prs {
		ours := p.HeadRefOid == head && p.BaseRefName == "main" && !p.CrossRepo
		switch {
		case p.State == "MERGED" && ours && p.MergeCommit != nil:
			if err := stillApproved(ctx, st, home, place, id, head); err != nil {
				return TaskActionResult{}, err
			}
			if err := st.FinishAccept(context.WithoutCancel(ctx), id, head, p.MergeCommit.Oid); err != nil {
				return TaskActionResult{}, changedMeanwhile(id, err)
			}
			return TaskActionResult{ID: id, Status: "done", Note: fmt.Sprintf("merged as %s (pull request #%d)", short(p.MergeCommit.Oid), p.Number)}, nil
		case p.State == "OPEN" && ours:
			if err := stillApproved(ctx, st, home, place, id, head); err != nil {
				return TaskActionResult{}, err
			}
			if err := st.SetAcceptPR(ctx, id, head, p.Number); err != nil {
				return TaskActionResult{}, changedMeanwhile(id, err)
			}
			return openResult(id, p.Number), nil
		case p.State == "OPEN" || p.State == "MERGED":
			return TaskActionResult{}, refused("pull request #%d for %s is not the reviewed change into main (it is %s at %s into %s%s); close it or set it right, then run accept again",
				p.Number, branch, strings.ToLower(p.State), short(p.HeadRefOid), p.BaseRefName, map[bool]string{true: ", from a fork"}[p.CrossRepo])
		}
	}
	if err := stillApproved(ctx, st, home, place, id, head); err != nil {
		return TaskActionResult{}, err
	}
	say("pushing " + short(head) + " to " + branch)
	if err := pushReviewed(ctx, opts.GH, clone, dest, head, branch); err != nil {
		return TaskActionResult{}, err
	}
	if err := stillApproved(ctx, st, home, place, id, head); err != nil {
		return TaskActionResult{}, fmt.Errorf("%s was pushed, but: %w", branch, err)
	}
	say("opening the pull request")
	pr, err := openPR(ctx, opts.GH, clone, repo, t, branch, v)
	if err != nil {
		return TaskActionResult{}, err
	}
	// Read back: the branch may have moved on GitHub between the push and the opening.
	p, err := ghPR(ctx, opts.GH, clone, repo, pr)
	if err != nil {
		return TaskActionResult{}, err
	}
	if p.State == "MERGED" && p.HeadRefOid == head && p.BaseRefName == "main" && !p.CrossRepo {
		return TaskActionResult{}, refused("pull request #%d was merged already; run aimux tasks accept %s again to record it", pr, id)
	}
	if p.State != "OPEN" || p.HeadRefOid != head || p.BaseRefName != "main" || p.CrossRepo {
		return TaskActionResult{}, refused("pull request #%d is not the reviewed change (%s into main) open: it is %s at %s into %s; do not merge it, close it and run accept again",
			pr, short(head), strings.ToLower(p.State), short(p.HeadRefOid), p.BaseRefName)
	}
	if err := stillApproved(ctx, st, home, place, id, head); err != nil {
		return TaskActionResult{}, fmt.Errorf("pull request #%d was opened, but: %w", pr, err)
	}
	if err := st.SetAcceptPR(ctx, id, head, pr); err != nil {
		return TaskActionResult{}, changedMeanwhile(id, err)
	}
	return openResult(id, pr), nil
}

func openResult(id string, pr int) TaskActionResult {
	return TaskActionResult{ID: id, Status: "pull request open",
		Note: fmt.Sprintf("pull request #%d is open; merge it on GitHub once CI passes, then aimux tasks accept %s records it", pr, id)}
}

// checkHistory refuses a push of base..head that would publish a credential file in any of its commits, merges
// included (against each parent), even one a later commit removed.
func checkHistory(ctx context.Context, clone, base, head string) error {
	out, err := taskGitRaw(ctx, clone, "log", "--diff-merges=separate", "--no-renames", "--no-show-signature", "--format=", "--name-only", "-z", base+".."+head)
	if err != nil {
		return err
	}
	for _, p := range strings.Split(out, "\x00") {
		p = strings.TrimPrefix(p, "\n") // the line break git puts between commits, never part of a name
		if p != "" && taskrunner.CredentialPath(p) {
			return refused("a commit accept would push holds a credential file (%s), even if a later one removed it; take it out of the branch's history first", p)
		}
	}
	return nil
}

// pushReviewed pushes head, and only head, to branch at dest. It copies head into an empty repository of its own
// and pushes from there with no global, system or repository config, so nothing the clone's config says (origin, a
// rewrite, a transport helper, hooks, tags, submodules, replace refs) reaches the push; gh is its only credential.
// What git prints reaches the owner with credentials in addresses taken out.
func pushReviewed(ctx context.Context, ghPath, clone, dest, head, branch string) error {
	tmp, err := os.MkdirTemp("", "aimux-accept-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	env := append(worktree.CleanGitEnv(os.Environ()), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TEMPLATE_DIR=",
		"GIT_TERMINAL_PROMPT=0")
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)...) // #nosec G204 -- fixed arguments
		cmd.Dir, cmd.Env = tmp, env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%w\n%s", err, worktree.RedactAddresses(strings.TrimSpace(string(out))))
		}
		return nil
	}
	if err := run("init", "-q", "--bare", "--template=", "."); err != nil { // no template: it could carry a config
		return err
	}
	// The clone serves exactly head (by id), whatever its branches say now.
	if err := run("fetch", "-q", "--no-tags", "--upload-pack=git -c uploadpack.allowAnySHA1InWant=true -c core.hooksPath="+os.DevNull+" upload-pack", clone, head); err != nil {
		return fmt.Errorf("copying %s out of the clone: %w", short(head), err)
	}
	helper := "!" + ghPath + " auth git-credential"
	if err := run("-c", "credential.helper=", "-c", "credential.helper="+helper, "push", "--no-verify", "--no-follow-tags",
		"--recurse-submodules=no", dest, head+":refs/heads/"+branch); err != nil {
		return fmt.Errorf("push of %s to %s: %w", short(head), branch, err)
	}
	return nil
}

// acceptLocks is where accept's per-task locks are, under home.
func acceptLock(home, id string) string {
	dir, _ := TaskPaths(home, "")
	return filepath.Join(dir, "accept-"+id+".lock")
}

// lockAccept holds task id's accept lock until unlock: one accept of a task at a time, across processes. A lock held
// elsewhere is a TaskRefusal.
func lockAccept(home, id string) (unlock func(), err error) {
	if !validTaskID.MatchString(id) {
		return nil, fmt.Errorf("%w: no task %s", store.ErrNotFound, id)
	}
	f, err := os.OpenFile(acceptLock(home, id), os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- a path aimux builds
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { // #nosec G115 -- a small fd
		_ = f.Close()
		return nil, refused("%s is already being accepted by another aimux; let it finish", id)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil // #nosec G115 -- a small fd
}

// waitForAccept holds task id's accept lock for an action that changes the task (retry, drop, revise), so it never
// runs while accept is between its checks and what it publishes; while accept runs it is a TaskRefusal. An id that
// is not a task id takes no lock: the action itself says there is no such task.
func waitForAccept(home, id string) (func(), error) {
	if !validTaskID.MatchString(id) {
		return func() {}, nil
	}
	unlock, err := lockAccept(home, id)
	var refusal *TaskRefusal
	if errors.As(err, &refusal) {
		return nil, refused("%s is being accepted (its pull request is being opened); try again once that ends", id)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return func() {}, nil // no task folder yet: no accept can be running
	}
	if err != nil {
		return nil, fmt.Errorf("the lock that keeps %s from changing while it is accepted: %w", id, err)
	}
	return unlock, nil
}

var validTaskID = regexp.MustCompile(`^t-[0-9a-f]{1,32}$`)

// stillApproved re-reads task id just before accept publishes or records anything: approved, and its latest review
// approved exactly head. A task revised, retried, dropped or reviewed again meanwhile is refused, nothing published.
func stillApproved(ctx context.Context, st *store.Store, home string, place TaskPlace, id, head string) error {
	v, err := ReadTaskScreen(ctx, st, home, place, id, false)
	if err != nil {
		return err
	}
	if v.Task.Status != task.StatusApproved || v.Reviewed != head || v.Moved {
		return refused("%s changed while accept ran (revised, retried, dropped or reviewed again): nothing more was done; see it with: aimux tasks get %s", id, id)
	}
	return nil
}

// changedMeanwhile is a store write refused because the task moved on during accept (revised, retried, dropped).
func changedMeanwhile(id string, err error) error {
	if errors.Is(err, store.ErrStale) {
		return &TaskRefusal{Msg: id + " changed while accept ran (revised, retried or dropped): nothing was recorded; see it with: aimux tasks get " + id, Err: err}
	}
	return err
}

// openPR opens the pull request of branch into main that closes the task's issue, and returns its number.
func openPR(ctx context.Context, ghPath, clone, repo string, t task.Task, branch string, v TaskDetail) (int, error) {
	var body strings.Builder
	if t.Issue > 0 {
		fmt.Fprintf(&body, "Closes #%d\n\n", t.Issue)
	}
	fmt.Fprintf(&body, "A task aimux ran (%s), accepted by its owner. The commit is the one its last review approved.\n\n", t.ID)
	for _, r := range v.Rounds {
		fmt.Fprintf(&body, "- Round %d: fixed on %s", r.N, r.Fix.Model)
		if r.Review != nil {
			fmt.Fprintf(&body, ", reviewed on %s: %s", r.Review.Model, r.Verdict)
		}
		body.WriteString("\n")
	}
	title := t.Prompt
	if t.Issue > 0 {
		title = fmt.Sprintf("%s (#%d)", t.Prompt, t.Issue)
	}
	out, err := gh(ctx, ghPath, clone, "pr", "create", "--repo", repo, "--base", "main", "--head", branch, "--title", title, "--body", body.String())
	if err != nil {
		return 0, err
	}
	addr := strings.TrimSpace(out)
	n, err := strconv.Atoi(addr[strings.LastIndex(addr, "/")+1:])
	if err != nil {
		return 0, fmt.Errorf("gh pr create answered %q, not a pull request's address", addr)
	}
	return n, nil
}

func ghPRs(ctx context.Context, ghPath, clone, repo, branch string) ([]prState, error) {
	out, err := gh(ctx, ghPath, clone, "pr", "list", "--repo", repo, "--head", branch, "--state", "all", "--json", "number,state,headRefOid,baseRefName,isCrossRepository,mergeCommit")
	if err != nil {
		return nil, err
	}
	var prs []prState
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	return prs, nil
}

func gh(ctx context.Context, ghPath, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, ghPath, args...) // #nosec G204 -- gh with arguments aimux built
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("gh is not installed, and accept opens the pull request with it")
		}
		return "", fmt.Errorf("gh %s %s: %w: %s", args[0], args[1], err, worktree.RedactAddresses(strings.TrimSpace(stderr.String())))
	}
	return string(out), nil
}

func ghPR(ctx context.Context, ghPath, clone, repo string, n int) (prState, error) {
	out, err := gh(ctx, ghPath, clone, "pr", "view", strconv.Itoa(n), "--repo", repo, "--json", "number,state,headRefOid,baseRefName,isCrossRepository")
	if err != nil {
		return prState{}, err
	}
	var p prState
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		return prState{}, fmt.Errorf("gh pr view %d: %w", n, err)
	}
	return p, nil
}

// taskGitRaw runs a read-only git command in dir and returns its standard output untouched.
func taskGitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.quotePath=false"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
