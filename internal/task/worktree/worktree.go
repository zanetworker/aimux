// Package worktree makes and removes the git worktrees aimux's tasks run in: one per task, under one root
// folder, on a branch cut from the freshly fetched main. It only ever touches worktrees under its root, never
// the owner's own, and never removes one with uncommitted changes. A worktree is aimux's only when Create made
// it: Create leaves a marker in the worktree's git admin folder (never in its files), and Remove and Orphans
// act on nothing without one.
//
// This is a core package: it must not import bubbletea, lipgloss or any frontend package.
package worktree

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
)

var (
	// ErrInvalid is a task id or branch name that could escape the root or confuse git.
	ErrInvalid = errors.New("invalid worktree name")
	// ErrExists is a second worktree for a task that has one.
	ErrExists = errors.New("task already has a worktree")
	// ErrNotFound is a task with no worktree under the root.
	ErrNotFound = errors.New("no worktree for this task")
	// ErrDirty is a worktree with uncommitted or untracked changes; it is never removed.
	ErrDirty = errors.New("worktree has uncommitted changes")
)

// Manager makes task worktrees from one clone of a repository.
type Manager struct {
	Root  string // folder that holds the task worktrees, one per task id
	Clone string // the repository clone they are made from
}

// Worktree is a task's worktree.
type Worktree struct {
	Path   string
	Branch string
}

var (
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
)

func (m *Manager) check() error {
	if !filepath.IsAbs(m.Root) || !filepath.IsAbs(m.Clone) {
		return fmt.Errorf("%w: root %q and clone %q must be absolute paths", ErrInvalid, m.Root, m.Clone)
	}
	// git lists worktrees one per line, so a path holding a control character would be misread.
	if strings.ContainsFunc(m.Root+m.Clone, unicode.IsControl) {
		return fmt.Errorf("%w: root %q or clone %q holds a control character", ErrInvalid, m.Root, m.Clone)
	}
	return nil
}

func (m *Manager) path(taskID string) (string, error) {
	if err := m.check(); err != nil {
		return "", err
	}
	if !idPattern.MatchString(taskID) {
		return "", fmt.Errorf("%w: task id %q", ErrInvalid, taskID)
	}
	return filepath.Join(m.Root, taskID), nil
}

func validBranch(b string) bool {
	return branchPattern.MatchString(b) && !strings.Contains(b, "..") && !strings.HasSuffix(b, "/") && !strings.HasSuffix(b, ".lock")
}

// Create fetches origin and adds a worktree for taskID on a new branch cut from origin/main.
func (m *Manager) Create(ctx context.Context, taskID, branch string) (Worktree, error) {
	p, err := m.path(taskID)
	if err != nil {
		return Worktree{}, err
	}
	if !validBranch(branch) {
		return Worktree{}, fmt.Errorf("%w: branch %q", ErrInvalid, branch)
	}
	if _, err := os.Stat(p); err == nil {
		return Worktree{}, fmt.Errorf("%w: %s", ErrExists, p)
	}
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return Worktree{}, fmt.Errorf("worktree root %s: %w", m.Root, err)
	}
	if _, err := m.git(ctx, m.Clone, "fetch", "-q", "origin", "+refs/heads/main:refs/remotes/origin/main"); err != nil {
		return Worktree{}, err
	}
	// From the add to the marker nothing is cut short by Ctrl+C: a worktree added but not marked could never be told
	// from the owner's, and its branch would stop the next attempt making it.
	ctx = context.WithoutCancel(ctx)
	if _, err := m.git(ctx, m.Clone, "worktree", "add", "-q", "-b", branch, p, "origin/main"); err != nil {
		return Worktree{}, err
	}
	unmade := func(err error) (Worktree, error) {
		_, _ = m.git(ctx, m.Clone, "worktree", "remove", "--force", p)
		_, _ = m.git(ctx, m.Clone, "branch", "-D", branch)
		return Worktree{}, err
	}
	admin, err := m.git(ctx, p, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return unmade(err)
	}
	if afterAdd != nil {
		afterAdd(admin)
	}
	if err := os.WriteFile(filepath.Join(admin, markerFile), []byte(taskID), 0o600); err != nil {
		return unmade(fmt.Errorf("mark worktree %s as aimux's: %w", p, err))
	}
	return Worktree{Path: p, Branch: branch}, nil
}

