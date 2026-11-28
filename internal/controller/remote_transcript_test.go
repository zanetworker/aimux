package controller

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	aimuxotel "github.com/zanetworker/aimux/internal/otel"
	"github.com/zanetworker/aimux/internal/sandboxsync"
	"github.com/zanetworker/aimux/internal/trace"
)

const sandboxSession = "22222222-2222-4222-8222-222222222222"

// sandboxHome is a folder standing for a sandbox's home, with one transcript; its runner runs the commands for
// real with HOME set there, as the gateway runs them in the sandbox.
func sandboxHome(t *testing.T, lines string) sandboxsync.Runner {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "-tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sandboxSession+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	return func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // G204: the package's own commands
		cmd.Env = append(os.Environ(), "HOME="+home)
		return cmd.Output()
	}
}

func parseFile(path string) ([]trace.Turn, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the test's temp folder
	if err != nil {
		return nil, err
	}
	return aimuxotel.ParseSessionTurns(data), nil
}

const twoTurns = `{"type":"user","promptId":"p1","timestamp":"2026-11-28T10:00:00Z","message":{"role":"user","content":"first question"}}
{"type":"assistant","timestamp":"2026-11-28T10:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"first answer"}]}}
{"type":"user","promptId":"p2","timestamp":"2026-11-28T10:01:00Z","message":{"role":"user","content":"second question"}}
{"type":"assistant","timestamp":"2026-11-28T10:01:05Z","message":{"role":"assistant","content":[{"type":"text","text":"second answer"}]}}
`

// A sandbox that sends nothing, and whose session aimux never started, still has a trace: its transcript is read
// through the gateway and parsed as a local one is.
func TestRemoteTraces_ReadsTheSandboxsOwnTranscript(t *testing.T) {
	traces := RemoteTraces{
		Sync:  &sandboxsync.Syncer{Dir: filepath.Join(t.TempDir(), "cache"), Run: sandboxHome(t, twoTurns)},
		Parse: parseFile,
	}
	// No session id is known for it, and no telemetry ever arrived.
	turns := traces.Turns("", "ops-agent")
	if len(turns) != 2 {
		t.Fatalf("%d turns, want the transcript's 2: %+v", len(turns), turns)
	}
	// A name that is not a session id is treated as unknown, not passed on.
	if got := traces.Turns("sandbox-ops-agent", "ops-agent"); len(got) != 2 {
		t.Errorf("with a name for an id: %d turns", len(got))
	}
	if got := traces.Turns(sandboxSession, "ops-agent"); len(got) != 2 {
		t.Errorf("by its id: %d turns", len(got))
	}
	// The path of the copy, for a front that reads a file itself.
	if path := traces.Transcript("", "ops-agent"); filepath.Base(path) != sandboxSession+".jsonl" {
		t.Errorf("copy at %q", path)
	}
	// A sandbox with nothing in it, and one that cannot be reached, are no turns, not a failure.
	empty := RemoteTraces{Sync: &sandboxsync.Syncer{Dir: t.TempDir(), Run: sandboxHome(t, "")}, Parse: parseFile}
	if got := empty.Turns("", "ops-agent"); len(got) != 0 {
		t.Errorf("an empty transcript: %d turns", len(got))
	}
	down := RemoteTraces{Sync: &sandboxsync.Syncer{Dir: t.TempDir(), Run: func(context.Context, string, ...string) ([]byte, error) { return nil, os.ErrDeadlineExceeded }}, Parse: parseFile}
	if got := down.Turns("", "ops-agent"); len(got) != 0 {
		t.Errorf("unreachable: %d turns", len(got))
	}
	// With nothing to read transcripts with, it is the reader it was: telemetry, then nothing.
	if got := (RemoteTraces{}).Turns("", ""); got != nil {
		t.Errorf("no sandbox and no store: %+v", got)
	}
}
