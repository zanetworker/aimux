// Package runner runs aimux's tasks: it takes the most urgent waiting fix of its repository, claims it, gives it
// a worktree, starts a guarded headless session with the task as its prompt, and records how the attempt ended.
// The runner does the bookkeeping, never the model: it commits the session's changes itself, and the agent is
// told nothing about claims, attempts or branches.
//
// This is a core package: it must not import bubbletea, lipgloss or any frontend package.
package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/zanetworker/aimux/internal/harnessconfig"
	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
	"github.com/zanetworker/aimux/internal/task/worktree"
)

var (
	// ErrNoTask is no waiting fix for the runner's repository.
	ErrNoTask = errors.New("no task waiting")
	// ErrHarness is a harness that cannot run a task: none, or one that is not Guarded, Headless and a
	// SessionStarter.
	ErrHarness = errors.New("harness cannot run tasks unattended")
)

// fixKinds are the kinds of task a runner fixes; research and spikes are not changes to merge.
var fixKinds = []task.Kind{task.KindBug, task.KindUX, task.KindChore, task.KindSecurity}

// baseEnv are the variables any session gets besides the harness's own (HeadlessEnv): enough to run programs,
// nothing that holds a credential. An entry ending in _ is a prefix.
var baseEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "TMPDIR", "TZ", "LANG", "LC_ALL", "LC_CTYPE",
	"LC_MESSAGES", "LC_COLLATE", "LC_NUMERIC", "LC_TIME", "LC_MONETARY"}

// allowed reports whether name is one of names, where an entry ending in _ is a prefix and one holding * a
// pattern (path.Match).
func allowed(name string, names []string) bool {
	for _, n := range names {
		if matched, _ := path.Match(n, name); name == n || matched || (strings.HasSuffix(n, "_") && strings.HasPrefix(name, n)) {
			return true
		}
	}
	return false
}

// credentialDirs are folders that hold nothing but credentials; one found in a worktree is denied whole.
var credentialDirs = []string{".aws", ".docker", ".ssh", ".gnupg", ".kube", ".azure", "legacy_credentials"}

// errStagedDenied is a denied path an earlier attempt or the owner left staged: retrying cannot clear it.
var errStagedDenied = errors.New("a denied path is staged")

// credentialFile reports whether a file name is a credential's: env files (not their committed examples), login
// files and private keys.
func credentialFile(name string) bool {
	switch name {
	case ".env.example", ".env.sample", ".env.template":
		return false
	case ".env", ".netrc", ".npmrc", ".pypirc", ".git-credentials", ".pgpass", ".dockercfg", ".htpasswd",
		"auth.json", "credentials", "credentials.json", "secrets.json", "token.json",
		"application_default_credentials.json", "access_tokens.db", "credentials.db", "adc.json", // gcloud's, wherever its folder is
		"mcp-oauth-tokens.json", "credentials.enc": // OAuth token caches and encrypted credential stores
		return true
	}
	return strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") ||
		strings.HasPrefix(name, "id_rsa") || strings.HasPrefix(name, "id_ed25519") || strings.HasPrefix(name, "id_ecdsa")
}

// CredentialPath reports whether a path in a change (slash-separated, from the repository's root) is a credential:
// its file name is one, or a folder on its way holds nothing but credentials.
func CredentialPath(p string) bool {
	parts := strings.Split(p, "/")
	for i, part := range parts[:len(parts)-1] {
		if slices.Contains(credentialDirs, part) || (part == "gcloud" && i > 0 && parts[i-1] == ".config") {
			return true
		}
	}
	return credentialFile(parts[len(parts)-1])
}

// credentialFiles lists the credential files and folders in the worktree at dir, outside git's own folder, and
// the root .env whether or not one exists yet.
func credentialFiles(dir string) ([]string, error) {
	found := []string{filepath.Join(dir, ".env")}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		gcloud := d.Name() == "gcloud" && filepath.Base(filepath.Dir(p)) == ".config" // gcloud's own folder, not a package
		if d.IsDir() && (slices.Contains(credentialDirs, d.Name()) || gcloud) {
			found = append(found, p)
			return filepath.SkipDir
		}
		if !d.IsDir() && credentialFile(d.Name()) && p != found[0] {
			found = append(found, p)
		}
		return nil
	})
	return found, err
}

