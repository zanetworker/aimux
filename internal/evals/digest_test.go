package evals

import (
	"errors"
	"strings"
	"testing"
)

// transcript is a Claude Code transcript of the shapes a real one holds, with neutral content.
const transcript = `{"type":"user","promptSource":"typed","timestamp":"2026-12-19T10:00:00Z","message":{"role":"user","content":"show me the sessions"}}
{"type":"assistant","timestamp":"2026-12-19T10:00:05Z","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls sessions"}}]}}
{"type":"user","timestamp":"2026-12-19T10:00:06Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a b c"}]}}
{"type":"assistant","timestamp":"2026-12-19T10:00:08Z","message":{"content":[{"type":"text","text":"Here they are, as shown above."}]}}
{"type":"user","isMeta":true,"timestamp":"2026-12-19T10:00:09Z","message":{"content":[{"type":"text","text":"<system-reminder>meta</system-reminder>"}]}}
{"type":"user","promptSource":"typed","timestamp":"2026-12-19T10:01:00Z","message":{"role":"user","content":"I don't see them"}}
{"type":"assistant","isSidechain":true,"timestamp":"2026-12-19T10:01:01Z","message":{"content":[{"type":"text","text":"a subagent's own words"}]}}
{"type":"assistant","timestamp":"2026-12-19T10:01:05Z","message":{"content":[{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"/x/notes.md"}}]}}
{"type":"user","timestamp":"2026-12-19T10:01:06Z","message":{"content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":"no such file"}]}}
{"type":"assistant","timestamp":"2026-12-19T10:01:09Z","message":{"content":[{"type":"text","text":"Sorry, listing them in the reply now."}]}}
{"type":"user","promptSource":"system","timestamp":"2026-12-19T10:02:00Z","message":{"role":"user","content":"<task-notification>done</task-notification>"}}
{"type":"assistant","timestamp":"2026-12-19T10:02:03Z","message":{"content":[{"type":"text","text":"The task finished."}]}}
not json at all`

// A turn begins at each user message that holds no tool result, numbered from 1 as the model proxy numbers them;
// meta entries and a subagent's entries are not part of the main conversation; system-sourced prompts count as
// turns (the proxy counts them) but are not the owner's words.
func TestDigestTurns(t *testing.T) {
	turns := DigestTurns(strings.NewReader(transcript))
	if len(turns) != 3 {
		t.Fatalf("%d turns, want 3: %+v", len(turns), turns)
	}
	one, two, three := turns[0], turns[1], turns[2]
	if one.N != 1 || !one.Owner || one.User != "show me the sessions" || len(one.Tools) != 1 || one.Tools[0] != "Bash: ls sessions" ||
		len(one.Replies) != 1 || one.Replies[0] != "Here they are, as shown above." {
		t.Errorf("turn 1: %+v", one)
	}
	if two.N != 2 || !two.Owner || two.User != "I don't see them" || len(two.Errors) != 1 || two.Errors[0] != "Read: no such file" ||
		len(two.Replies) != 1 || strings.Contains(strings.Join(two.Replies, " "), "subagent") {
		t.Errorf("turn 2: %+v", two)
	}
	if three.N != 3 || three.Owner || three.At.IsZero() {
		t.Errorf("turn 3 (a task notification): %+v", three)
	}
	if len(DigestTurns(strings.NewReader(""))) != 0 {
		t.Error("an empty transcript has turns")
	}
}

// Long text is clipped, line breaks folded, and secrets replaced before anything leaves the machine.
func TestDigest_ClipsAndRedacts(t *testing.T) {
	long := strings.Repeat("x", 5000)
	// Token-shaped strings are built here, so the source holds none for a secret scanner to find.
	fakeAnthropic := "sk-" + "ant-api03-" + strings.Repeat("a", 36)
	fakeGitHub := "gh" + "p_" + strings.Repeat("b", 36)
	src := `{"type":"user","promptSource":"typed","message":{"content":"use ` + fakeAnthropic + ` and ` + fakeGitHub + ` then ` + long + `"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"line one\nline two Bearer abcdefghijklmnopqrstuvwxyz012345"}]}}`
	turns := DigestTurns(strings.NewReader(src))
	if len(turns) != 1 {
		t.Fatalf("%d turns", len(turns))
	}
	u, r := turns[0].User, turns[0].Replies[0]
	if len([]rune(u)) > userLimit+3 || strings.Contains(u, fakeAnthropic) || strings.Contains(u, fakeGitHub) || !strings.Contains(u, "[redacted]") {
		t.Errorf("user text not clipped or redacted: %d runes, %q", len([]rune(u)), u[:80])
	}
	if strings.Contains(r, "\n") || strings.Contains(r, "abcdefghijklmnopqrstuvwxyz012345") {
		t.Errorf("reply %q", r)
	}
}

// The digest a model reads: one block per turn, the owner's words marked, within a character budget that keeps the
// first and the latest turns when it must drop some.
func TestRenderDigest(t *testing.T) {
	turns := DigestTurns(strings.NewReader(transcript))
	out := RenderDigest(turns, 100000)
	for _, want := range []string{"## turn 1", "OWNER: show me the sessions", "TOOL Bash: ls sessions", "AGENT: Here they are",
		"## turn 2", "ERROR Read: no such file", "## turn 3", "SYSTEM: <task-notification>"} {
		if !strings.Contains(out, want) {
			t.Errorf("digest lacks %q:\n%s", want, out)
		}
	}
	small := RenderDigest(turns, 200)
	if !strings.Contains(small, "## turn 1") || !strings.Contains(small, "## turn 3") || strings.Contains(small, "## turn 2") ||
		!strings.Contains(small, "turns left out") {
		t.Errorf("over budget, want turn 1, a gap note and the latest turn:\n%s", small)
	}
}

