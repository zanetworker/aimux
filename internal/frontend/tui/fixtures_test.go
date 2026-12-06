package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/agent"
)

// fixtureAPISession is the api fixture's session id, shaped like Claude
// Code's (a UUID): the timeline and other lookups accept nothing else. Plain
// digits, so it reads as a fixture (and no secret scanner takes it for a key).
const fixtureAPISession = "00000000-0000-4000-8000-000000000001"

// Shared fixtures for the TUI tests. Times are whole hours before now, so
// relative times render the same on every run.

func fixtureSessions(now time.Time) []agent.Agent {
	return []agent.Agent{
		{PID: 101, Name: "api", ProviderName: "claude", Model: "claude-sonnet-4-6", WorkingDir: "/src/api",
			GitBranch: "feat/auth", SessionID: fixtureAPISession, Status: agent.StatusActive,
			StartTime: now.Add(-2 * time.Hour), LastActivity: now.Add(-2 * time.Hour)},
		{PID: 102, Name: "web", ProviderName: "claude", Model: "claude-opus-4-6", WorkingDir: "/src/web",
			GitBranch: "main", Status: agent.StatusIdle,
			StartTime: now.Add(-3 * time.Hour), LastActivity: now.Add(-3 * time.Hour)},
		{PID: 103, Name: "docs", ProviderName: "codex", Model: "gpt-5", WorkingDir: "/src/docs",
			Status:    agent.StatusWaitingPermission,
			StartTime: now.Add(-4 * time.Hour), LastActivity: now.Add(-4 * time.Hour)},
	}
}

// fixtureTranscriptStart is when the fixture transcripts begin: a fixed time,
// as their turns are shown with clock times.
var fixtureTranscriptStart = time.Date(2026, 3, 2, 9, 30, 0, 0, time.UTC)

// writeTranscript writes a short Claude Code session under home (a prompt, a
// tool call and its result, an answer) and returns its path.
func writeTranscript(t *testing.T, home, project, sessionID string, start time.Time) string {
	t.Helper()
	ts := func(s int) string {
		return start.Add(time.Duration(s) * time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	cwd := "/src/" + project
	lines := []string{
		`{"type":"user","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(0) + `","message":{"role":"user","content":"Add idempotency keys to POST /charges"}}`,
		`{"type":"assistant","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(20) + `","message":{"model":"claude-sonnet-4-6","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"` + cwd + `/charges.go"}}],"usage":{"input_tokens":1200,"output_tokens":300}}}`,
		`{"type":"user","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(22) + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"func CreateCharge() {}"}]}}`,
		`{"type":"assistant","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(60) + `","message":{"model":"claude-sonnet-4-6","role":"assistant","content":[{"type":"text","text":"Retries now return the first charge."}],"usage":{"input_tokens":1500,"output_tokens":400}}}`,
	}
	dir := filepath.Join(home, ".claude", "projects", "-src-"+project)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sessionID+".jsonl")
	data := ""
	for _, l := range lines {
		data += l + "\n"
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
