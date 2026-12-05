package provider

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zanetworker/aimux/internal/agent"
)

// Verify Codex implements the Provider interface at compile time.
var _ Provider = (*Codex)(nil)

func TestCodexName(t *testing.T) {
	c := &Codex{}
	if got := c.Name(); got != "codex" {
		t.Errorf("Codex.Name() = %q, want %q", got, "codex")
	}
}

func TestCodexDiscover(t *testing.T) {
	c := &Codex{}
	_, err := c.Discover()
	if err != nil {
		t.Errorf("Codex.Discover() error = %v, want nil", err)
	}
	// Codex now does real discovery; result depends on running processes
}

func TestCodexDiscoverWithTmux(t *testing.T) {
	// Verify that Discover() works correctly with tmux session matching.
	// Even if tmux is not installed or has no sessions, Discover() should
	// not error — ListTmuxSessions() returns nil gracefully.
	c := &Codex{}
	agents, err := c.Discover()
	if err != nil {
		t.Fatalf("Codex.Discover() with tmux matching error = %v, want nil", err)
	}
	// If any agents were discovered, verify the TMuxSession field is a string
	// (may be empty if no matching tmux session exists).
	for _, a := range agents {
		_ = a.TMuxSession // access the field to ensure it's set without panic
	}
}

func TestCodexResumeCommand(t *testing.T) {
	c := &Codex{}
	cmd := c.ResumeCommand(agent.Agent{SessionID: "test-session", WorkingDir: "/tmp"})
	if cmd == nil {
		t.Skip("codex binary not found")
	}
	// Should produce: codex resume --no-alt-screen <session-id>
	args := cmd.Args
	if len(args) < 4 || args[1] != "resume" || args[2] != "--no-alt-screen" || args[3] != "test-session" {
		t.Errorf("Codex.ResumeCommand() args = %v, want [codex resume --no-alt-screen test-session]", args)
	}
}

func TestCodexCanEmbed(t *testing.T) {
	c := &Codex{}
	if c.CanEmbed() {
		t.Error("Codex.CanEmbed() = true, want false")
	}
}

func TestCodexFindSessionFile_NoWorkingDir(t *testing.T) {
	c := &Codex{}
	a := agent.Agent{SessionID: "some-id"}
	if got := c.FindSessionFile(a); got != "" {
		t.Errorf("FindSessionFile(no WorkingDir) = %q, want empty", got)
	}
}

func TestCodexSpawnCommand_Default(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/myproject", "", "")
	if cmd == nil {
		t.Fatal("SpawnCommand returned nil")
	}
	if cmd.Dir != "/tmp/myproject" {
		t.Errorf("cmd.Dir = %q, want %q", cmd.Dir, "/tmp/myproject")
	}
	assertArgPresent(t, cmd.Args, "--no-alt-screen")
	assertArgsContain(t, cmd.Args, "--sandbox", "workspace-write")
	if base := filepath.Base(cmd.Args[0]); base != "codex" {
		t.Errorf("binary = %q, want %q", base, "codex")
	}
}

func TestCodexSpawnCommand_DefaultMode(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/myproject", "", "default")
	if cmd == nil {
		t.Fatal("SpawnCommand returned nil")
	}
	assertArgPresent(t, cmd.Args, "--no-alt-screen")
	assertArgsContain(t, cmd.Args, "--sandbox", "workspace-write")
}

func TestCodexSpawnCommand_FullAuto(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/myproject", "", "full-auto")
	if cmd == nil {
		t.Fatal("SpawnCommand returned nil")
	}
	assertArgPresent(t, cmd.Args, "--no-alt-screen")
	// Codex has no --full-auto any more (0.170.0 rejects it): the word means what the flag did, its workspace
	// sandbox, asking on request.
	assertArgAbsent(t, cmd.Args, "--full-auto")
	assertArgsContain(t, cmd.Args, "--sandbox", "workspace-write")
	assertArgsContain(t, cmd.Args, "--ask-for-approval", "on-request")
}

func TestCodexSpawnCommand_WithModel(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/myproject", "o3", "")
	if cmd == nil {
		t.Fatal("SpawnCommand returned nil")
	}
	assertArgsContain(t, cmd.Args, "--model", "o3")
}

