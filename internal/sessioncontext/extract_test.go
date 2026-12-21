package sessioncontext

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/provider"
)

// transcript writes a Claude Code transcript in its real JSONL shape and
// returns its path. Each call to the builder methods appends entries.
type transcript struct {
	t     *testing.T
	lines []string
	at    time.Time
	extra map[string]any // fields every entry carries (cwd, sessionId, entrypoint)
}

func newTranscript(t *testing.T) *transcript {
	return &transcript{t: t, at: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
}

func (tr *transcript) add(v map[string]any) {
	tr.at = tr.at.Add(time.Second)
	v["timestamp"] = tr.at.Format(time.RFC3339Nano)
	for k, x := range tr.extra {
		v[k] = x
	}
	b, err := json.Marshal(v)
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.lines = append(tr.lines, string(b))
}

func (tr *transcript) user(text string) *transcript {
	tr.add(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
	return tr
}

func (tr *transcript) meta(text string) *transcript {
	tr.add(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"role": "user", "content": text}})
	return tr
}

// tool is an assistant tool call and its result.
func (tr *transcript) tool(name string, input map[string]any, result string) *transcript {
	tr.add(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "model": "claude-sonnet-5",
		"content": []any{map[string]any{"type": "tool_use", "id": "tu-" + name, "name": name, "input": input}}}})
	tr.add(map[string]any{"type": "user", "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tu-" + name, "content": result}}}})
	return tr
}

func (tr *transcript) reply(text, thinking string) *transcript {
	content := []any{}
	if thinking != "" {
		content = append(content, map[string]any{"type": "thinking", "thinking": thinking})
	}
	content = append(content, map[string]any{"type": "text", "text": text})
	tr.add(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "model": "claude-sonnet-5", "content": content}})
	return tr
}

func (tr *transcript) write() string {
	p := filepath.Join(tr.t.TempDir(), "s1.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(tr.lines, "\n")+"\n"), 0o600); err != nil {
		tr.t.Fatal(err)
	}
	return p
}

var claudeTail = &provider.Claude{}

func extractOf(t *testing.T, s history.Session) (string, error) {
	t.Helper()
	return Extract(claudeTail, s, NewScanner(nil))
}