// Runner runs one task at a time of Repo from Store in worktrees of Worktrees, whose clone must be Repo's.
type Runner struct {
	Store     *store.Store
	Repo      string // owner/name; the runner takes only this repository's tasks
	Worktrees *worktree.Manager
	Host      harnessconfig.Host  // the harness; it must be Guarded, Headless and a SessionStarter
	Binary    string              // the harness's command, such as "claude"
	Guard     harnessconfig.Guard // hosts, credential files and variables; the worktree is set per task
	Timeout   time.Duration       // how long one attempt may run
	// PassEnv names variables beyond the basics and the harness's own that sessions get, such as GOPATH (an entry
	// ending in _ is a prefix). Everything else in the runner's environment is withheld.
	PassEnv []string
	// Model is the model fix sessions use, such as the implement role's; empty is the harness's default.
	Model string
	// ReviewModel is the model reviews run on, such as the review role's; empty: the runner reviews nothing.
	ReviewModel string
	// ReviewEnv is set over Env for reviews, as Env is for every session: its model may need other credentials.
	ReviewEnv []string
	// OnStart, when set, is told what is about to run, once, just before its session starts.
	OnStart func(Result)
	// Vendor names the company behind a model. With it set, a review runs only when its model's vendor differs from
	// the one that made the fix, as recorded on the fix's attempt.
	Vendor func(model string) string
	// Env are NAME=value pairs sessions get whatever the runner's own environment says, such as the model proxy's
	// address: they win over an inherited variable of the same name. A NAME with no = removes that variable.
	Env []string
	// Hidden are values never shown in what an attempt reports, in any encoding, such as the model proxy's key.
	// Env's values are hidden too.
	Hidden []string
}

// Result is how one attempt went.
type Result struct {
	Task     task.Task
	Attempt  store.Attempt
	Worktree worktree.Worktree
	Reason   store.EndReason
	Commit   string        // the commit the runner made of the session's own changes; empty when there were none
	Review   *store.Review // the review, when the attempt was one and gave a verdict
	Detail   string        // why the attempt ended as it did when that is not plain
}