func TestCodexSpawnCommand_DefaultModelSkipped(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/myproject", "default", "")
	if cmd == nil {
		t.Fatal("SpawnCommand returned nil")
	}
	for _, a := range cmd.Args {
		if a == "--model" {
			t.Error("SpawnCommand with model='default' should not produce --model flag")
		}
	}
}

func TestCodexSpawnArgs(t *testing.T) {
	c := &Codex{}
	sa := c.SpawnArgs()
	expectedModels := []string{"default", "o3", "o4-mini"}
	expectedModes := Modes // aimux's words, the same for every harness

	if len(sa.Models) != len(expectedModels) {
		t.Fatalf("SpawnArgs.Models length = %d, want %d", len(sa.Models), len(expectedModels))
	}
	for i, m := range expectedModels {
		if sa.Models[i] != m {
			t.Errorf("SpawnArgs.Models[%d] = %q, want %q", i, sa.Models[i], m)
		}
	}

	if len(sa.Modes) != len(expectedModes) {
		t.Fatalf("SpawnArgs.Modes length = %d, want %d", len(sa.Modes), len(expectedModes))
	}
	for i, m := range expectedModes {
		if sa.Modes[i] != m {
			t.Errorf("SpawnArgs.Modes[%d] = %q, want %q", i, sa.Modes[i], m)
		}
	}
}

func TestCodexRecentDirs_NoHome(t *testing.T) {
	// Just verify it doesn't panic when called
	c := &Codex{}
	_ = c.RecentDirs(5)
}

// --- Helper tests ---

func TestExtractCodexCWD_Provider(t *testing.T) {
	tmpDir := t.TempDir()

	meta := map[string]string{
		"type": "session_meta",
		"cwd":  "/home/user/project",
	}
	metaJSON, _ := json.Marshal(meta)
	content := append(metaJSON, '\n')
	content = append(content, []byte(`{"type":"message","text":"hello"}`+"\n")...)

	path := filepath.Join(tmpDir, "session.jsonl")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	got := extractCodexCWD(path)
	if got != "/home/user/project" {
		t.Errorf("extractCodexCWD = %q, want %q", got, "/home/user/project")
	}
}

func TestExtractCodexCWD_NoCWD(t *testing.T) {
	tmpDir := t.TempDir()

	path := filepath.Join(tmpDir, "session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"message"}"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := extractCodexCWD(path)
	if got != "" {
		t.Errorf("extractCodexCWD = %q, want empty string", got)
	}
}

func TestExtractCodexCWD_MissingFile(t *testing.T) {
	got := extractCodexCWD("/nonexistent/path/session.jsonl")
	if got != "" {
		t.Errorf("extractCodexCWD on missing file = %q, want empty", got)
	}
}

func TestCodexParseSessionTokens(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "session.jsonl")

	lines := []string{
		`{"timestamp":"2026-02-28T09:37:29.758Z","type":"session_meta","payload":{"id":"test-123","cwd":"/tmp/project"}}`,
		`{"timestamp":"2026-02-28T09:38:00.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":50000,"cached_input_tokens":3000,"output_tokens":1200,"total_tokens":51200}}}}`,
		`{"timestamp":"2026-02-28T09:39:00.000Z","model":"o3","type":"response"}`,
	}
	content := []byte(strings.Join(lines, "\n") + "\n")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Codex{}
	info := c.parseSession(path)

	if info.sessionID != "test-123" {
		t.Errorf("sessionID = %q, want %q", info.sessionID, "test-123")
	}
	if info.cwd != "/tmp/project" {
		t.Errorf("cwd = %q, want %q", info.cwd, "/tmp/project")
	}
	if info.tokensIn != 50000 {
		t.Errorf("tokensIn = %d, want %d", info.tokensIn, 50000)
	}
	if info.tokensOut != 1200 {
		t.Errorf("tokensOut = %d, want %d", info.tokensOut, 1200)
	}
	if info.cachedIn != 3000 {
		t.Errorf("cachedIn = %d, want %d", info.cachedIn, 3000)
	}
	if info.model != "o3" {
		t.Errorf("model = %q, want %q", info.model, "o3")
	}
}

