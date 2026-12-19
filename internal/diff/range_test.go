package diff

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...) // #nosec G204 -- fixed test commands
	cmd.Dir = dir
	cmd.Env = gitEnv(os.Environ()) // never the repository a caller's GIT_DIR names
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// StatRange counts what a branch changes against a base: files, lines added and removed, and commits, as
// git diff base...head and git rev-list base..head see them (the merge base, so main moving on adds nothing).
func TestStatRange(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.email", "t@example.com")
	gitIn(t, dir, "config", "user.name", "t")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "one\ntwo\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "base")
	gitIn(t, dir, "checkout", "-q", "-b", "task")
	write("a.go", "one\nTWO\nthree\n")
	write("b.go", "new\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "fix")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "more")
	gitIn(t, dir, "checkout", "-q", "main")
	write("c.go", "main moves on\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "main")

	got, err := StatRange(dir, "main", "task")
	if err != nil {
		t.Fatal(err)
	}
	if want := (RangeStat{Commits: 2, Files: 2, Insertions: 3, Deletions: 1}); got != want {
		t.Errorf("StatRange = %+v, want %+v", got, want)
	}
	if got, err := StatRange(dir, "main", "main"); err != nil || got != (RangeStat{}) {
		t.Errorf("no change: %+v, %v", got, err)
	}
	if _, err := StatRange(dir, "main", "no-such-branch"); err == nil {
		t.Error("a branch that is not there gave no error")
	}
}

// A caller's GIT_DIR or GIT_INDEX_FILE (a git hook running the tests) never redirects StatRange to another
// repository, and git's language does not change what it reads.
func TestStatRange_IgnoresTheCallersGitVariables(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.email", "t@example.com")
	gitIn(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "base")
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "elsewhere.git"))
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	if got, err := StatRange(dir, "main", "main"); err != nil || got != (RangeStat{}) {
		t.Errorf("StatRange = %+v, %v; want the repository at dir read", got, err)
	}
	if env := gitEnv([]string{"GIT_DIR=/x", "GIT_INDEX_FILE=/y", "LC_ALL=de_DE", "HOME=/h"}); len(env) != 2 || env[0] != "HOME=/h" || env[1] != "LC_ALL=C" {
		t.Errorf("gitEnv = %v", env)
	}
}