// RunNext runs the most urgent waiting fix of Repo once. It returns ErrNoTask when nothing waits and ErrHarness,
// before claiming anything, for a harness that cannot be guarded. An attempt that ran returns its Result with a
// nil error, however it ended.
func (r *Runner) RunNext(ctx context.Context) (res Result, err error) {
	if r.Host == nil {
		return Result{}, fmt.Errorf("%w: none configured", ErrHarness)
	}
	guarded, ok1 := r.Host.(harnessconfig.Guarded)
	headless, ok2 := r.Host.(harnessconfig.Headless)
	starter, ok3 := r.Host.(harnessconfig.SessionStarter)
	if !ok1 || !ok2 || !ok3 {
		return Result{}, fmt.Errorf("%w: %s", ErrHarness, r.Host.Name())
	}
	session := uuid.NewString()
	// A waiting fix first; then, when the runner reviews, a branch waiting for its review.
	step, model := store.StepFix, r.Model
	// The claim names this process, so one it leaves behind (killed, the machine restarted) can be released.
	res.Task, res.Attempt, err = r.Store.ClaimNext(ctx, store.Next{Repo: r.Repo, Kinds: fixKinds, Session: session, Model: model, Vendor: r.vendorOf(model),
		RunnerPID: os.Getpid()})
	if errors.Is(err, store.ErrNotFound) && r.ReviewModel != "" {
		step, model = store.StepReview, r.ReviewModel
		res.Task, res.Attempt, err = r.Store.ClaimNext(ctx, store.Next{Repo: r.Repo, Kinds: fixKinds, Session: session, Model: model,
			Vendor: r.vendorOf(model), Step: step, RunnerPID: os.Getpid()})
	}
	if errors.Is(err, store.ErrNotFound) {
		return Result{}, ErrNoTask
	}
	if err != nil {
		return Result{}, err
	}
	// The attempt is recorded as ended even when the caller's context is done.
	end := func(reason store.EndReason, detail string) error {
		res.Reason, res.Detail = reason, detail
		// Kept for the task screen, with what the output hides hidden there too.
		return r.Store.EndAttemptWith(context.WithoutCancel(ctx), res.Attempt.ID, res.Attempt.Generation, reason, r.hide(detail))
	}
	// finish ends the attempt, then returns the result it filled in: in "return res, end(...)" Go does not say
	// whether res is read before or after end has set its reason.
	finish := func(reason store.EndReason, detail string) (Result, error) {
		err := end(reason, detail)
		return res, err
	}
	fail := func(err error) (Result, error) {
		if errors.Is(err, errStagedDenied) {
			return finish(store.EndBlocked, err.Error()) // the owner has to clear it
		}
		ended := end(store.EndCrashed, err.Error())
		return res, errors.Join(err, ended)
	}

	fix, err := r.Store.LastReadyFix(ctx, res.Task.ID)
	if err != nil {
		return fail(err)
	}
	var prompt, reviewed string
	if step == store.StepReview {
		// A review reads the task's branch as it is now, in a disposable checkout of its own: nothing the reviewer
		// does reaches the task's worktree or any file of the owner's. Its verdict is about that commit alone.
		if r.Vendor != nil && (fix.Vendor == "" || fix.Vendor == r.Vendor(model)) {
			return finish(store.EndBlocked, fmt.Sprintf("the review model %s is not another vendor's than the fix's (%s, vendor %s), so its review would be no second opinion",
				model, cmp.Or(fix.Model, "unknown"), cmp.Or(fix.Vendor, "unknown")))
		}
		// Not cut short by Ctrl+C either: a missing branch must not be mistaken for an interrupted lookup.
		lookup := context.WithoutCancel(ctx)
		if reviewed, err = git(lookup, r.Worktrees.Clone, "rev-parse", "--verify", "-q", "refs/heads/"+branchOf(res.Task.ID)); err != nil {
			return finish(store.EndBlocked, "the task's branch is not in this clone; run aimux tasks start in the clone its fix ran in")
		}
		// The branch must still hold the ready fix: a branch reset to main, or another clone's partial work, is not it.
		if fix.Head == "" {
			return finish(store.EndBlocked, "no ready fix is recorded for this task, so there is nothing to review; aimux tasks retry "+res.Task.ID+" makes one")
		}
		if _, err := git(lookup, r.Worktrees.Clone, "merge-base", "--is-ancestor", fix.Head, reviewed); err != nil {
			return finish(store.EndBlocked, "the task's branch no longer holds its ready fix ("+fix.Head[:min(12, len(fix.Head))]+"); put it back, then: aimux tasks retry "+res.Task.ID)
		}
		// What the reviewer would read: the change against main. None at all would be approved for nothing; one
		// that touches a credential file would hand the reviewer its contents through git, which the guard cannot
		// deny. Neither is reviewed. With renames split, a renamed or deleted credential is listed by its own name.
		// The base is resolved once, to a commit: a fetch of origin/main while the reviewer works (another task
		// starting) cannot change what it reads, or show it what this check did not see.
		base, err := gitRaw(lookup, r.Worktrees.Clone, "merge-base", "refs/remotes/origin/main", reviewed) // stdout only; never a local branch named origin/main
		if err != nil {
			return fail(err)
		}
		base = strings.TrimSpace(base)
		changed, err := gitRaw(lookup, r.Worktrees.Clone, "diff", "--name-only", "--no-renames", "-z", base+".."+reviewed)
		if err != nil {
			return fail(err)
		}
		paths := strings.FieldsFunc(changed, func(c rune) bool { return c == 0 })
		if len(paths) == 0 {
			return finish(store.EndBlocked, "the task's branch changes nothing against main, so there is nothing to review")
		}
		if i := slices.IndexFunc(paths, CredentialPath); i >= 0 {
			return finish(store.EndBlocked, "the change touches a credential file ("+paths[i]+"), whose contents the reviewer would read; take it out of the branch, then: aimux tasks retry "+res.Task.ID)
		}
		id := fmt.Sprintf("%s-review-%d", res.Task.ID, res.Attempt.Generation)
		// Not cut short by Ctrl+C (git runs in a process group of its own): the session after it stops instead.
		if res.Worktree, err = r.Worktrees.CreateAt(context.WithoutCancel(ctx), id, reviewed); err != nil {
			return fail(err)
		}
		defer func() {
			_ = r.Worktrees.Discard(context.WithoutCancel(ctx), id)
			// What is left to read is the task's own worktree, not the checkout just removed.
			if wt, err := r.Worktrees.Open(context.WithoutCancel(ctx), res.Task.ID); err == nil {
				res.Worktree = wt
			}
		}()
		if _, err := os.Lstat(filepath.Join(res.Worktree.Path, reviewFile)); err == nil {
			return finish(store.EndBlocked, "the branch itself holds "+reviewFile+", so a verdict could not be told from it; remove it from the branch, then: aimux tasks retry "+res.Task.ID)
		}
		notes, err := r.Store.AnsweredNotes(ctx, res.Task.ID)
		if err != nil {
			return fail(err)
		}
		prompt = ReviewPrompt(res.Task, base, notes...)
	} else {
		// A ready fix from before vendors were recorded can never be reviewed independently: it is made again from
		// main, its branch kept under another name, so the vendor recorded is the one whose work the branch holds.
		fresh := fix.Head != "" && fix.Vendor == "" && r.Vendor != nil
		if fresh {
			if done, detail, err := r.setAside(ctx, res.Task.ID, res.Attempt.Generation); err != nil {
				return fail(err)
			} else if !done {
				return finish(store.EndBlocked, detail)
			}
			fix = store.AttemptRecord{} // nothing of the old fix to hold
		}
		if _, err := r.Worktrees.Open(ctx, res.Task.ID); errors.Is(err, worktree.ErrNotFound) && fix.Head != "" {
			// A fix that ran has a branch somewhere: a fresh one from main here would drop it.
			return finish(store.EndBlocked, "the task's worktree is not in this clone; run aimux tasks start in the clone its fix ran in")
		}
		if res.Worktree, err = r.worktree(ctx, res.Task.ID); err != nil {
			return fail(err)
		}
		if off, err := offBranch(ctx, res.Worktree.Path, branchOf(res.Task.ID)); err != nil || off != "" {
			if err != nil {
				return fail(err)
			}
			return finish(store.EndBlocked, off)
		}
		// Rework starts from what was last reviewed (or, before any review, the ready fix), never from a branch
		// that lost it: the findings it answers are about that code.
		base := fix.Head
		reviews, err := r.Store.Reviews(ctx, res.Task.ID)
		if err != nil {
			return fail(err)
		}
		if n := len(reviews); n > 0 && reviews[n-1].Head != "" && !fresh {
			base = reviews[n-1].Head
		}
		if base != "" {
			if _, err := git(ctx, res.Worktree.Path, "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
				return finish(store.EndBlocked, "the task's branch no longer holds what was last reviewed ("+base[:min(12, len(base))]+"); put it back, then: aimux tasks retry "+res.Task.ID)
			}
		}
		// A failed session's changes were committed when it failed, so anything here is no attempt's: the owner's.
		// Credential files and the caller's denied paths are left out: they are never committed anyway.
		deny, err := r.denied(res.Worktree.Path)
		if err != nil {
			return fail(err)
		}
		// A credential already staged would be refused at the commit, after a whole session: refuse it now.
		if staged, err := stagedDenied(ctx, res.Worktree.Path, deny); err != nil || staged != "" {
			if err != nil {
				return fail(err)
			}
			return finish(store.EndBlocked, fmt.Sprintf("%s: %s; unstage it, then: aimux tasks retry %s", errStagedDenied, staged, res.Task.ID))
		}
		if changed, err := changesBesides(ctx, res.Worktree.Path, deny); err != nil || changed != "" {
			if err != nil {
				return fail(err)
			}
			return finish(store.EndBlocked, "the worktree has changes no attempt made ("+changed+"); commit or remove them, then: aimux tasks retry "+res.Task.ID)
		}
		open, err := r.openFindings(ctx, res.Task.ID)
		if err != nil {
			return fail(err)
		}
		if fresh {
			open = nil // they were about the old fix's code
		}
		notes, err := r.Store.OwnerNotes(ctx, res.Task.ID)
		if err != nil {
			return fail(err)
		}
		prompt = Prompt(open, res.Task, notes...)
	}
	wt := res.Worktree.Path
	deny, err := r.denied(wt)
	if err != nil {
		return fail(err)
	}
	// Files git ignores when the session starts are the owner's (a local database, a config): a session that
	// takes away the rule that ignored them must not get them committed, so they stay out of every commit.
	ignored, err := ignoredFiles(ctx, wt)
	if err != nil {
		return fail(err)
	}
	deny = append(deny, ignored...)
	env := withEnv(sessionEnv(os.Environ(), append(slices.Clone(r.PassEnv), headless.HeadlessEnv()...)), r.Env)
	if step == store.StepReview {
		env = withEnv(env, r.ReviewEnv)
	}
	g := r.Guard
	g.Worktree = wt
	g.DenyFiles = deny
	g.DenyEnv = slices.Clone(g.DenyEnv)
	for _, kv := range env {
		// The harness's own variables stay in its process but are kept from the commands it runs.
		if name, _, _ := strings.Cut(kv, "="); allowed(name, headless.HeadlessEnv()) && !slices.Contains(g.DenyEnv, name) {
			g.DenyEnv = append(g.DenyEnv, name)
		}
	}
	// A unique, owner-only file of this attempt's own: never one a symlink or an earlier file could stand in for.
	settings, err := os.CreateTemp(r.Worktrees.Root, ".guard-*.json")
	if err != nil {
		return fail(err)
	}
	_ = settings.Close()
	g.SettingsFile = settings.Name()
	defer func() { _ = os.Remove(g.SettingsFile) }()
	guard, err := guarded.GuardArgs(g)
	if err != nil {
		return fail(err)
	}
	args := append(append(guard, starter.SessionArgs(session)...), headless.HeadlessArgs(model)...)

	if r.OnStart != nil {
		r.OnStart(res)
	}
	// The session's process group goes on the claim as soon as it starts: whatever the agent starts stays in it,
	// so a release can tell when nothing of the session runs, whatever happened to this runner.
	group := func(pgid int) error { return r.Store.SetGroup(context.WithoutCancel(ctx), res.Attempt.ID, pgid) }
	if reason, detail, started := r.run(ctx, wt, args, env, prompt, group); reason != "" {
		// Only a session that started can have left anything: otherwise what is there is not an attempt's.
		if step == store.StepFix && started {
			if err := r.keepLeftovers(ctx, res, reason, wt, deny); err != nil {
				detail += "; its changes could not be kept as a commit: " + err.Error()
			}
		}
		return finish(reason, r.hide(detail))
	}
	if step == store.StepReview {
		// The verdict is about the reviewed commit: it stands only while the task's branch still points there.
		if now, err := git(ctx, r.Worktrees.Clone, "rev-parse", "refs/heads/"+branchOf(res.Task.ID)); err != nil || now != reviewed {
			return finish(store.EndBlocked, "the task's branch moved since the reviewed fix, so the verdict would not cover it; aimux tasks retry "+res.Task.ID+" reviews it again")
		}
		review, crashed, err := r.finishReview(ctx, res.Attempt, reviewed, wt)
		switch {
		case err != nil:
			return fail(err)
		case crashed != "":
			return finish(store.EndCrashed, crashed)
		}
		res.Review, res.Reason = review, store.EndReviewed
		return res, nil
	}
	if off, err := offBranch(ctx, wt, branchOf(res.Task.ID)); err != nil || off != "" {
		if err != nil {
			return fail(err)
		}
		return finish(store.EndBlocked, off)
	}
	// The session may have made new credential files: look again before committing, keeping what was ignored
	// when it started out too.
	now, err := r.denied(wt)
	if err != nil {
		return fail(err)
	}
	deny = append(now, ignored...)
	if res.Commit, err = commit(ctx, wt, res.Task.Prompt+"\n\naimux task "+res.Task.ID, deny); err != nil {
		return fail(err)
	}
	if res.Commit == "" {
		return finish(store.EndBlocked, "the session changed nothing")
	}
	// A retry can undo what an earlier attempt left: two commits, no change to the branch's base.
	base, err := git(ctx, wt, "merge-base", "HEAD", "origin/main")
	if err != nil {
		return fail(err)
	}
	if net, err := git(ctx, wt, "diff", "--name-only", base, "HEAD"); err != nil || net == "" {
		if err != nil {
			return fail(err)
		}
		return finish(store.EndBlocked, "the branch makes no change to main")
	}
	head, err := git(ctx, wt, "rev-parse", "HEAD")
	if err != nil {
		return fail(err)
	}
	ended := r.Store.EndFix(context.WithoutCancel(ctx), res.Attempt.ID, res.Attempt.Generation, head)
	res.Reason = store.EndBranchReady
	return res, ended
}

