package cmd

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/harnessconfig"
)

// --profile is not aimux's on the harness wrapper: it reaches Claude Code untouched, like every argument, and no
// sandbox is started from it (aimux spawn --profile starts profiles).
func TestClaude_ProfileIsTheHarnesss(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AIMUX_PROFILE_DIR", t.TempDir())
	var ran []string
	oldLook, oldExec := execLookPath, execReplace
	execLookPath = func(string) (string, error) { return "/usr/local/bin/claude", nil }
	execReplace = func(_ string, argv []string, _ []string) error { ran = argv; return nil }
	defer func() { execLookPath, execReplace = oldLook, oldExec }()
	claude, _ := harnessconfig.HostFor("claude-code")
	c := newHarnessCmd(claude, "")
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&bytes.Buffer{})
	c.SetArgs([]string{"--profile", "research"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if n := len(ran); n < 2 || ran[n-2] != "--profile" || ran[n-1] != "research" {
		t.Errorf("Claude Code was run with %q", ran)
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
