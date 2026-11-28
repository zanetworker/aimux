package sandboxsync

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	sidOld = "11111111-1111-4111-8111-111111111111"
	sidNew = "22222222-2222-4222-8222-222222222222"
)

// fakeSandbox is a folder that stands for a sandbox's home. Its runner runs the commands for real, locally, with
// HOME set to that folder, as the gateway runs them inside the sandbox.
type fakeSandbox struct {
	home  string
	calls []string
}

func newSandbox(t *testing.T) *fakeSandbox {
	t.Helper()
	return &fakeSandbox{home: t.TempDir()}
}

func (s *fakeSandbox) run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	s.calls = append(s.calls, args[0])
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // G204: the test runs the package's own commands
	cmd.Env = append(os.Environ(), "HOME="+s.home)
	return cmd.Output()
}

func (s *fakeSandbox) write(t *testing.T, project, session, text string, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(s.home, ".claude", "projects", project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, session+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // G304: the test's temp folder
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(text)
	_ = f.Close()
	when := time.Now().Add(-age)
	_ = os.Chtimes(path, when, when)
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the test's temp folder
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTranscript_CopiesTheNewestAndThenOnlyWhatIsNew(t *testing.T) {
	sb := newSandbox(t)
	sb.write(t, "-tmp", sidOld, "old line\n", time.Hour)
	sb.write(t, "-sandbox", sidNew, "first\n", time.Minute)
	// A subagent's transcript, newer than both, is not the session's.
	sb.write(t, filepath.Join("-sandbox", sidNew, "subagents"), "33333333-3333-4333-8333-333333333333", "subagent\n", 0)
	s := &Syncer{Dir: filepath.Join(t.TempDir(), "cache"), Run: sb.run}

	got, err := s.Transcript(context.Background(), "ops-agent", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionID != sidNew || got.Path != filepath.Join(s.Dir, "ops-agent", sidNew+".jsonl") || read(t, got.Path) != "first\n" {
		t.Fatalf("%+v: %q", got, read(t, got.Path))
	}
	if info, _ := os.Stat(got.Path); info.Mode().Perm() != 0o600 {
		t.Errorf("the copy's mode is %v", info.Mode().Perm())
	}
	// The session goes on: only the added bytes are fetched, and the copy is whole. A half-written last line is
	// copied as it is and completed by the next read.
	sb.write(t, "-sandbox", sidNew, "second\nthi", 0)
	if got, err = s.Transcript(context.Background(), "ops-agent", ""); err != nil || read(t, got.Path) != "first\nsecond\nthi" {
		t.Fatalf("%v %q", err, read(t, got.Path))
	}
	sb.write(t, "-sandbox", sidNew, "rd\n", 0)
	if got, err = s.Transcript(context.Background(), "ops-agent", ""); err != nil || read(t, got.Path) != "first\nsecond\nthird\n" {
		t.Fatalf("%v %q", err, read(t, got.Path))
	}
	// Nothing new: one command (the look), no fetch.
	sb.calls = nil
	if _, err = s.Transcript(context.Background(), "ops-agent", ""); err != nil || len(sb.calls) != 1 || sb.calls[0] != "sh" {
		t.Errorf("an unchanged transcript cost %v", sb.calls)
	}
	// A named session is the one copied, even when another is newer.
	if got, err = s.Transcript(context.Background(), "ops-agent", sidOld); err != nil || got.SessionID != sidOld || read(t, got.Path) != "old line\n" {
		t.Fatalf("%+v %v", got, err)
	}
	// A transcript that became shorter was rewritten: the copy is replaced, not appended to.
	path := sb.write(t, "-tmp", sidOld, "", 0)
	if err := os.WriteFile(path, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = s.Transcript(context.Background(), "ops-agent", sidOld); err != nil || read(t, got.Path) != "new\n" {
		t.Fatalf("%v %q", err, read(t, got.Path))
	}
}

func TestTranscript_AsksAgainOnlyAfterAWhile(t *testing.T) {
	sb := newSandbox(t)
	sb.write(t, "-sandbox", sidNew, "first\n", 0)
	s := &Syncer{Dir: filepath.Join(t.TempDir(), "cache"), Run: sb.run, Every: time.Hour}
	if _, err := s.Transcript(context.Background(), "ops-agent", ""); err != nil {
		t.Fatal(err)
	}
	sb.write(t, "-sandbox", sidNew, "second\n", 0)
	sb.calls = nil
	got, err := s.Transcript(context.Background(), "ops-agent", "")
	if err != nil || len(sb.calls) != 0 || read(t, got.Path) != "first\n" {
		t.Errorf("within the interval: %v, calls %v, %q", err, sb.calls, read(t, got.Path))
	}
	// Another sandbox, or another session of this one, is not held back by it.
	if _, err := s.Transcript(context.Background(), "other-box", ""); err != nil || len(sb.calls) == 0 {
		t.Errorf("another sandbox was not asked: %v %v", err, sb.calls)
	}
}

func TestTranscript_WhatIsNotThereAndWhatIsNotSafe(t *testing.T) {
	sb := newSandbox(t)
	s := &Syncer{Dir: filepath.Join(t.TempDir(), "cache"), Run: sb.run}
	// A sandbox with no transcript yet: no error, no file.
	if got, err := s.Transcript(context.Background(), "empty-box", ""); err != nil || got.Path != "" {
		t.Errorf("no transcript: %+v %v", got, err)
	}
	if got, err := s.Transcript(context.Background(), "empty-box", sidOld); err != nil || got.Path != "" {
		t.Errorf("no such session: %+v %v", got, err)
	}
	// A sandbox's name and a session's id become a path on this machine: neither may leave the cache folder,
	// and nothing is run for one that could.
	for _, bad := range []string{"", "../escape", "a/b", "UPPER", "semi;colon", strings.Repeat("a", 80)} {
		sb.calls = nil
		if _, err := s.Transcript(context.Background(), bad, ""); err == nil || len(sb.calls) != 0 {
			t.Errorf("sandbox %q: err %v, ran %v", bad, err, sb.calls)
		}
	}
	for _, bad := range []string{"not-a-uuid", "../../etc/passwd", sidOld + "; rm -rf /"} {
		sb.calls = nil
		if _, err := s.Transcript(context.Background(), "ops-agent", bad); err == nil || len(sb.calls) != 0 {
			t.Errorf("session %q: err %v, ran %v", bad, err, sb.calls)
		}
	}
	// What the sandbox says is not trusted either: a file whose name is not a session id is not copied.
	sb.write(t, "-sandbox", "..%2F..%2Fescape", "x\n", 0)
	if got, err := s.Transcript(context.Background(), "ops-agent", ""); err == nil && got.Path != "" {
		t.Errorf("a transcript with a name that is no session id was copied to %s", got.Path)
	}
	// A sandbox that cannot be reached is an error that names it.
	down := &Syncer{Dir: s.Dir, Run: func(context.Context, string, ...string) ([]byte, error) { return nil, os.ErrDeadlineExceeded }}
	if _, err := down.Transcript(context.Background(), "ops-agent", ""); err == nil || !strings.Contains(err.Error(), "ops-agent") {
		t.Errorf("unreachable: %v", err)
	}
}

// Two programs (the TUI and the dashboard) keep the same copy. Whatever the timing, the copy is the transcript:
// no part of it is appended twice.
func TestTranscript_TwoCopiersShareOneCopy(t *testing.T) {
	sb := newSandbox(t)
	dir := filepath.Join(t.TempDir(), "cache")
	run := func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // G204: the package's own commands
		cmd.Env = append(os.Environ(), "HOME="+sb.home)
		return cmd.Output()
	}
	want := ""
	for round := range 6 {
		line := strings.Repeat("x", 200) + "\n"
		sb.write(t, "-sandbox", sidNew, line, 0)
		want += line
		done := make(chan error, 4)
		for range 4 {
			go func() {
				_, err := (&Syncer{Dir: dir, Run: run}).Transcript(context.Background(), "ops-agent", "")
				done <- err
			}()
		}
		for range 4 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if got := read(t, filepath.Join(dir, "ops-agent", sidNew+".jsonl")); got != want {
			t.Fatalf("round %d: the copy is %d bytes, the transcript %d", round, len(got), len(want))
		}
	}
}

// A view that must not wait asks for the copy as it stands: nothing the first time, while the read goes on behind
// it, and the copy once that has finished.
func TestCached_NeverWaitsForTheSandbox(t *testing.T) {
	sb := newSandbox(t)
	sb.write(t, "-sandbox", sidNew, "first\n", 0)
	release := make(chan struct{})
	s := &Syncer{Dir: filepath.Join(t.TempDir(), "cache"), Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		<-release // a slow gateway
		return sb.run(ctx, name, args...)
	}}
	began := time.Now()
	if got := s.Cached("ops-agent", ""); got.Path != "" || time.Since(began) > 200*time.Millisecond {
		t.Fatalf("the first ask: %+v after %s", got, time.Since(began))
	}
	if got := s.Cached("ops-agent", ""); got.Path != "" { // still reading: no second read is started, and no wait
		t.Fatalf("while reading: %+v", got)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for s.Cached("ops-agent", "").Path == "" {
		if time.Now().After(deadline) {
			t.Fatal("the copy never arrived")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := s.Cached("ops-agent", ""); read(t, got.Path) != "first\n" || got.SessionID != sidNew {
		t.Errorf("%+v", got)
	}
	if got := s.Cached("../escape", ""); got.Path != "" {
		t.Errorf("a name that is no sandbox: %+v", got)
	}
}

// What a sandbox prints is read up to a limit and no further: a sandbox cannot fill this machine's memory.
func TestBoundedOutput_StopsAtTheLimit(t *testing.T) {
	out, err := boundedOutput(exec.Command("sh", "-c", "head -c 3000000 /dev/zero"), 1000)
	if err == nil || len(out) > 1001 {
		t.Errorf("%d bytes kept, err %v; want an error and no more than the limit", len(out), err)
	}
	if out, err := boundedOutput(exec.Command("sh", "-c", "printf hello"), 1000); err != nil || string(out) != "hello" {
		t.Errorf("%q %v", out, err)
	}
	if _, err := boundedOutput(exec.Command("sh", "-c", "exit 3"), 1000); err == nil {
		t.Error("a command that failed reported no error")
	}
}