// reviewFile is where a reviewer writes its verdict, in the worktree; the runner reads it and removes it.
const reviewFile = ".aimux-review.json"

// verdictLimit is the most of a verdict file the runner reads.
const verdictLimit = 1 << 20

// finishReview reads the reviewer's verdict from its checkout and records the review. A missing, oversized or
// malformed verdict, or one that is not a plain file, is returned as why the attempt crashed (the review waits to
// be tried again); err is a failure of the runner's own.
func (r *Runner) finishReview(ctx context.Context, a store.Attempt, head, wt string) (*store.Review, string, error) {
	path := filepath.Join(wt, reviewFile)
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, "the reviewer wrote no verdict to " + reviewFile, nil
	case !info.Mode().IsRegular() || info.Size() > verdictLimit:
		return nil, "the reviewer's " + reviewFile + " is not a plain file of at most 1 MB", nil
	}
	f, err := os.Open(path) // #nosec G304 -- the verdict file in the review's own checkout, checked above
	if err != nil {
		return nil, "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, verdictLimit))
	_ = f.Close()
	if err != nil {
		return nil, "", err
	}
	var verdict struct {
		Findings *[]store.Finding `json:"findings"`
	}
	if err := json.Unmarshal(raw, &verdict); err != nil || verdict.Findings == nil {
		return nil, "the reviewer's verdict is not the JSON asked for: it needs a findings list (empty to approve)", nil
	}
	review, err := r.Store.EndReview(context.WithoutCancel(ctx), a.ID, a.Generation, head, *verdict.Findings)
	if errors.Is(err, store.ErrInvalid) {
		return nil, "the reviewer's verdict: " + err.Error(), nil
	}
	if err != nil {
		return nil, "", err
	}
	return &review, "", nil
}

