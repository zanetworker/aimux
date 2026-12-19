package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/profile"
)

// Every CLI path that runs a resume goes through resumeCommand: the fallback picker (no fzf) as well as
// aimux resume. A session started from a profile that leaves out the owner's setup is refused there, so no
// caller can start it with the owner's setup; an ordinary session is resumed by id.
func TestResumeCommand_RefusesACleanProfileSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ledgerDir := filepath.Join(home, ".aimux", "ledger")
	base, _ := profile.Resolve("base", nil)
	const clean, plain = "3f0c2b1e-8a57-4d0e-9c1f-6b2a7d5e4c10", "22222222-3333-4444-8555-666666666666"
	if err := controller.RecordLaunch(ledgerDir, controller.HostLaunch{Profile: "base", Digest: base.Digest(), Harness: "claude-code", Session: clean}, time.Now()); err != nil {
		t.Fatal(err)
	}

	if c, err := resumeCommand(clean, false); err == nil || c != nil || !strings.Contains(err.Error(), "aimux spawn --profile base") {
		t.Fatalf("clean session: cmd %v, err %v; want refused, naming aimux spawn --profile base", c, err)
	}
	c, err := resumeCommand(plain, true)
	if err != nil || c == nil {
		t.Fatalf("plain session: %v", err)
	}
	if got := strings.Join(c.Args, " "); !strings.Contains(got, "--resume "+plain) || !strings.Contains(got, "--dangerously-skip-permissions") {
		t.Errorf("plain session runs %q", got)
	}
	if c, err := resumeCommand("--dangerously-skip-permissions", false); err == nil || c != nil {
		t.Errorf("an id that is a flag: cmd %v, err %v", c, err)
	}
	// aimux resume "" passes cobra's one-argument check: an empty id is no session, never a bare --resume.
	if c, err := resumeCommand("", false); err == nil || c != nil {
		t.Errorf("empty id: cmd %v, err %v", c, err)
	}
	if _, _, err := buildResumeBuilder(config.Default())("", false); err == nil {
		t.Error("the dry-run builder took an empty id")
	}
}

// A resume runs in the folder recorded in the session, not the one rebuilt from its transcript folder's name,
// which can be another folder that exists: here the transcript sits under the name of one folder and records
// another.
func TestResumeCommand_RunsInTheRecordedFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	work, named := t.TempDir(), t.TempDir() // both exist
	const id = "22222222-3333-4444-8555-666666666666"
	folder := filepath.Join(home, ".claude", "projects", strings.ReplaceAll(named, "/", "-"))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"` + id + `","cwd":"` + work + `","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(filepath.Join(folder, id+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := resumeCommand(id, false)
	if err != nil {
		t.Fatal(err)
	}
	if c.Dir != work {
		t.Errorf("runs in %q, want the recorded %q", c.Dir, work)
	}
	if _, dir, err := buildResumeBuilder(config.Default())(id, false); err != nil || dir != work {
		t.Errorf("dry run names %q, %v; want %q", dir, err, work)
	}
}

// A session whose recorded folder no longer exists is not resumed somewhere else.
func TestResumeCommand_RecordedFolderGone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	gone := filepath.Join(t.TempDir(), "removed")
	const id = "22222222-3333-4444-8555-666666666666"
	folder := filepath.Join(home, ".claude", "projects", strings.ReplaceAll(gone, "/", "-"))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"` + id + `","cwd":"` + gone + `","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(filepath.Join(folder, id+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := resumeCommand(id, false); err == nil || c != nil || !strings.Contains(err.Error(), gone) {
		t.Errorf("cmd %v, err %v; want refused, naming the folder", c, err)
	}
	if _, _, err := buildResumeBuilder(config.Default())(id, false); err == nil || !strings.Contains(err.Error(), gone) {
		t.Errorf("dry run: %v; want refused like the resume itself", err)
	}
}