func TestCodexParseSession_NoTokens(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "session.jsonl")

	content := `{"timestamp":"2026-02-28T09:37:29.758Z","type":"session_meta","payload":{"id":"test-456","cwd":"/tmp"}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Codex{}
	info := c.parseSession(path)

	if info.sessionID != "test-456" {
		t.Errorf("sessionID = %q, want %q", info.sessionID, "test-456")
	}
	if info.tokensIn != 0 {
		t.Errorf("tokensIn = %d, want 0", info.tokensIn)
	}
	if info.tokensOut != 0 {
		t.Errorf("tokensOut = %d, want 0", info.tokensOut)
	}
}

// --- Codex ParseTrace tests ---

func TestCodexParseTrace_BasicTurn(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "session.jsonl")

	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"session_meta","payload":{"id":"abc-123","cwd":"/tmp/test"}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"fix the bug"}}
{"timestamp":"2026-01-01T10:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"I'll look at it."}]}}
{"timestamp":"2026-01-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c1","arguments":"{\"cmd\":\"cat main.go\"}"}}
{"timestamp":"2026-01-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"file contents here"}}`

	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Codex{}
	turns, err := c.ParseTrace(path)
	if err != nil {
		t.Fatalf("ParseTrace error: %v", err)
	}

	if len(turns) != 1 {
		t.Fatalf("ParseTrace returned %d turns, want 1", len(turns))
	}

	turn := turns[0]
	if turn.Number != 1 {
		t.Errorf("Number = %d, want 1", turn.Number)
	}
	if len(turn.UserLines) == 0 || turn.UserLines[0] != "fix the bug" {
		t.Errorf("UserLines = %v, want [\"fix the bug\"]", turn.UserLines)
	}
	if len(turn.Actions) != 1 {
		t.Fatalf("Actions has %d entries, want 1", len(turn.Actions))
	}
	if turn.Actions[0].Name != "Bash" {
		t.Errorf("Actions[0].Name = %q, want %q (mapped from exec_command)", turn.Actions[0].Name, "Bash")
	}
	if !strings.Contains(turn.Actions[0].Snippet, "cat main.go") {
		t.Errorf("Actions[0].Snippet = %q, should contain %q", turn.Actions[0].Snippet, "cat main.go")
	}
	if len(turn.OutputLines) == 0 || turn.OutputLines[0] != "I'll look at it." {
		t.Errorf("OutputLines = %v, want [\"I'll look at it.\"]", turn.OutputLines)
	}
}

func TestCodexParseTrace_FunctionCallError(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "session.jsonl")

	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"session_meta","payload":{"id":"test"}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"run tests"}}
{"timestamp":"2026-01-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c1","arguments":"{\"cmd\":\"go test\"}"}}
{"timestamp":"2026-01-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"Process exited with code 1\nerror in test"}}`

	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Codex{}
	turns, err := c.ParseTrace(path)
	if err != nil {
		t.Fatalf("ParseTrace error: %v", err)
	}

	if len(turns) != 1 {
		t.Fatalf("expected 1 turn, got %d", len(turns))
	}
	if len(turns[0].Actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(turns[0].Actions))
	}
	action := turns[0].Actions[0]
	if action.Success {
		t.Error("expected action.Success = false for error output")
	}
	if action.ErrorMsg == "" {
		t.Error("expected non-empty ErrorMsg for error output")
	}
}

func TestCodexParseTrace_MissingFile(t *testing.T) {
	c := &Codex{}
	_, err := c.ParseTrace("/nonexistent/path/session.jsonl")
	if err == nil {
		t.Error("ParseTrace on missing file should return error")
	}
}

func TestCodexParseTrace_EmptyFile(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "empty.jsonl")
	if err := os.WriteFile(path, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Codex{}
	turns, err := c.ParseTrace(path)
	if err != nil {
		t.Fatalf("ParseTrace error: %v", err)
	}
	if len(turns) != 0 {
		t.Errorf("expected 0 turns for empty file, got %d", len(turns))
	}
}

func TestCodexParseTrace_ToolNameMapping(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "session.jsonl")

	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"session_meta","payload":{"id":"test"}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"read a file"}}
{"timestamp":"2026-01-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"read_file","call_id":"c1","arguments":"{\"file_path\":\"main.go\"}"}}
{"timestamp":"2026-01-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"package main"}}`

	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &Codex{}
	turns, err := c.ParseTrace(path)
	if err != nil {
		t.Fatalf("ParseTrace error: %v", err)
	}

	if len(turns) != 1 || len(turns[0].Actions) != 1 {
		t.Fatalf("expected 1 turn with 1 action")
	}
	if turns[0].Actions[0].Name != "Read" {
		t.Errorf("tool name mapping: got %q, want %q", turns[0].Actions[0].Name, "Read")
	}
}