// setAside keeps a task's branch under another name, task/<id>-legacy-<generation>, and removes its worktree, so
// the next fix starts from main; done is false, with why, when the worktree holds changes of the owner's (it is
// never removed with them) or the name is taken.
func (r *Runner) setAside(ctx context.Context, taskID string, generation int) (done bool, detail string, err error) {
	ctx = context.WithoutCancel(ctx)
	// A worktree the owner switched or detached may hold commits nowhere else: it is never removed.
	switch wt, err := r.Worktrees.Open(ctx, taskID); {
	case errors.Is(err, worktree.ErrNotFound):
	case err != nil:
		return false, "", err // never remove a worktree whose branch could not be read
	default:
		if off, err := offBranch(ctx, wt.Path, branchOf(taskID)); err != nil || off != "" {
			if err != nil {
				return false, "", err
			}
			return false, off + "; the task's fix is made again from main, which would remove that worktree: put it back on its branch, then: aimux tasks retry " + taskID, nil
		}
	}
	switch err := r.Worktrees.Remove(ctx, taskID); {
	case errors.Is(err, worktree.ErrDirty):
		return false, "the task's fix was made before vendors were recorded and is made again from main, but its worktree holds changes; commit or remove them, then: aimux tasks retry " + taskID, nil
	case err != nil && !errors.Is(err, worktree.ErrNotFound):
		return false, "", err
	}
	branch := branchOf(taskID)
	if _, err := git(ctx, r.Worktrees.Clone, "rev-parse", "--verify", "-q", "refs/heads/"+branch); err != nil {
		return true, "", nil // no branch here to keep
	}
	kept := fmt.Sprintf("%s-legacy-%d", branch, generation)
	if _, err := git(ctx, r.Worktrees.Clone, "branch", "-m", branch, kept); err != nil {
		return false, "the task's old branch could not be kept as " + kept + "; move it yourself, then: aimux tasks retry " + taskID, nil
	}
	return true, "", nil
}

// vendorOf is the company behind model, "" when the runner has no Vendor.
func (r *Runner) vendorOf(model string) string {
	if r.Vendor == nil {
		return ""
	}
	return r.Vendor(model)
}

