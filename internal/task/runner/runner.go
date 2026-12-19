// Package runner runs aimux's tasks: it takes the most urgent waiting fix of its repository, claims it, gives it
// a worktree, starts a guarded headless session with the task as its prompt, and records how the attempt ended.
// The runner does the bookkeeping, never the model: it commits the session's changes itself, and the agent is
// told nothing about claims, attempts or branches.
//
// This is a core package: it must not import bubbletea, lipgloss or any frontend package.
package runner

import (
	"context"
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
		"application_default_credentials.json", "access_tokens.db", "credentials.db", "adc.json": // gcloud's, wherever its folder is
		return true
	}
	return strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") ||
		strings.HasPrefix(name, "id_rsa") || strings.HasPrefix(name, "id_ed25519") || strings.HasPrefix(name, "id_ecdsa")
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
	// Model is the model sessions use, such as an entry of the implement role; empty is the harness's default.
	Model string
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
	Commit   string // the commit the runner made of the session's own changes; empty when there were none
	Detail   string // why the attempt ended as it did when that is not plain
}

// RunNext runs the most urgent waiting fix of Repo once. It returns ErrNoTask when nothing waits and ErrHarness,
// before claiming anything, for a harness that cannot be guarded. An attempt that ran returns its Result with a
// nil error, however it ended.
func (r *Runner) RunNext(ctx context.Context) (Result, error) {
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
	var res Result
	var err error
	res.Task, res.Attempt, err = r.Store.ClaimNext(ctx, store.Next{Repo: r.Repo, Kinds: fixKinds, Session: session})
	if errors.Is(err, store.ErrNotFound) {
		return Result{}, ErrNoTask
	}
	if err != nil {
		return Result{}, err
	}
	// The attempt is recorded as ended even when the caller's context is done.
	end := func(reason store.EndReason, detail string) error {
		res.Reason, res.Detail = reason, detail
		return r.Store.EndAttempt(context.WithoutCancel(ctx), res.Attempt.ID, res.Attempt.Generation, reason)
	}
	fail := func(err error) (Result, error) {
		if errors.Is(err, errStagedDenied) {
			return res, end(store.EndBlocked, err.Error()) // the owner has to clear it
		}
		return res, errors.Join(err, end(store.EndCrashed, err.Error()))
	}

	if res.Worktree, err = r.worktree(ctx, res.Task.ID); err != nil {
		return fail(err)
	}
	wt := res.Worktree.Path
	if off, err := offBranch(ctx, wt, branchOf(res.Task.ID)); err != nil || off != "" {
		if err != nil {
			return fail(err)
		}
		return res, end(store.EndBlocked, off)
	}
	deny, err := r.denied(wt)
	if err != nil {
		return fail(err)
	}
	// What an earlier attempt left is kept as its own commit, so this session is measured from here.
	if _, err := commit(ctx, wt, "Work left by an earlier attempt of "+res.Task.ID, deny); err != nil {
		return fail(err)
	}
	env := withEnv(sessionEnv(os.Environ(), append(slices.Clone(r.PassEnv), headless.HeadlessEnv()...)), r.Env)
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
	args := append(append(guard, starter.SessionArgs(session)...), headless.HeadlessArgs(r.Model)...)

	if reason, detail := r.run(ctx, wt, args, env, Prompt(res.Task)); reason != "" {
		return res, end(reason, r.hide(detail))
	}
	if off, err := offBranch(ctx, wt, branchOf(res.Task.ID)); err != nil || off != "" {
		if err != nil {
			return fail(err)
		}
		return res, end(store.EndBlocked, off)
	}
	// The session may have made new credential files: look again before committing.
	if deny, err = r.denied(wt); err != nil {
		return fail(err)
	}
	if res.Commit, err = commit(ctx, wt, res.Task.Prompt+"\n\naimux task "+res.Task.ID, deny); err != nil {
		return fail(err)
	}
	if res.Commit == "" {
		return res, end(store.EndBlocked, "the session changed nothing")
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
		return res, end(store.EndBlocked, "the branch makes no change to main")
	}
	return res, end(store.EndBranchReady, "")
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
// when the session exited cleanly, EndDeadline when it ran past Timeout and EndCrashed otherwise, with why.
func (r *Runner) run(ctx context.Context, dir string, args, env []string, prompt string) (store.EndReason, string) {
	runCtx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.Binary, args...) // #nosec G204 -- the configured harness with arguments aimux built
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stdout = io.Discard
	errOut := &tail{max: 2048}
	cmd.Stderr = errOut
	// The session and everything it starts share a process group. Stopping it kills the group: nothing of a
	// session past its deadline is kept, and a process that ignored a gentler signal would hold the runner.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// A child left running with the output pipes open would otherwise keep Wait from returning.
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // whatever the session left running
	}
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay): // a child kept the output open; the session itself is done
		return "", ""
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		return store.EndDeadline, fmt.Sprintf("stopped after %s", r.Timeout)
	default:
		return store.EndCrashed, strings.TrimSpace(err.Error() + ": " + errOut.String())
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

// Prompt is the task as its session's first and only message.
func Prompt(t task.Task) string {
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
	b.WriteString("\nMake the change in this folder and add or update tests that show it works. " +
		"Do not commit, push or open a pull request: aimux records your changes when you stop.")
	return b.String()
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
		specs = append(specs, ":(exclude,literal)"+filepath.ToSlash(r))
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
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = worktree.CleanGitEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), dir, err, worktree.RedactAddresses(strings.TrimSpace(string(out))))
	}
	return strings.TrimSpace(string(out)), nil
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