func TestExtract_LastThreeExchangesWithoutToolsReasoningOrSystem(t *testing.T) {
	tr := newTranscript(t)
	for i := 1; i <= 5; i++ {
		tr.user(fmt.Sprintf("question %d", i))
		tr.tool("Bash", map[string]any{"command": fmt.Sprintf("SHELL-MARKER-%d rm -rf x", i)}, fmt.Sprintf("TOOL-OUTPUT-MARKER-%d", i))
		tr.tool("Edit", map[string]any{"file_path": "/w/a.go", "old_string": "OLD-MARKER", "new_string": "NEW-MARKER"}, "ok")
		tr.reply(fmt.Sprintf("answer %d", i), fmt.Sprintf("REASONING-MARKER-%d", i))
	}
	tr.meta("<system-reminder>SYSTEM-MARKER</system-reminder>")
	tr.user("<command-name>/clear</command-name>")
	s := history.Session{ID: "s1", Provider: "claude", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if err != nil {
		t.Fatal(err)
	}
	for i := 3; i <= 5; i++ {
		for _, w := range []string{fmt.Sprintf("question %d", i), fmt.Sprintf("answer %d", i)} {
			if !strings.Contains(got, w) {
				t.Errorf("missing %q in\n%s", w, got)
			}
		}
	}
	for _, bad := range []string{"question 2", "answer 2", "SHELL-MARKER", "TOOL-OUTPUT-MARKER", "OLD-MARKER", "NEW-MARKER", "REASONING-MARKER", "SYSTEM-MARKER", "/clear", "/w/a.go"} {
		if strings.Contains(got, bad) {
			t.Errorf("context holds %q:\n%s", bad, got)
		}
	}
	if i3, i4, i5 := strings.Index(got, "question 3"), strings.Index(got, "question 4"), strings.Index(got, "question 5"); i3 >= i4 || i4 >= i5 {
		t.Errorf("exchanges not oldest first:\n%s", got)
	}
}

func TestExtract_SkipsAnUnansweredLastTurn(t *testing.T) {
	tr := newTranscript(t)
	tr.user("done one").reply("yes", "")
	tr.user("still working on this")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, _ := extractOf(t, s)
	if strings.Contains(got, "still working") || !strings.Contains(got, "done one") {
		t.Fatalf("context:\n%s", got)
	}
}

func TestExtract_BudgetCapsAndMarksOmissions(t *testing.T) {
	tr := newTranscript(t)
	for i := 0; i < 3; i++ {
		tr.user(strings.Repeat("ask ", 3000)).reply(strings.Repeat("reply ", 5000), "")
	}
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if tokens(got) > maxTokens {
		t.Fatalf("context is %d tokens, over %d", tokens(got), maxTokens)
	}
	if len(got) > maxBytes {
		t.Fatalf("context is %d bytes, over %d", len(got), maxBytes)
	}
	if !strings.Contains(got, omitted) {
		t.Fatalf("no omission marker in a cut context")
	}
	// Multi-byte text is held to the byte cap too.
	tr = newTranscript(t)
	tr.user(strings.Repeat("質問", 4000)).reply(strings.Repeat("回答", 8000), "")
	s = history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, _ = extractOf(t, s)
	if len(got) > maxBytes {
		t.Fatalf("multi-byte context is %d bytes, over %d", len(got), maxBytes)
	}
}

func TestExtract_BlocksSecretsBeforeAndAfterTruncation(t *testing.T) {
	// A key far past the cut is still found: the scan runs before truncation.
	tr := newTranscript(t)
	tr.user("q").reply(strings.Repeat("filler ", 4000)+fakeAnthropicKey, "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	_, err := extractOf(t, s)
	assertBlocked(t, err, fakeAnthropicKey)

	// What only shows once the parts are put together is found by the
	// scan after assembly.
	tr = newTranscript(t)
	tr.user("SPLIT-A").reply("SPLIT-B", "")
	s = history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	_, err = Extract(claudeTail, s, pairScanner{})
	if e, ok := errcode.Of(err); !ok || e.Code != errcode.AttachmentBlocked {
		t.Fatalf("err = %v, want attachment_blocked from the assembled text", err)
	}
}

// pairScanner flags text holding both halves of a split secret.
type pairScanner struct{}

func (pairScanner) Scan(s string) (string, error) {
	if strings.Contains(s, "SPLIT-A") && strings.Contains(s, "SPLIT-B") {
		return "a split secret", nil
	}
	return "", nil
}

func TestExtract_ScannerFailureBlocks(t *testing.T) {
	tr := newTranscript(t)
	tr.user("q").reply("a", "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	_, err := Extract(claudeTail, s, failingScanner{})
	e, ok := errcode.Of(err)
	if !ok || e.Code != errcode.AttachmentBlocked {
		t.Fatalf("err = %v, want attachment_blocked", err)
	}
}

func TestExtract_UnreadableTranscriptFails(t *testing.T) {
	s := history.Session{ID: "s1", FilePath: filepath.Join(t.TempDir(), "gone.jsonl")}
	_, err := extractOf(t, s)
	e, ok := errcode.Of(err)
	if !ok || e.Code != errcode.AttachmentFailed {
		t.Fatalf("err = %v, want attachment_failed", err)
	}
	if strings.Contains(e.Message, s.FilePath) {
		t.Fatalf("message names the path: %q", e.Message)
	}
}

func TestExtract_NothingToShareFails(t *testing.T) {
	tr := newTranscript(t)
	tr.user("unanswered")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	_, err := extractOf(t, s)
	if e, ok := errcode.Of(err); !ok || e.Code != errcode.AttachmentFailed {
		t.Fatalf("err = %v, want attachment_failed", err)
	}
}

func assertBlocked(t *testing.T, err error, secret string) {
	t.Helper()
	e, ok := errcode.Of(err)
	if !ok || e.Code != errcode.AttachmentBlocked {
		t.Fatalf("err = %v, want attachment_blocked", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error repeats the secret: %v", err)
	}
}

type failingScanner struct{}

func (failingScanner) Scan(string) (string, error) { return "", errors.New("scanner broke") }
