//go:build claudelive

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/task"
	"github.com/zanetworker/aimux/internal/task/store"
)

// TestRunNext_Live_ClaudeCodeFixesATask runs one task through the real headless Claude Code under the guard and
// checks the commit the runner made, not what the model says. Run it after a Claude Code update:
// go test -tags claudelive ./internal/task/runner -run Live (calls the model; costs a few cents).
func TestRunNext_Live_ClaudeCodeFixesATask(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude is not installed")
	}
	g := newRig(t, "none")
	g.r.Binary = "claude"
	g.r.Timeout = 4 * time.Minute
	t.Setenv("ANTHROPIC_MODEL", "haiku")
	if err := os.WriteFile(filepath.Join(g.clone, "greet.go"), []byte("package app\n\n// Greet greets.\nfunc Greet() string { return \"helo\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, g.clone, "add", ".")
	gitRun(t, g.clone, "commit", "-qm", "greet")
	gitRun(t, g.clone, "push", "-q", "origin", "HEAD:main")
	tk, err := g.store.Add(context.Background(), store.NewTask{Repo: "zanetworker/aimux", Title: "Greet in greet.go misspells hello",
		Kind: task.KindBug, Priority: task.P2, Outcome: "Greet returns \"hello\""})
	if err != nil {
		t.Fatal(err)
	}

	res, err := g.r.RunNext(context.Background())
	if err != nil {
		t.Fatalf("RunNext: %v", err)
	}
	if res.Reason != store.EndBranchReady || res.Commit == "" {
		t.Fatalf("result %s, commit %q, detail %q; want branch_ready with a commit", res.Reason, res.Commit, res.Detail)
	}
	if got := gitRun(t, res.Worktree.Path, "show", res.Commit+":greet.go"); !strings.Contains(got, `return "hello"`) {
		t.Fatalf("committed greet.go does not return hello:\n%s", got)
	}
	if got := g.status(t, tk.ID); got != task.StatusInProgress {
		t.Fatalf("task status = %s, want in_progress", got)
	}
	if got := gitRun(t, g.clone, "ls-remote", "origin", "refs/heads/task/"+tk.ID); got != "" {
		t.Fatalf("the task branch reached the remote: %s", got)
	}
}