// --- codexToolName tests (moved from views) ---

func TestCodexToolName(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"exec_command", "Bash"},
		{"shell", "Bash"},
		{"read_file", "Read"},
		{"write_file", "Write"},
		{"apply_patch", "Edit"},
		{"edit_file", "Edit"},
		{"search_files", "Grep"},
		{"grep", "Grep"},
		{"list_directory", "Ls"},
		{"ls", "Ls"},
		{"unknown_short", "unknown_shor"}, // truncated to 12
		{"tiny", "tiny"},                  // short enough, no truncation
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := codexToolName(tt.input)
			if got != tt.want {
				t.Errorf("codexToolName(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

// --- Codex new mode tests ---

func TestCodexSpawnCommand_FullAccess(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/p", "", "full-access")
	// The older word for bypass: Codex's own flag for no approvals and no sandbox.
	assertArgPresent(t, cmd.Args, "--dangerously-bypass-approvals-and-sandbox")
	assertArgAbsent(t, cmd.Args, "--sandbox")
}

func TestCodexSpawnCommand_ReadOnly(t *testing.T) {
	c := &Codex{}
	cmd := c.SpawnCommand("/tmp/p", "", "read-only")
	assertArgsContain(t, cmd.Args, "--sandbox", "read-only")
}

func TestCodexParseTrace_PreservesIndentation(t *testing.T) {
	tmpDir := t.TempDir()
	path := filepath.Join(tmpDir, "codex.jsonl")

	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"session_meta","payload":{"id":"test"}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"show code"}}
{"timestamp":"2026-01-01T10:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Here:\n` + "```" + `\nfunc main() {\n    fmt.Println(\"hi\")\n}\n` + "```" + `"}]}}`

	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	cx := &Codex{}
	turns, err := cx.ParseTrace(path)
	if err != nil {
		t.Fatalf("ParseTrace error: %v", err)
	}

	if len(turns) != 1 {
		t.Fatalf("expected 1 turn, got %d", len(turns))
	}

	found := false
	for _, line := range turns[0].OutputLines {
		if strings.HasPrefix(line, "    ") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected indented line, got: %v", turns[0].OutputLines)
	}
}

func TestCodexOTELEnv(t *testing.T) {
	c := &Codex{}
	env := c.OTELEnv("http://localhost:4318")

	required := []string{
		"OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318",
		"OTEL_LOGS_EXPORTER=otlp",
	}
	for _, r := range required {
		if !strings.Contains(env, r) {
			t.Errorf("OTELEnv missing %q, got:\n%s", r, env)
		}
	}
}

// Codex counts cached input inside its input tokens. Each token is charged once: uncached input at the input
// rate, cached input at the cached rate.
func TestCodexSessionCost(t *testing.T) {
	// gpt-6.2-sol: 2 per million input, 0.10 cached, 10 output.
	got := codexSessionCost("gpt-6.2-sol", 1_000_000, 100_000, 600_000)
	if want := 0.4*2 + 0.6*0.10 + 0.1*10; math.Abs(got-want) > 1e-9 {
		t.Errorf("cost %v, want %v", got, want)
	}
	// A report with more cached than input charges no negative input.
	if got := codexSessionCost("gpt-6.2-sol", 100, 0, 500); got < 0 || math.Abs(got-500*0.10/1e6) > 1e-12 {
		t.Errorf("cost %v", got)
	}
	if got := codexSessionCost("no-such-model", 1000, 1000, 0); got != 0 {
		t.Errorf("unknown model cost %v", got)
	}
}

// Current Codex records the model a turn runs on in its turn context, and nowhere else: a session started with a
// plain `codex` is priced only if the parser reads it there. The last turn's model is the session's.
func TestCodexParseSession_ModelFromTurnContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	lines := []string{
		`{"timestamp":"2026-11-29T09:37:29.758Z","type":"session_meta","payload":{"id":"s-1","cwd":"/tmp/project"}}`,
		`{"timestamp":"2026-11-29T09:37:30.000Z","type":"turn_context","payload":{"cwd":"/tmp/project","model":"gpt-6.2-astra"}}`,
		`{"timestamp":"2026-11-29T09:38:00.000Z","type":"turn_context","payload":{"cwd":"/tmp/project","model":"gpt-6.2-sol"}}`,
		`{"timestamp":"2026-11-29T09:38:10.000Z","type":"turn_context","payload":{"cwd":"/tmp/project"}}`,
		`{"timestamp":"2026-11-29T09:38:30.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000000,"cached_input_tokens":600000,"output_tokens":100000}}}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := (&Codex{}).parseSession(path)
	if info.model != "gpt-6.2-sol" {
		t.Fatalf("model = %q, want gpt-6.2-sol", info.model)
	}
	if got, want := codexSessionCost(info.model, info.tokensIn, info.tokensOut, info.cachedIn), 0.4*2+0.6*0.10+0.1*10; math.Abs(got-want) > 1e-9 {
		t.Errorf("cost %v, want %v", got, want)
	}
}

// The record shapes Codex writes since late 2026 (one `exec` script tool whose commands arrive as
// item_completed CommandExecution items, prompts as item_completed UserMessage), taken from real
// transcripts with neutral values: testdata/codex-items.jsonl.
func TestParseCodexTrace_Items_TurnsAndActions(t *testing.T) {
	turns, err := (&Codex{}).ParseTrace("testdata/codex-items.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2 (one per UserMessage)", len(turns))
	}
	one := turns[0]
	if got := strings.Join(one.UserLines, "|"); got != "Fix the failing test|in the parser" {
		t.Errorf("turn 1 prompt = %q", got)
	}
	if want := time.Date(2026, 12, 4, 10, 0, 0, 300_000_000, time.UTC); !one.Timestamp.Equal(want) {
		t.Errorf("turn 1 starts at %v, want %v (its UserMessage)", one.Timestamp, want)
	}
	type act struct {
		name, input string
		ok          bool
	}
	var got []act
	for _, a := range one.Actions {
		got = append(got, act{a.Name, a.Input, a.Success})
	}
	want := []act{
		{"Bash", "go test ./internal/provider/ -run TestParseCodexTrace_Items_ParsesNewFormatWithLongName", true},
		{"Bash", "go vet ./...", false},
		{"github.search_issues", `{"q":"parser"}`, true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("turn 1 actions:\n got  %+v\n want %+v (the exec wrapper is not an action of its own)", got, want)
	}
	if s := one.Actions[0].Snippet; !strings.HasPrefix(s, "$ go test") || len(s) > 62 {
		t.Errorf("snippet = %q, want a short $ line", s)
	}
	if e := one.Actions[1].ErrorMsg; !strings.Contains(e, "unreachable code") {
		t.Errorf("failed command's error = %q, want its output", e)
	}
	if one.Actions[0].ErrorMsg != "" {
		t.Errorf("a passing command carries an error: %q", one.Actions[0].ErrorMsg)
	}
	if one.TokensIn != 1200 || one.TokensOut != 340 {
		t.Errorf("tokens = %d in, %d out; want 1200, 340", one.TokensIn, one.TokensOut)
	}
	if got := strings.Join(one.OutputLines, "|"); got != "The vet failure is in codex.go.|Fixed it." {
		t.Errorf("turn 1 reply = %q", got)
	}

	two := turns[1]
	if got := strings.Join(two.UserLines, "|"); got != "Now run it again" {
		t.Errorf("turn 2 prompt = %q", got)
	}
	if len(two.Actions) != 1 || two.Actions[0].Input != "git status" || !two.Actions[0].Success {
		t.Errorf("turn 2 actions = %+v, want one passing `git status` (a command not run through a shell)", two.Actions)
	}
	// Codex reports running totals; a turn holds its own share.
	if two.TokensIn != 300 || two.TokensOut != 60 {
		t.Errorf("turn 2 tokens = %d in, %d out; want 300, 60 (1500-1200, 400-340)", two.TokensIn, two.TokensOut)
	}
	// The next prompt's records do not stretch the previous turn to when the owner came back.
	if want := time.Date(2026, 12, 4, 10, 0, 9, 100_000_000, time.UTC); one.EndTime.After(want) {
		t.Errorf("turn 1 ends at %v, after its last record at %v", one.EndTime, want)
	}
}

// A result that arrives after later calls were added to the turn still lands on its own call.
func TestParseCodexTrace_FailureOfAnEarlierCallIsKept(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, `{"timestamp":"2026-01-01T10:00:0%dZ","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c%d","arguments":"{\"cmd\":\"step %d\"}"}}`+"\n", i, i, i)
	}
	b.WriteString(`{"timestamp":"2026-01-01T10:00:08Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"Process exited with code 1\nboom"}}` + "\n")
	turns := parseCodexJSONL(b.String())
	if len(turns) != 1 || len(turns[0].Actions) != 6 {
		t.Fatalf("got %d turns, want 1 turn of 6 calls", len(turns))
	}
	first := turns[0].Actions[0]
	if first.Success || !strings.Contains(first.ErrorMsg, "boom") {
		t.Fatalf("call c1 = success %v, error %q; want its failure kept", first.Success, first.ErrorMsg)
	}
	for _, a := range turns[0].Actions[1:] {
		if !a.Success {
			t.Errorf("%s marked failed; only c1 failed", a.ToolUseID)
		}
	}
}

// A transcript carrying both forms of one prompt (the older user_message event and the newer
// UserMessage item) opens one turn for it; a different prompt still opens its own.
func TestParseCodexTrace_BothPromptFormsOpenOneTurn(t *testing.T) {
	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"event_msg","payload":{"type":"user_message","message":"run the tests"}}
{"timestamp":"2026-01-01T10:00:00Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"run the tests"}]}}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["go","test"],"status":"completed","exit_code":0}}}
{"timestamp":"2026-01-01T10:01:00Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"run the tests"}]}}}`
	turns := parseCodexJSONL(data)
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2: the doubled prompt is one turn, the repeat after work is another", len(turns))
	}
	if len(turns[0].Actions) != 1 || turns[0].Actions[0].Input != "go test" {
		t.Errorf("turn 1 actions = %+v, want the one command", turns[0].Actions)
	}
}

// An MCP call is failed when its status says so or its result is an error; otherwise it passed.
func TestParseCodexTrace_MCPCallOutcome(t *testing.T) {
	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"look it up"}]}}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","server":"jira","tool":"get_issue","arguments":{},"status":"completed","result":{"content":[],"isError":true}}}}
{"timestamp":"2026-01-01T10:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","server":"jira","tool":"get_issue","arguments":{},"status":"failed"}}}
{"timestamp":"2026-01-01T10:00:03Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","server":"jira","tool":"get_issue","arguments":{},"status":"completed","result":{"content":[],"isError":false}}}}`
	turns := parseCodexJSONL(data)
	if len(turns) != 1 || len(turns[0].Actions) != 3 {
		t.Fatalf("got %+v, want one turn of three calls", turns)
	}
	var got []bool
	for _, a := range turns[0].Actions {
		got = append(got, a.Success)
	}
	if !reflect.DeepEqual(got, []bool{false, false, true}) {
		t.Errorf("outcomes = %v, want [false false true] (error result, failed status, passed)", got)
	}
}

// A transcript in the older form, with records before its first prompt, keeps the turn numbers it
// always had: saved labels and notes are found by turn number (evaluation.Store.GetForTurn).
func TestParseCodexTrace_OlderFormKeepsItsTurnNumbers(t *testing.T) {
	data := `{"timestamp":"2026-01-01T10:00:00Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"rules"}]}}
{"timestamp":"2026-01-01T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"first"}}
{"timestamp":"2026-01-01T10:00:02Z","type":"event_msg","payload":{"type":"user_message","message":"second"}}`
	turns := parseCodexJSONL(data)
	var got []string
	for _, tr := range turns {
		got = append(got, fmt.Sprintf("%d:%s", tr.Number, strings.Join(tr.UserLines, " ")))
	}
	if want := []string{"1:", "2:first", "3:second"}; !reflect.DeepEqual(got, want) {
		t.Errorf("turns = %v, want %v", got, want)
	}
}

func TestParseCodexTrace_CommandOutcomeAndInput(t *testing.T) {
	long := "echo x" + strings.Repeat("é", 40) // two bytes each: byte 57 falls inside one
	item := func(cmd, status, exit string) string {
		return `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":` + cmd + `,"status":"` + status + `"` + exit + `}}}`
	}
	data := strings.Join([]string{
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"go"}]}}}`,
		item(`["/bin/zsh","-lc","ls"]`, "declined", ""),
		item(`["python3","-c","print(1)"]`, "completed", `,"exit_code":0`),
		item(`["cat","my file.txt"]`, "completed", `,"exit_code":0`),
		item(`["/bin/bash","-c",`+strconv.Quote(long)+`]`, "completed", `,"exit_code":0`),
	}, "\n")
	acts := parseCodexJSONL(data)[0].Actions
	if len(acts) != 4 {
		t.Fatalf("got %d actions, want 4", len(acts))
	}
	if acts[0].Success || !strings.Contains(acts[0].ErrorMsg, "declined") {
		t.Errorf("declined command: success %v, error %q; want failed, saying declined", acts[0].Success, acts[0].ErrorMsg)
	}
	if acts[1].Input != "python3 -c 'print(1)'" {
		t.Errorf("python -c input = %q, want the whole command (only shells are unwrapped)", acts[1].Input)
	}
	if acts[2].Input != "cat 'my file.txt'" {
		t.Errorf("argument with a space = %q, want it quoted", acts[2].Input)
	}
	if acts[3].Input != long || !utf8.ValidString(acts[3].Snippet) || !strings.HasSuffix(acts[3].Snippet, "...") {
		t.Errorf("long command: input %q, snippet %q; want the full input and a valid, shortened snippet", acts[3].Input, acts[3].Snippet)
	}
}

func TestParseCodexTrace_MCPErrorKeepsItsText(t *testing.T) {
	data := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"go"}]}}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","server":"jira","tool":"get_issue","status":"completed","result":{"content":[{"type":"text","text":"issue ABC-1 not found"}],"isError":true}}}}`
	a := parseCodexJSONL(data)[0].Actions[0]
	if a.Success || a.ErrorMsg != "issue ABC-1 not found" {
		t.Errorf("got success %v, error %q; want failed with the server's text", a.Success, a.ErrorMsg)
	}
}