// afterAdd, in tests only, runs between the add and the marker, with the worktree's admin folder.
var afterAdd func(admin string)

// CreateAt adds a detached worktree for id at commit, which this clone must already have: a disposable checkout
// of exactly one commit, such as the one a review reads. Discard removes it whatever it holds.
func (m *Manager) CreateAt(ctx context.Context, id, commit string) (Worktree, error) {
	p, err := m.path(id)
	if err != nil {
		return Worktree{}, err
	}
	if _, err := os.Stat(p); err == nil {
		return Worktree{}, fmt.Errorf("%w: %s", ErrExists, p)
	}
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		return Worktree{}, fmt.Errorf("worktree root %s: %w", m.Root, err)
	}
	if _, err := m.git(ctx, m.Clone, "worktree", "add", "-q", "--detach", p, commit+"^{commit}"); err != nil {
		return Worktree{}, err
	}
	// A checkout added but not marked could never be told from another and removed: take it out again.
	unmade := func(err error) (Worktree, error) {
		_, _ = m.git(context.WithoutCancel(ctx), m.Clone, "worktree", "remove", "--force", p)
		return Worktree{}, err
	}
	admin, err := m.git(ctx, p, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return unmade(err)
	}
	if err := os.WriteFile(filepath.Join(admin, markerFile), []byte(id), 0o600); err != nil {
		return unmade(fmt.Errorf("mark worktree %s as aimux's: %w", p, err))
	}
	return Worktree{Path: p}, nil
}

// Discard removes id's worktree whatever it holds: for disposable checkouts CreateAt made, never the owner's (a
// worktree aimux did not make is ErrInvalid, as for Remove).
func (m *Manager) Discard(ctx context.Context, id string) error {
	p, err := m.owned(ctx, id)
	if err != nil {
		return err
	}
	_, err = m.git(ctx, m.Clone, "worktree", "remove", "--force", p)
	return err
}

// Remove removes taskID's worktree through git, so git forgets it too. A worktree with uncommitted or untracked
// changes, ignored files included, is left alone (ErrDirty); a task folder that is a symlink, or not a folder,
// is refused (ErrInvalid); a task with no worktree is ErrNotFound. The branch is kept.
func (m *Manager) Remove(ctx context.Context, taskID string) error {
	p, err := m.owned(ctx, taskID)
	if err != nil {
		return err
	}
	// Ignored files count too: git worktree remove deletes them, and they may be the only copy (.env, a database).
	status, err := m.git(ctx, p, "status", "--porcelain", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return err
	}
	if status != "" {
		return fmt.Errorf("%w: %s", ErrDirty, p)
	}
	// Files marked skip-worktree (tag S) or assume-unchanged (a lowercase tag) hide their edits from git status
	// and from git worktree remove, so a worktree holding any is not taken for clean.
	files, err := m.git(ctx, p, "ls-files", "-v")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(files, "\n") {
		if tag := line[:min(1, len(line))]; tag == "S" || (tag != "" && unicode.IsLower(rune(tag[0]))) {
			return fmt.Errorf("%w: %s has files whose edits git hides (%s)", ErrDirty, p, line)
		}
	}
	_, err = m.git(ctx, m.Clone, "worktree", "remove", p)
	return err
}