// Fine-grained GitHub tokens and the model proxy's key (64 hex digits, also inside a /k/<key> address) are redacted;
// a commit hash (40 hex digits) is left as it is, since it identifies work and opens nothing.
func TestRedact_MoreShapes(t *testing.T) {
	pat := "github" + "_pat_" + strings.Repeat("Ab1_", 20)
	proxyKey := strings.Repeat("0a1b2c3d", 8)
	commit := strings.Repeat("abcd1234", 5)
	got := redact("token " + pat + " url http://127.0.0.1:7385/k/" + proxyKey + "/v1 commit " + commit)
	if strings.Contains(got, pat) || strings.Contains(got, proxyKey) || !strings.Contains(got, commit) {
		t.Errorf("redact = %q", got)
	}
}

// A message the owner queued while the agent worked is his own words too.
func TestDigest_QueuedIsTheOwners(t *testing.T) {
	turns, err := DigestTurnsErr(strings.NewReader(`{"type":"user","promptSource":"queued","message":{"content":"stop, that is the wrong file"}}`))
	if err != nil || len(turns) != 1 || !turns[0].Owner {
		t.Fatalf("queued: %+v, %v", turns, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk went away") }

// A transcript that cannot be read to its end is an error, so the session is not marked read on half of it.
func TestDigest_ReadErrorIsReturned(t *testing.T) {
	if _, err := DigestTurnsErr(failingReader{}); err == nil || !strings.Contains(err.Error(), "disk went away") {
		t.Fatalf("err %v; want the read error", err)
	}
}

// Whatever its shape, the key in a /k/<key> proxy address is redacted (an older or hand-set key is not 64 hex).
func TestRedact_ProxyAddressKeyOfAnyShape(t *testing.T) {
	got := redact("ANTHROPIC_BASE_URL=http://127.0.0.1:7385/k/Short-Key_1/v1 and http://localhost:7385/k/abc")
	if strings.Contains(got, "Short-Key_1") || strings.Contains(got, "/k/abc") || !strings.Contains(got, "/k/[redacted]/v1") {
		t.Errorf("redact = %q", got)
	}
}

// The reading turns are the detector's turns (the same numbers) kept for a person to read: line breaks kept, much
// longer text before it is cut, and secrets still replaced.
func TestReadingTurns(t *testing.T) {
	turns, err := ReadingTurns(strings.NewReader(transcript))
	if err != nil || len(turns) != 3 || turns[1].N != 2 || turns[1].User != "I don't see them" {
		t.Fatalf("turns %+v, err %v", turns, err)
	}
	long := strings.Repeat("y", 5000)
	fake := "gh" + "p_" + strings.Repeat("b", 36)
	src := `{"type":"user","promptSource":"typed","message":{"content":"q"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"## Heading\nline one\n\n- item ` + fake + `\n` + long + `"}]}}`
	turns, _ = ReadingTurns(strings.NewReader(src))
	r := turns[0].Replies[0]
	if !strings.HasPrefix(r, "## Heading\nline one\n\n- item ") || !strings.Contains(r, long) {
		t.Errorf("reply lost its lines or was cut: %q", r[:60])
	}
	if strings.Contains(r, fake) || !strings.Contains(r, "[redacted]") {
		t.Error("a secret was kept")
	}
	huge := strings.Repeat("z", readingReply+500)
	turns, _ = ReadingTurns(strings.NewReader(`{"type":"user","promptSource":"typed","message":{"content":"q"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"` + huge + `"}]}}`))
	if n := len([]rune(turns[0].Replies[0])); n != readingReply+3 {
		t.Errorf("a reply past the reading limit is %d runes, want %d (cut, with ...)", n, readingReply+3)
	}
	// The detector's digest is unchanged: still folded and clipped.
	if d := DigestTurns(strings.NewReader(src)); strings.Contains(d[0].Replies[0], "\n") {
		t.Error("the detector's digest now keeps line breaks")
	}
}

// A reading reply of exactly the limit is kept whole.
func TestReadingTurns_AtTheLimit(t *testing.T) {
	exact := strings.Repeat("z", readingReply)
	turns, _ := ReadingTurns(strings.NewReader(`{"type":"user","promptSource":"typed","message":{"content":"q"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"` + exact + `"}]}}`))
	if turns[0].Replies[0] != exact {
		t.Errorf("a reply of exactly %d runes was cut to %d", readingReply, len([]rune(turns[0].Replies[0])))
	}
}

// Each turn records the skills its Skill calls loaded, once each, in order.
func TestDigest_Skills(t *testing.T) {
	src := `{"type":"user","promptSource":"typed","message":{"content":"write the post"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Skill","input":{"skill":"writing-tools:humanizer"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}}
{"type":"user","promptSource":"typed","message":{"content":"now the code"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"b","name":"Skill","input":{"skill":"crafted-code"}},{"type":"tool_use","id":"c","name":"Read","input":{"file_path":"/x"}},{"type":"tool_use","id":"d","name":"Skill","input":{"skill":"crafted-code"}}]}}`
	turns := DigestTurns(strings.NewReader(src))
	if len(turns) != 2 || strings.Join(turns[0].Skills, ",") != "writing-tools:humanizer" || strings.Join(turns[1].Skills, ",") != "crafted-code" {
		t.Errorf("skills: %+v / %+v", turns[0].Skills, turns[1].Skills)
	}
}