// changesBesides is the first path in the worktree at dir with changes no commit holds (untracked files included),
// other than the deny paths; "" when there is none.
func changesBesides(ctx context.Context, dir string, deny []string) (string, error) {
	out, err := gitRaw(ctx, dir, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	var rel []string
	for _, p := range deny {
		if r, err := filepath.Rel(dir, p); err == nil && r != ".." && !strings.HasPrefix(r, "../") {
			rel = append(rel, filepath.ToSlash(r))
		}
	}
	for _, entry := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if len(entry) < 4 || entry[2] != ' ' { // "XY path"; a rename's second path is its own entry, skipped here
			continue
		}
		name := entry[3:]
		denied := slices.ContainsFunc(rel, func(d string) bool { return name == d || strings.HasPrefix(name, d+"/") })
		if !denied {
			return name, nil
		}
	}
	return "", nil
}

// keepLeftovers commits what a fix session that failed left in its worktree, at once, as its own commit: by the
// next start nothing else could have made it, so changes found then are the owner's. A worktree the session moved
// to another branch is left as it is.
func (r *Runner) keepLeftovers(ctx context.Context, res Result, reason store.EndReason, wt string, deny []string) error {
	ctx = context.WithoutCancel(ctx)
	if off, err := offBranch(ctx, wt, branchOf(res.Task.ID)); err != nil || off != "" {
		return err
	}
	// The credentials now there too, besides what was denied when the session started.
	now, err := r.denied(wt)
	if err != nil {
		return err
	}
	_, err = commit(ctx, wt, fmt.Sprintf("Work left by attempt %d of %s, which ended %s", res.Attempt.Generation, res.Task.ID, reason), append(now, deny...))
	return err
}

// ignoredFiles are the files git ignores in the worktree at dir, as paths in it; an ignored folder is one path.
func ignoredFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := gitRaw(ctx, dir, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.FieldsFunc(out, func(c rune) bool { return c == 0 }) {
		paths = append(paths, filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(p, "/"))))
	}
	return paths, nil
}

// stagedDenied is the first deny path already staged in the worktree at dir, "" when there is none.
func stagedDenied(ctx context.Context, dir string, deny []string) (string, error) {
	out, err := gitRaw(ctx, dir, "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return "", err
	}
	var rel []string
	for _, p := range deny {
		if r, err := filepath.Rel(dir, p); err == nil && r != ".." && !strings.HasPrefix(r, "../") {
			rel = append(rel, filepath.ToSlash(r))
		}
	}
	for _, name := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if name != "" && slices.ContainsFunc(rel, func(d string) bool { return name == d || strings.HasPrefix(name, d+"/") }) {
			return name, nil
		}
	}
	return "", nil
}

// openFindings are the P0 and P1 findings of the task's latest review: what the next fix must answer.
func (r *Runner) openFindings(ctx context.Context, taskID string) ([]store.Finding, error) {
	reviews, err := r.Store.Reviews(ctx, taskID)
	if err != nil || len(reviews) == 0 {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(reviews[len(reviews)-1].Findings), func(f store.Finding) bool {
		return f.Severity != "P0" && f.Severity != "P1"
	}), nil
}

// worktree returns the task's worktree, reusing the one an earlier attempt left.
func (r *Runner) worktree(ctx context.Context, taskID string) (worktree.Worktree, error) {
	wt, err := r.Worktrees.Open(ctx, taskID)
	if errors.Is(err, worktree.ErrNotFound) {
		return r.Worktrees.Create(ctx, taskID, branchOf(taskID))
	}
	return wt, err
}

// branchOf is the branch a task's work is on.
func branchOf(taskID string) string { return "task/" + taskID }

// offBranch says why the worktree at dir is not on want (someone switched it, or detached it), or "" when it is.
func offBranch(ctx context.Context, dir, want string) (string, error) {
	got, err := git(ctx, dir, "branch", "--show-current")
	if err != nil || got == want {
		return "", err
	}
	if got == "" {
		got = "a detached HEAD"
	}
	return fmt.Sprintf("the worktree is on %s, not %s", got, want), nil
}

// run starts the session in dir with prompt on its standard input and waits for it. It returns an empty reason
// when the session exited cleanly, EndDeadline when it ran past Timeout and EndCrashed otherwise, with why, and
// whether the session started at all. started is told the session's process group once it runs; when it fails the
// session is stopped there.
func (r *Runner) run(ctx context.Context, dir string, args, env []string, prompt string, started func(group int) error) (store.EndReason, string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.Binary, args...) // #nosec G204 -- the configured harness with arguments aimux built
	cmd.Dir = dir
	cmd.Env = env
	// The prompt is held back until the session's group is on the claim: before that, the session has no work.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return store.EndCrashed, "the session did not start: " + err.Error(), false
	}
	cmd.Stdout = io.Discard
	errOut := &tail{max: 2048}
	cmd.Stderr = errOut
	// The session and everything it starts share a process group. Stopping it kills the group: nothing of a
	// session past its deadline is kept, and a process that ignored a gentler signal would hold the runner.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// A child left running with the output pipes open would otherwise keep Wait from returning.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return store.EndCrashed, "the session did not start: " + err.Error(), false
	}
	if err := started(cmd.Process.Pid); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = stdin.Close()
		_ = cmd.Wait()
		return store.EndCrashed, "the session's process group could not be recorded, so it was stopped: " + err.Error(), true
	}
	go func() { // a session that stops reading must not hold the runner here
		_, _ = io.WriteString(stdin, prompt)
		_ = stdin.Close()
	}()
	err = cmd.Wait()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // whatever the session left running
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay): // a child kept the output open; the session itself is done
		return "", "", true
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		return store.EndDeadline, fmt.Sprintf("stopped after %s", r.Timeout), true
	default:
		return store.EndCrashed, strings.TrimSpace(err.Error() + ": " + errOut.String()), true
	}
}