// Orphans lists the task ids of worktrees under the root that no live task owns. Worktrees outside the root
// (the owner's own) are never listed.
func (m *Manager) Orphans(ctx context.Context, live map[string]bool) ([]string, error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	out, err := m.git(ctx, m.Clone, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	// git lists worktrees by their resolved path, so the root is resolved too (on macOS /var is /private/var).
	root, err := filepath.EvalSymlinks(m.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var orphans []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		path, ok := strings.CutPrefix(sc.Text(), "worktree ")
		if !ok {
			continue
		}
		if filepath.Dir(path) != root {
			continue
		}
		if id := filepath.Base(path); !live[id] && m.owns(ctx, path, id) {
			orphans = append(orphans, id)
		}
	}
	return orphans, sc.Err()
}

// Open returns taskID's worktree, made by Create: ErrNotFound when it has none, ErrInvalid when the folder is
// not a worktree aimux made for it.
func (m *Manager) Open(ctx context.Context, taskID string) (Worktree, error) {
	p, err := m.owned(ctx, taskID)
	if err != nil {
		return Worktree{}, err
	}
	branch, err := m.git(ctx, p, "branch", "--show-current")
	if err != nil {
		return Worktree{}, err
	}
	return Worktree{Path: p, Branch: branch}, nil
}

// owned returns the path of taskID's worktree when Create made it, refusing anything else under the root.
func (m *Manager) owned(ctx context.Context, taskID string) (string, error) {
	p, err := m.path(taskID)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: %s", ErrNotFound, taskID)
	}
	if err != nil {
		return "", err
	}
	// A symlink in the root could point at a worktree elsewhere, which git would follow (and delete).
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !m.owns(ctx, p, taskID) {
		return "", fmt.Errorf("%w: %s is not a worktree aimux made", ErrInvalid, p)
	}
	return p, nil
}

// CleanGitEnv returns env without the variables that point git at another repository, index or object store, so
// a git command acts on the folder it runs in even when aimux was started from a git hook, and without
// configuration passed in the environment (GIT_CONFIG*), which can carry credentials such as an auth header.
func CleanGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		// GIT_TRACE* and GIT_CURL_VERBOSE print remote addresses, tokens included.
		if strings.HasPrefix(name, "GIT_CONFIG") || strings.HasPrefix(name, "GIT_TRACE") || name == "GIT_CURL_VERBOSE" {
			continue
		}
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_CEILING_DIRECTORIES", "GIT_PREFIX", "GIT_SHALLOW_FILE",
			// Pathspec modes would turn aimux's own pathspec magic (exclusions) into plain file names.
			"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
			// Replace refs would show a review other objects than the commit id names, and accept publishes the id's.
			"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_NO_REPLACE_OBJECTS=1")
}

// userInfo is the user and password part of a URL: what a remote's address may carry as its credential.
var userInfo = regexp.MustCompile(`://[^/@\s'"]+@`)

// query is a URL's query string, which may carry a token (?access_token=...).
var query = regexp.MustCompile(`(://[^\s'"?]*)\?[^\s'"]*`)

// RedactAddresses blanks the user, password and query string of every URL in s, so git's output can be shown and
// kept.
func RedactAddresses(s string) string {
	return query.ReplaceAllString(userInfo.ReplaceAllString(s, "://[redacted]@"), "$1?[redacted]")
}

// markerFile, in a worktree's git admin folder, holds the id of the task Create made the worktree for.
const markerFile = "aimux-task"

// owns reports whether the worktree at path was made by Create for taskID.
func (m *Manager) owns(ctx context.Context, path, taskID string) bool {
	admin, err := m.git(ctx, path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	id, err := os.ReadFile(filepath.Join(admin, markerFile)) // #nosec G304 -- git's own admin folder for path
	return err == nil && string(id) == taskID
}

func (m *Manager) git(ctx context.Context, dir string, args ...string) (string, error) {
	// No hooks: git worktree add runs post-checkout, which would run repository code with the owner's powers.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed git subcommands; names checked above
	cmd.Dir = dir
	cmd.Env = CleanGitEnv(os.Environ())
	if args[0] == "worktree" {
		// Adding or removing a worktree is not cut short by Ctrl+C in the terminal: a half-made one could not be
		// told from another. A fetch stays in the terminal's group, where it can still ask for a passphrase.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), dir, err, RedactAddresses(strings.TrimSpace(string(out))))
	}
	return strings.TrimSpace(string(out)), nil
}