// The same words asked twice are two turns when an answer came between them.
func TestParseCodexTrace_RepeatedPromptAfterAReplyIsANewTurn(t *testing.T) {
	data := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"continue"}]}}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done one"}]}}
{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"continue"}]}}}`
	if n := len(parseCodexJSONL(data)); n != 2 {
		t.Errorf("turns = %d, want 2", n)
	}
}

// Found by mutation testing (gremlins) on the lines the item parser added: each case below killed a
// mutant the earlier tests let live.
func TestParseCodexTrace_Items_TurnNumbers(t *testing.T) {
	turns, err := (&Codex{}).ParseTrace("testdata/codex-items.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if turns[0].Number != 1 || turns[1].Number != 2 {
		t.Errorf("turn numbers = %d, %d; want 1, 2 (the empty opening turn is replaced, not counted)", turns[0].Number, turns[1].Number)
	}
}

func TestParseCodexTrace_StepBeforeAnyPromptOpensTurnOne(t *testing.T) {
	data := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["ls"],"status":"completed","exit_code":0}}}`
	turns := parseCodexJSONL(data)
	if len(turns) != 1 || turns[0].Number != 1 || len(turns[0].Actions) != 1 {
		t.Fatalf("got %+v, want turn 1 holding the command", turns)
	}
}

