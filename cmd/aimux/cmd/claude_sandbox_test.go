package cmd

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/harnessconfig"
)

// --profile is aimux's, in either spelling; every other argument stays the harness's.
func TestTakeProfileArg(t *testing.T) {
	for _, tc := range []struct {
		args []string
		name string
		rest string
		err  bool
	}{
		{[]string{"--profile", "research"}, "research", "", false},
		{[]string{"--profile=research", "-c"}, "research", "-c", false},
		{[]string{"-c", "--settings", "x.json"}, "", "-c --settings x.json", false},
		{[]string{"--profile"}, "", "", true},
		{[]string{"--profile="}, "", "", true},
		{[]string{"--profile", "a", "--profile", "b"}, "", "", true},
		// After --, every argument is the harness's own, --profile included.
		{[]string{"mcp", "add", "x", "--", "server", "--profile", "prod"}, "", "mcp add x -- server --profile prod", false},
		{[]string{"--profile", "research", "--", "--profile", "x"}, "research", "-- --profile x", false},
	} {
		name, rest, err := takeProfileArg(tc.args)
		if (err != nil) != tc.err || name != tc.name || strings.Join(rest, " ") != tc.rest {
			t.Errorf("%q: %q %q %v", tc.args, name, rest, err)
		}
	}
}

// aimux claude --profile <a sandbox profile> refuses, before anything is made, what it cannot start: the entrance
// off, a profile that runs on the host (aimux spawn starts those today), arguments for Claude Code beside it.
func TestClaudeProfile_Refusals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AIMUX_PROFILE_DIR", t.TempDir())
	ranHarness := false
	oldLook, oldExec := execLookPath, execReplace
	execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
	execReplace = func(string, []string, []string) error { ranHarness = true; return nil }
	defer func() { execLookPath, execReplace = oldLook, oldExec }()
	claude, _ := harnessconfig.HostFor("claude-code")
	for args, says := range map[string]string{
		"--profile research":         "sandbox_entrance",
		"--profile coding":           "aimux spawn --profile coding",
		"--profile research -c":      "takes only permission flags",
		"--profile nope":             "nope",
		"--profile work-readonly -p": "takes only permission flags",
		// What the claude and clauded shell functions add gets past the argument check, to the entrance.
		"--permission-mode default --profile research":         "sandbox_entrance",
		"--dangerously-skip-permissions --profile research":    "sandbox_entrance",
		"--profile research --permission-mode -c":              "needs a mode",
		"--profile research --dangerously-skip-permissions=no": "takes no value",
		// A refused argument is named, never its value (inline settings may hold secrets).
		`--profile research --settings={"env":{"K":"s3cret"}}`: "--settings",
		"--profile research -- -s3cret":                        "other argument",
		"--profile research -rs3cret":                          "other argument",
		// A mode is read where the caller wrote it, before --profile is taken out.
		"--permission-mode --profile research bypassPermissions": "needs a mode",
	} {
		var errOut bytes.Buffer
		c := newHarnessCmd(claude, "")
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&errOut)
		c.SetArgs(strings.Fields(args))
		err := c.Execute()
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want an error mentioning %q", args, err, says)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: the error repeats a value: %v", args, err)
		}
	}
	if ranHarness {
		t.Error("Claude Code was started")
	}
}

// watchParent says when the process that started this one is gone (this one is re-parented), so a session whose
// TUI died ends its pass and deletes its sandbox even while it is starting and reads no terminal.
func TestWatchParent(t *testing.T) {
	var mu sync.Mutex
	ppid := 100
	get := func() int { mu.Lock(); defer mu.Unlock(); return ppid }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone := watchParent(ctx, get, 5*time.Millisecond)
	select {
	case <-gone:
		t.Fatal("gone while the parent is there")
	case <-time.After(30 * time.Millisecond):
	}
	mu.Lock()
	ppid = 1
	mu.Unlock()
	select {
	case <-gone:
	case <-time.After(time.Second):
		t.Fatal("not told the parent is gone")
	}
	// A cancelled watch never reports the parent gone.
	ctx2, cancel2 := context.WithCancel(context.Background())
	quiet := watchParent(ctx2, func() int { return 7 }, 5*time.Millisecond)
	cancel2()
	select {
	case <-quiet:
		t.Fatal("a cancelled watch reported the parent gone")
	case <-time.After(30 * time.Millisecond):
	}
}