// sessionEnv keeps from env only baseEnv and the names in keep: an allowlist, so a credential under a name
// nobody listed never reaches the session.
func sessionEnv(env, keep []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return !allowed(name, baseEnv) && !allowed(name, keep)
	})
	return worktree.CleanGitEnv(env) // whatever keep allows, never git redirects or configuration
}

// hide replaces every Hidden value in s with [hidden] and every value of Env with its variable's name, each as
// written, escaped and unescaped: Env may hold credentials, such as the model proxy's address with its key, and
// what a session prints on failure is shown to the owner and kept.
func (r *Runner) hide(s string) string {
	replace := func(value, with string) {
		if value == "" {
			return
		}
		s = strings.ReplaceAll(s, value, with)
		s = strings.ReplaceAll(s, url.PathEscape(value), with)
		if unescaped, err := url.PathUnescape(value); err == nil {
			s = strings.ReplaceAll(s, unescaped, with)
		}
	}
	// Hidden values first, so a key is hidden even where the address around it is not printed whole.
	for _, v := range r.Hidden {
		replace(v, "[hidden]")
	}
	for _, kv := range r.Env {
		name, value, _ := strings.Cut(kv, "=")
		replace(value, "["+name+"]")
	}
	return s
}

// withEnv is env with every NAME=value of set in place of the variable of that name, and without every
// variable set names with no =.
func withEnv(env, set []string) []string {
	for _, kv := range set {
		name, _, assign := strings.Cut(kv, "=")
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, name+"=") })
		if assign {
			env = append(env, kv)
		}
	}
	return env
}

// denied is every path the session may not read and the runner never commits: the caller's DenyFiles (a
// relative one is relative to the worktree) and the credential files and folders in the worktree at dir.
func (r *Runner) denied(dir string) ([]string, error) {
	found, err := credentialFiles(dir)
	if err != nil {
		return nil, err
	}
	var deny []string
	for _, p := range r.Guard.DenyFiles {
		if !filepath.IsAbs(p) && !homePath(p) { // ~ and ~/... are the home folder, which the guard keeps as written
			p = filepath.Join(dir, p)
		}
		deny = append(deny, p)
	}
	return append(deny, found...), nil
}

// descriptionLimit is how much of a task's description its prompt carries, in characters.
const descriptionLimit = 20000

// brief is the task as a session reads it: title, issue, kind, outcome and description.
func brief(t task.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task: %s\n", t.Prompt)
	if t.Issue > 0 {
		fmt.Fprintf(&b, "Issue: %s#%d\n", t.Repo, t.Issue)
	}
	fmt.Fprintf(&b, "Kind: %s, priority %s\n", t.Kind, t.Priority)
	if t.Outcome != "" {
		fmt.Fprintf(&b, "Done when: %s\n", t.Outcome)
	}
	if t.Description != "" {
		desc := []rune(t.Description)
		fmt.Fprintf(&b, "Description:\n%s\n", string(desc[:min(len(desc), descriptionLimit)]))
		if len(desc) > descriptionLimit {
			fmt.Fprintf(&b, "[cut at %d characters]\n", descriptionLimit)
		}
	}
	return b.String()
}

// Prompt is a fix session's first and only message: the task, the review findings the fix must answer (open),
// and what to do.
func Prompt(open []store.Finding, t task.Task, ownerNotes ...string) string {
	var b strings.Builder
	b.WriteString(brief(t))
	if len(open) > 0 {
		b.WriteString("\nA review of the earlier fix found these, which this fix must answer:\n")
		for _, f := range open {
			fmt.Fprintf(&b, "- [%s] %s:%d: %s\n", f.Severity, f.File, f.Line, f.Summary)
		}
	}
	if len(ownerNotes) > 0 {
		b.WriteString("\nThe owner asked for this too:\n")
		for _, n := range ownerNotes {
			b.WriteString("- " + n + "\n")
		}
	}
	b.WriteString("\nMake the change in this folder and add or update tests that show it works. " +
		"Do not commit, push or open a pull request: aimux records your changes when you stop.")
	return b.String()
}