func TestParseCodexTrace_CompletedCommandWithoutExitCodePassed(t *testing.T) {
	data := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["ls"],"status":"completed"}}}`
	if a := parseCodexJSONL(data)[0].Actions[0]; !a.Success {
		t.Errorf("completed command with no exit code: success %v, want true", a.Success)
	}
}

func TestShortenAndCutRunes_Limits(t *testing.T) {
	exact := strings.Repeat("a", 60)
	if got := shorten(exact, 60); got != exact {
		t.Errorf("shorten of exactly 60 bytes = %q, want it unchanged", got)
	}
	if got := cutRunes(strings.Repeat("b", 200), 200); len(got) != 200 {
		t.Errorf("cutRunes of exactly 200 bytes kept %d", len(got))
	}
	long := "x" + strings.Repeat("é", 100) // two bytes each, so an odd limit falls inside one
	for _, n := range []int{57, 199} {
		got := cutRunes(long, n)
		if len(got) > n || !utf8.ValidString(got) {
			t.Errorf("cutRunes(_, %d) = %d bytes, valid %v; want at most %d valid bytes", n, len(got), utf8.ValidString(got), n)
		}
	}
	if got := shorten(long, 60); len(got) > 60 {
		t.Errorf("shorten(_, 60) = %d bytes, want at most 60", len(got))
	}
	// Transcripts can hold invalid bytes; a cut never panics on them.
	if got := cutRunes("\x80\x80\x80", 2); got != "" {
		t.Errorf("cutRunes of continuation bytes = %q, want empty", got)
	}
}
