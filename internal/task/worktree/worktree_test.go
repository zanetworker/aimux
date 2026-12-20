package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo makes a bare "remote" with one commit on main and a clone of it, both real git repositories.
func repo(t *testing.T) (clone string) {
	t.Helper()
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	clone = filepath.Join(base, "clone")
	run(t, base, "git", "init", "-q", "--bare", "-b", "main", remote)
	run(t, base, "git", "clone", "-q", remote, clone)
	if err := os.WriteFile(filepath.Join(clone, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, clone, "git", "add", ".")
	run(t, clone, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")
	run(t, clone, "git", "push", "-q", "origin", "HEAD:main")
	return clone
}

func run(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...) // #nosec G204 -- test helper running git with fixed arguments
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func manager(t *testing.T) (*Manager, string) {
	t.Helper()
	clone := repo(t)
	return &Manager{Root: filepath.Join(t.TempDir(), "worktrees"), Clone: clone}, clone
}

func TestCreate_MakesABranchFromTheFetchedMain(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	wt, err := m.Create(ctx, "t-347", "task/347-esc-filter")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if wt.Path != filepath.Join(m.Root, "t-347") || wt.Branch != "task/347-esc-filter" {
		t.Fatalf("worktree = %+v", wt)
	}
	if got := run(t, wt.Path, "git", "branch", "--show-current"); got != "task/347-esc-filter" {
		t.Fatalf("branch in the worktree = %q", got)
	}
	if got, want := run(t, wt.Path, "git", "rev-parse", "HEAD"), run(t, clone, "git", "rev-parse", "origin/main"); got != want {
		t.Fatalf("worktree HEAD %s, want origin/main %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "app.go")); err != nil {
		t.Fatalf("checkout missing: %v", err)
	}
}

func TestCreate_StartsFromMainAsItIsOnTheRemoteNow(t *testing.T) {
	m, clone := manager(t)
	// Someone else pushes to main after the clone was made; the clone's own HEAD stays behind.
	other := filepath.Join(t.TempDir(), "other")
	remote := run(t, clone, "git", "remote", "get-url", "origin")
	run(t, filepath.Dir(other), "git", "clone", "-q", remote, other)
	if err := os.WriteFile(filepath.Join(other, "later.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, other, "git", "add", ".")
	run(t, other, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "later")
	run(t, other, "git", "push", "-q", "origin", "HEAD:main")
	newest := run(t, other, "git", "rev-parse", "HEAD")

	wt, err := m.Create(context.Background(), "t-9", "task/9")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := run(t, wt.Path, "git", "rev-parse", "HEAD"); got != newest {
		t.Fatalf("worktree starts at %s, want the remote's newest main %s", got, newest)
	}
	if got := run(t, clone, "git", "rev-parse", "HEAD"); got == newest {
		t.Fatal("test setup: the clone's HEAD should still be behind")
	}
}

func TestCreate_RefusesASecondWorktreeForTheSameTask(t *testing.T) {
	m, _ := manager(t)
	ctx := context.Background()
	if _, err := m.Create(ctx, "t-347", "task/347-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, "t-347", "task/347-b"); !errors.Is(err, ErrExists) {
		t.Fatalf("second Create err = %v, want ErrExists", err)
	}
}

func TestCreate_RefusesNamesThatCouldEscapeTheRoot(t *testing.T) {
	m, _ := manager(t)
	ctx := context.Background()
	for _, id := range []string{"", "../x", "a/b", "."} {
		if _, err := m.Create(ctx, id, "task/x"); !errors.Is(err, ErrInvalid) {
			t.Errorf("task id %q: err = %v, want ErrInvalid", id, err)
		}
	}
	for _, br := range []string{"", "-x", "task/ with space", "task/..x"} {
		if _, err := m.Create(ctx, "t-1", br); !errors.Is(err, ErrInvalid) {
			t.Errorf("branch %q: err = %v, want ErrInvalid", br, err)
		}
	}
}

func TestRemove_CleanWorktreeIsGoneAndGitForgetsIt(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	wt, _ := m.Create(ctx, "t-347", "task/347-esc-filter")
	if err := m.Remove(ctx, "t-347"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree folder still there: %v", err)
	}
	if list := run(t, clone, "git", "worktree", "list", "--porcelain"); strings.Contains(list, wt.Path) {
		t.Fatalf("git still lists the worktree:\n%s", list)
	}
}

func TestRemove_RefusesUncommittedChanges(t *testing.T) {
	m, _ := manager(t)
	ctx := context.Background()
	wt, _ := m.Create(ctx, "t-347", "task/347-esc-filter")
	if err := os.WriteFile(filepath.Join(wt.Path, "app.go"), []byte("package app // changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "t-347"); !errors.Is(err, ErrDirty) {
		t.Fatalf("Remove err = %v, want ErrDirty", err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "app.go")); err != nil {
		t.Fatalf("a dirty worktree was touched: %v", err)
	}
	untracked := filepath.Join(wt.Path, "new.txt")
	run(t, wt.Path, "git", "checkout", "--", "app.go")
	if err := os.WriteFile(untracked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "t-347"); !errors.Is(err, ErrDirty) {
		t.Fatalf("untracked file: Remove err = %v, want ErrDirty", err)
	}
}

func TestRemove_IgnoredFilesCountAsChanges(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(clone, ".gitignore"), []byte("*.db\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, clone, "git", "add", ".gitignore")
	run(t, clone, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "ignore db")
	run(t, clone, "git", "push", "-q", "origin", "HEAD:main")
	wt, _ := m.Create(ctx, "t-347", "task/347")
	local := filepath.Join(wt.Path, "local.db")
	if err := os.WriteFile(local, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "t-347"); !errors.Is(err, ErrDirty) {
		t.Fatalf("Remove with an ignored file: err = %v, want ErrDirty (git worktree remove would delete it)", err)
	}
	if _, err := os.Stat(local); err != nil {
		t.Fatalf("the ignored file was lost: %v", err)
	}
}

func TestRemove_RefusesATaskFolderThatPointsOutsideTheRoot(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	theirs := filepath.Join(t.TempDir(), "theirs")
	run(t, clone, "git", "worktree", "add", "-q", "-b", "theirs", theirs, "origin/main")
	if err := os.MkdirAll(m.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(theirs, filepath.Join(m.Root, "t-evil")); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx, "t-evil"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Remove through a symlink: err = %v, want ErrInvalid", err)
	}
	if _, err := os.Stat(filepath.Join(theirs, "app.go")); err != nil {
		t.Fatalf("the worktree outside the root was removed: %v", err)
	}
}

func TestManager_RefusesRelativePaths(t *testing.T) {
	_, clone := manager(t)
	ctx := context.Background()
	for _, m := range []*Manager{{Root: "worktrees", Clone: clone}, {Root: t.TempDir(), Clone: "clone"}} {
		if _, err := m.Create(ctx, "t-1", "task/1"); !errors.Is(err, ErrInvalid) {
			t.Errorf("Create with %+v: err = %v, want ErrInvalid", m, err)
		}
		if err := m.Remove(ctx, "t-1"); !errors.Is(err, ErrInvalid) {
			t.Errorf("Remove with %+v: err = %v, want ErrInvalid", m, err)
		}
		if _, err := m.Orphans(ctx, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("Orphans with %+v: err = %v, want ErrInvalid", m, err)
		}
	}
}

func TestRemove_UnknownTaskIsNotFound(t *testing.T) {
	m, _ := manager(t)
	if err := m.Remove(context.Background(), "t-nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestOrphans_ListsOnlyWorktreesUnderTheRootThatNoLiveTaskOwns(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	if _, err := m.Create(ctx, "t-1", "task/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, "t-2", "task/2"); err != nil {
		t.Fatal(err)
	}
	// The owner's own worktree, outside the root, is never aimux's business.
	run(t, clone, "git", "worktree", "add", "-q", "-b", "mine", filepath.Join(t.TempDir(), "mine"), "origin/main")
	got, err := m.Orphans(ctx, map[string]bool{"t-1": true})
	if err != nil {
		t.Fatalf("Orphans: %v", err)
	}
	if len(got) != 1 || got[0] != "t-2" {
		t.Fatalf("orphans = %v, want [t-2]", got)
	}
}

func TestOwnership_AWorktreeAimuxDidNotMakeIsNeverAnOrphanNorRemoved(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	if _, err := m.Create(ctx, "t-1", "task/1"); err != nil {
		t.Fatal(err)
	}
	// The owner's own worktree, made by hand in the same folder.
	mine := filepath.Join(m.Root, "feature-review")
	run(t, clone, "git", "worktree", "add", "-q", "-b", "feature-review", mine, "origin/main")

	got, err := m.Orphans(ctx, nil)
	if err != nil {
		t.Fatalf("Orphans: %v", err)
	}
	if len(got) != 1 || got[0] != "t-1" {
		t.Fatalf("orphans = %v, want only aimux's [t-1]", got)
	}
	if err := m.Remove(ctx, "feature-review"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Remove of the owner's worktree: err = %v, want ErrInvalid", err)
	}
	if _, err := os.Stat(filepath.Join(mine, "app.go")); err != nil {
		t.Fatalf("the owner's worktree was removed: %v", err)
	}
}

func TestOwnership_AMovedWorktreeIsNotTakenForTheTaskItsFolderNames(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	wt, err := m.Create(ctx, "t-1", "task/1")
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(m.Root, "t-2")
	run(t, clone, "git", "worktree", "move", wt.Path, moved)
	if err := m.Remove(ctx, "t-2"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Remove(t-2) of t-1's moved worktree: err = %v, want ErrInvalid", err)
	}
	if got, _ := m.Orphans(ctx, nil); len(got) != 0 {
		t.Fatalf("orphans = %v, want none: the folder name and the marker disagree", got)
	}
}

func TestCreate_StartsFromTheNewestMainEvenWhenTheCloneDoesNotFetchIt(t *testing.T) {
	m, clone := manager(t)
	run(t, clone, "git", "config", "remote.origin.fetch", "+refs/heads/other:refs/remotes/origin/other")
	other := filepath.Join(t.TempDir(), "other")
	run(t, filepath.Dir(other), "git", "clone", "-q", run(t, clone, "git", "remote", "get-url", "origin"), other)
	if err := os.WriteFile(filepath.Join(other, "later.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, other, "git", "add", ".")
	run(t, other, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "later")
	run(t, other, "git", "push", "-q", "origin", "HEAD:main")
	wt, err := m.Create(context.Background(), "t-9", "task/9")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got, want := run(t, wt.Path, "git", "rev-parse", "HEAD"), run(t, other, "git", "rev-parse", "HEAD"); got != want {
		t.Fatalf("worktree starts at %s, want the newest main %s", got, want)
	}
}

func TestRemove_EditsHiddenByIndexFlagsCountAsChanges(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		m, _ := manager(t)
		ctx := context.Background()
		wt, _ := m.Create(ctx, "t-1", "task/1")
		run(t, wt.Path, "git", "update-index", flag, "app.go")
		if err := os.WriteFile(filepath.Join(wt.Path, "app.go"), []byte("package app // hidden edit\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Remove(ctx, "t-1"); !errors.Is(err, ErrDirty) {
			t.Fatalf("%s: Remove err = %v, want ErrDirty (git status does not show the edit)", flag, err)
		}
	}
}

func TestManager_RefusesControlCharactersInPaths(t *testing.T) {
	_, clone := manager(t)
	m := &Manager{Root: filepath.Join(t.TempDir(), "work\ntrees"), Clone: clone}
	if _, err := m.Create(context.Background(), "t-1", "task/1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Create with a newline in the root: err = %v, want ErrInvalid", err)
	}
}

func TestOpen_ReturnsAimuxsWorktreeForATask(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	made, _ := m.Create(ctx, "t-1", "task/t-1")
	got, err := m.Open(ctx, "t-1")
	if err != nil || got != made {
		t.Fatalf("Open = %+v, %v; want %+v", got, err, made)
	}
	if _, err := m.Open(ctx, "t-2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open of a task with none: err = %v, want ErrNotFound", err)
	}
	run(t, clone, "git", "worktree", "add", "-q", "-b", "mine", filepath.Join(m.Root, "mine"), "origin/main")
	if _, err := m.Open(ctx, "mine"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open of the owner's worktree: err = %v, want ErrInvalid", err)
	}
}

func TestCreate_RepositoryHooksDoNotRun(t *testing.T) {
	m, clone := manager(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(clone, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil { // #nosec G306 -- a test hook
		t.Fatal(err)
	}
	if _, err := m.Create(context.Background(), "t-1", "task/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("post-checkout ran when aimux made the worktree")
	}
}

func TestCleanGitEnv_DropsRepositoryAndConfigurationOverrides(t *testing.T) {
	in := []string{"HOME=/h", "GIT_DIR=/x", "GIT_INDEX_FILE=/i", "GIT_CONFIG_PARAMETERS='http.extraHeader=Authorization: x'",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Bearer t", "GIT_CONFIG_GLOBAL=/g",
		"GIT_LITERAL_PATHSPECS=1", "GIT_GLOB_PATHSPECS=1", "GIT_ICASE_PATHSPECS=1", "GIT_SHALLOW_FILE=/s", "GIT_AUTHOR_NAME=Owner", "PATH=/bin"}
	got := CleanGitEnv(in)
	want := []string{"HOME=/h", "GIT_AUTHOR_NAME=Owner", "PATH=/bin", "GIT_NO_REPLACE_OBJECTS=1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("CleanGitEnv = %v, want %v", got, want)
	}
}

// Replace refs are off for every task git command, the owner's GIT_NO_REPLACE_OBJECTS=0 included: a review reads,
// and accept publishes, the objects the commit id names.
func TestCleanGitEnv_TurnsReplaceRefsOff(t *testing.T) {
	got := CleanGitEnv([]string{"GIT_NO_REPLACE_OBJECTS=0", "GIT_REPLACE_REF_BASE=refs/other/"})
	if strings.Join(got, "|") != "GIT_NO_REPLACE_OBJECTS=1" {
		t.Fatalf("CleanGitEnv = %v", got)
	}
}

func TestCleanGitEnv_DropsTracingThatPrintsAddresses(t *testing.T) {
	got := CleanGitEnv([]string{"GIT_TRACE=1", "GIT_TRACE_CURL=1", "GIT_TRACE_PACKET=/tmp/x", "GIT_CURL_VERBOSE=1", "PATH=/bin"})
	if strings.Join(got, "|") != "PATH=/bin|GIT_NO_REPLACE_OBJECTS=1" { // the switch every task git command carries
		t.Fatalf("CleanGitEnv = %v; tracing prints remote addresses, tokens included", got)
	}
}

func TestRedactAddresses_BlanksTheUserAndTokenOfAnyURL(t *testing.T) {
	in := "fatal: unable to access 'https://user:tok-123@github.com/a/b.git/': 403; also http://x:y@h/p and https://github.com/plain and https://h/r.git?access_token=q-456 done"
	got := RedactAddresses(in)
	if strings.Contains(got, "tok-123") || strings.Contains(got, "x:y@") || strings.Contains(got, "q-456") || !strings.Contains(got, "https://h/r.git?[redacted] done") || !strings.Contains(got, "https://[redacted]@github.com/a/b.git") ||
		!strings.Contains(got, "https://github.com/plain") {
		t.Fatalf("RedactAddresses = %q", got)
	}
}

func TestCreateAt_ADetachedCheckoutOfOneCommitThatDiscardRemovesWhateverItHolds(t *testing.T) {
	m, clone := manager(t)
	ctx := context.Background()
	head := run(t, clone, "git", "rev-parse", "origin/main")
	wt, err := m.CreateAt(ctx, "t-1-review", head)
	if err != nil {
		t.Fatalf("CreateAt: %v", err)
	}
	if got := run(t, wt.Path, "git", "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD = %s, want %s", got, head)
	}
	if got := run(t, wt.Path, "git", "branch", "--show-current"); got != "" {
		t.Fatalf("a review checkout is detached, not on %q", got)
	}
	// Whatever a reviewer leaves in it goes with it.
	if err := os.WriteFile(filepath.Join(wt.Path, "app.go"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Discard(ctx, "t-1-review"); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatalf("the checkout is still there: %v", err)
	}
	if _, err := m.CreateAt(ctx, "t-2-review", "0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("CreateAt of a commit this clone does not have succeeded")
	}
}

func TestDiscard_NeverTouchesAWorktreeAimuxDidNotMake(t *testing.T) {
	m, clone := manager(t)
	mine := filepath.Join(m.Root, "mine")
	run(t, clone, "git", "worktree", "add", "-q", "-b", "mine", mine, "origin/main")
	if err := m.Discard(context.Background(), "mine"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if _, err := os.Stat(filepath.Join(mine, "app.go")); err != nil {
		t.Fatalf("the owner's worktree was touched: %v", err)
	}
	if err := m.Discard(context.Background(), "t-none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// Once git has added the worktree, Ctrl+C does not cut its making short: it is marked as aimux's, so the next
// attempt opens it rather than refusing a checkout it cannot tell from the owner's.
func TestCreate_FinishesOnceAddedThoughCancelled(t *testing.T) {
	m, _ := manager(t)
	ctx, cancel := context.WithCancel(context.Background())
	afterAdd = func(string) { cancel() }
	t.Cleanup(func() { afterAdd = nil })
	wt, err := m.Create(ctx, "t-348", "task/348")
	if err != nil {
		t.Fatalf("Create, cancelled after the add: %v", err)
	}
	if _, err := m.Open(context.Background(), "t-348"); err != nil || wt.Path == "" {
		t.Errorf("the worktree is not aimux's: %v", err)
	}
}

// A worktree that could not be marked is taken out again, branch and all: left, it could never be told from the
// owner's, and the branch would stop the next attempt making it.
func TestCreate_AWorktreeItCannotMarkIsTakenOut(t *testing.T) {
	m, clone := manager(t)
	afterAdd = func(admin string) { _ = os.Mkdir(filepath.Join(admin, markerFile), 0o700) } // a folder where the marker goes
	t.Cleanup(func() { afterAdd = nil })
	if _, err := m.Create(context.Background(), "t-349", "task/349"); err == nil {
		t.Fatal("Create succeeded without its marker")
	}
	if _, err := os.Stat(filepath.Join(m.Root, "t-349")); !os.IsNotExist(err) {
		t.Errorf("the unmarked worktree is still there: %v", err)
	}
	if got := run(t, clone, "git", "branch", "--list", "task/349"); got != "" {
		t.Errorf("its branch is still there: %q", got)
	}
}