// ReviewPrompt is a review session's first and only message: the task, the owner's words the change was to answer
// (ownerNotes, from aimux tasks revise), how to read the change, and where the verdict goes.
func ReviewPrompt(t task.Task, base string, ownerNotes ...string) string {
	var asked strings.Builder
	if len(ownerNotes) > 0 {
		asked.WriteString("\nThe owner also asked for this; check the change does it:\n")
		for _, n := range ownerNotes {
			asked.WriteString("- " + n + "\n")
		}
	}
	return brief(t) + asked.String() + "\nAnother agent made a change on this branch for the task above. Review it: read it with " +
		"git diff " + base + "..HEAD and the code around it, and check that it does what the task asks, breaks nothing, " +
		"and is tested. Do not change any file but this one: write your findings, and only them, to " + reviewFile +
		` in this folder, as JSON: {"findings": [{"severity": "P1", "file": "path/to/file.go", "line": 12, "summary": "what is wrong and why"}]}. ` +
		"Severity: P0 breaks something or loses data; P1 behavior the task asks for is wrong or missing, or a change is untested; " +
		"P2 should be better; P3 a nit. No findings means you approve."
}

// homePath reports whether p names the home folder: ~ or ~/... (not ~name, which is an ordinary file name).
func homePath(p string) bool { return p == "~" || strings.HasPrefix(p, "~/") }

// commit records every change in dir but the deny paths as one commit with message, by the repository's own git
// identity, and returns it, or "" when nothing changed. Denied paths are left out when staging, so their contents
// never reach git's object store, and the staged list is checked again before committing.
func commit(ctx context.Context, dir, message string, deny []string) (string, error) {
	// The pathspecs go on stdin, NUL-separated, so no number of denied paths can outgrow the command line.
	specs := []string{"."}
	var rel []string
	home, _ := os.UserHomeDir()
	for _, p := range deny {
		if homePath(p) {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
		r, err := filepath.Rel(dir, p)
		if err != nil || r == ".." || strings.HasPrefix(r, "../") {
			continue // outside the worktree: nothing there is staged
		}
		rel = append(rel, filepath.ToSlash(r))
	}
	// A path git still ignores is never staged by add -A, and git refuses a pathspec that names one, even to
	// exclude it: only the denied paths it does not ignore (a session may have taken their rule away) are excluded.
	ignored, err := stillIgnored(ctx, dir, rel)
	if err != nil {
		return "", err
	}
	for _, r := range rel {
		if !ignored[r] {
			specs = append(specs, ":(exclude,literal)"+r)
		}
	}
	if _, err := gitIn(ctx, dir, strings.Join(specs, "\x00"), "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
		return "", err
	}
	// -z: git's raw path bytes, never a quoted form that would not match a denied path.
	staged, err := gitRaw(ctx, dir, "diff", "--cached", "--name-only", "-z")
	if err != nil || staged == "" {
		return "", err
	}
	for _, name := range strings.Split(strings.TrimSuffix(staged, "\x00"), "\x00") {
		for _, d := range rel {
			if name == d || strings.HasPrefix(name, d+"/") {
				return "", fmt.Errorf("%w: %s; unstage it to let the task go on", errStagedDenied, name)
			}
		}
	}
	if _, err := git(ctx, dir, "commit", "-q", "-m", message); err != nil {
		return "", err
	}
	return git(ctx, dir, "rev-parse", "HEAD")
}

// git runs git in dir with no hooks at all (the session could have changed them, and they would run with the
// owner's powers) and without inherited variables that point it at another repository.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	return gitIn(ctx, dir, "", args...)
}

// gitRaw is git's standard output exactly as written: not trimmed, not mixed with its error output.
func gitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl+C in the terminal does not cut git short
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), dir, err)
	}
	return string(out), nil
}

// gitIn is git with stdin as its standard input.
func gitIn(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl+C in the terminal does not cut git short
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), dir, err, worktree.RedactAddresses(strings.TrimSpace(string(out))))
	}
	return strings.TrimSpace(string(out)), nil
}

// stillIgnored is which of paths (relative to dir) git ignores there now, each read literally (a name that starts
// like pathspec magic is that file); check-ignore's exit status 1 is none.
func stillIgnored(ctx context.Context, dir string, paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "check-ignore", "-z", "--stdin") // #nosec G204 -- fixed git subcommand
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Each path after ./, so one that starts like pathspec magic (":.claude/x") is read as the file it names.
	var in strings.Builder
	for _, p := range paths {
		in.WriteString("./" + p + "\x00")
	}
	cmd.Stdin = strings.NewReader(in.String())
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	raw, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1: // none of them is ignored
		return out, nil
	case err != nil:
		return nil, fmt.Errorf("git check-ignore in %s: %w", dir, err)
	}
	for _, p := range strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		out[strings.TrimPrefix(p, "./")] = true
	}
	return out, nil
}

// tail keeps the last max bytes written to it.
type tail struct {
	max int
	buf []byte
	cut bool // something was dropped from the start
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	drop := max(0, len(t.buf)-t.max)
	t.cut = t.cut || drop > 0
	t.buf = t.buf[drop:]
	return len(p), nil
}

// String is what was kept, less a first line the cut began inside of: part of a hidden value there could not be
// recognised, and so could not be hidden.
func (t *tail) String() string {
	if !t.cut {
		return string(t.buf)
	}
	_, rest, _ := strings.Cut(string(t.buf), "\n")
	return rest
}
