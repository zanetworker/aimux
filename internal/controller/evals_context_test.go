package controller

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/harness"
	"github.com/zanetworker/aimux/internal/provider"
)

// contextTranscript: turn 1 asks, turn 2's answer is corrected in turn 3, the agent answers turn 3.
const contextTranscript = `{"type":"user","promptSource":"typed","timestamp":"2026-12-19T10:00:00Z","message":{"role":"user","content":"start"}}
{"type":"assistant","timestamp":"2026-12-19T10:00:01Z","message":{"content":[{"type":"text","text":"ok"}]}}
{"type":"user","promptSource":"typed","timestamp":"2026-12-19T10:01:00Z","message":{"role":"user","content":"will there be a TUI for it?"}}
{"type":"assistant","timestamp":"2026-12-19T10:01:02Z","message":{"content":[{"type":"tool_use","id":"a","name":"Read","input":{"file_path":"/x/a.md"}},{"type":"tool_use","id":"b","name":"Grep","input":{"pattern":"tui"}}]}}
{"type":"user","timestamp":"2026-12-19T10:01:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"x"},{"type":"tool_result","tool_use_id":"b","content":"y"}]}}
{"type":"assistant","timestamp":"2026-12-19T10:01:04Z","message":{"content":[{"type":"tool_use","id":"c","name":"Read","input":{"file_path":"/x/b.md"}}]}}
{"type":"user","timestamp":"2026-12-19T10:01:05Z","message":{"content":[{"type":"tool_result","tool_use_id":"c","content":"z"}]}}
{"type":"assistant","timestamp":"2026-12-19T10:01:06Z","message":{"content":[{"type":"text","text":"## Review\nUse /review-fixes.\n\n- inside Claude Code"}]}}
{"type":"user","promptSource":"typed","timestamp":"2026-12-19T10:02:00Z","message":{"role":"user","content":"but in the tui will I see the corrections?"}}
{"type":"assistant","timestamp":"2026-12-19T10:02:03Z","message":{"content":[{"type":"text","text":"You are right, the TUI shows them."}]}}
`

func contextCorrection(turn *string) evals.Correction {
	return evals.Correction{Schema: evals.CorrectionSchema, SessionID: "0a1b2c3d-1111-2222-3333-444455556666", TurnID: turn,
		Request: "will there be a TUI", WrongResponse: evals.Excerpt{Excerpt: "Use /review-fixes."},
		Said: evals.Said{Form: evals.FormWritten, Text: "but in the tui will I see the corrections?"}, CapturedAt: time.Now()}
}

func writeContextTranscript(t *testing.T, dir, project, id, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, project), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, project, id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The context of a correction read from its transcript: what was asked and answered in the corrected turn (Markdown
// kept), the tools that turn used, counted by name in first-use order, what the owner said, and how the agent
// answered it.
func TestReadCorrectionContext(t *testing.T) {
	projects := t.TempDir()
	c := contextCorrection(ptr("2"))
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, contextTranscript)
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	got := ReadCorrectionContext(c, open)
	if !got.Found || got.Missing != "" {
		t.Fatalf("not found: %+v", got)
	}
	if got.Asked != "will there be a TUI for it?" || got.Answer != "## Review\nUse /review-fixes.\n\n- inside Claude Code" {
		t.Errorf("asked %q, answer %q", got.Asked, got.Answer)
	}
	if strings.Join(got.Tools, ", ") != "Read ×2, Grep" {
		t.Errorf("tools %q, want Read ×2, Grep", got.Tools)
	}
	if got.YouSaid != "but in the tui will I see the corrections?" || got.Then != "You are right, the TUI shows them." {
		t.Errorf("said %q, then %q", got.YouSaid, got.Then)
	}
}

// Without a turn id, without a transcript, or with a turn past the transcript's end, the stored excerpts are shown
// and the context says why.
func TestReadCorrectionContext_Fallbacks(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	for name, tc := range map[string]struct {
		turn    *string
		write   bool
		missing string
	}{
		"no turn id":   {nil, true, "migrated without a turn"},
		"no file":      {ptr("2"), false, "transcript is gone"},
		"turn too far": {ptr("9"), true, "turn 9"},
		"not a number": {ptr("x"), true, "turn x"},
	} {
		c := contextCorrection(tc.turn)
		if tc.write {
			writeContextTranscript(t, projects, "-x-aimux", c.SessionID, contextTranscript)
		} else {
			_ = os.RemoveAll(filepath.Join(projects, "-x-aimux"))
		}
		got := ReadCorrectionContext(c, open)
		if got.Found || !strings.Contains(got.Missing, tc.missing) || got.Answer != "Use /review-fixes." || got.Asked != "will there be a TUI" ||
			got.YouSaid != c.Said.Text {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// The opener finds a transcript in the harness's store first, then in aimux's archive (the projects layout), and
// refuses a session id that could name a path.
func TestTranscriptOpener(t *testing.T) {
	projects, archive := t.TempDir(), t.TempDir()
	id := "0a1b2c3d-1111-2222-3333-444455556666"
	writeContextTranscript(t, archive, "-x-old", id, "archived")
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, archive)
	r, err := open(id)
	if err != nil {
		t.Fatalf("archived transcript: %v", err)
	}
	_ = r.Close()
	writeContextTranscript(t, projects, "-x-new", id, "live")
	r, _ = open(id)
	b := make([]byte, 4)
	_, _ = r.Read(b)
	_ = r.Close()
	if string(b) != "live" {
		t.Errorf("read %q, want the store's transcript before the archive's", b)
	}
	for _, bad := range []string{"../etc/passwd", "a/b", "", "*"} {
		if _, err := open(bad); err == nil {
			t.Errorf("session id %q was opened", bad)
		}
	}
}

func ptr(s string) *string { return &s }

// The owner's correction is matched to one of the owner's own turns whose words match it; a system notification
// with the same words, or no match at all, leaves the recorded words and no follow-up.
func TestReadCorrectionContext_SaidTurn(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	c := contextCorrection(ptr("2"))
	system := strings.Replace(contextTranscript, `"promptSource":"typed","timestamp":"2026-12-19T10:02:00Z"`, `"promptSource":"system","timestamp":"2026-12-19T10:02:00Z"`, 1)
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, system)
	if got := ReadCorrectionContext(c, open); got.YouSaid != c.Said.Text || got.Then != "" {
		t.Errorf("a system message was taken for the owner's words: said %q then %q", got.YouSaid, got.Then)
	}
	c.Said.Text = "words that appear nowhere in the transcript"
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, contextTranscript)
	if got := ReadCorrectionContext(c, open); got.YouSaid != c.Said.Text || got.Then != "" || !got.Found {
		t.Errorf("no match: said %q then %q found %v; want the recorded words, no follow-up", got.YouSaid, got.Then, got.Found)
	}
}

// When the corrected answer does not hold the part the detector recorded (a tool call, say), the excerpt is kept.
func TestReadCorrectionContext_KeepsExcerpt(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	c := contextCorrection(ptr("2"))
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, contextTranscript)
	if got := ReadCorrectionContext(c, open); got.Excerpt != "" {
		t.Errorf("the answer holds the excerpt, yet it is repeated: %q", got.Excerpt)
	}
	c.WrongResponse.Excerpt = "Read: /x/b.md"
	if got := ReadCorrectionContext(c, open); got.Excerpt != "Read: /x/b.md" {
		t.Errorf("excerpt %q, want the tool call kept", got.Excerpt)
	}
}

// Two owner turns open with the same words: the one at the correction's recorded time is the correction; without a
// time that settles it, an ambiguous match keeps the recorded words.
func TestReadCorrectionContext_AmbiguousSaid(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	twice := contextTranscript + `{"type":"user","promptSource":"typed","timestamp":"2026-12-19T10:05:00Z","message":{"role":"user","content":"but in the tui will I see the corrections? and the fixes"}}
{"type":"assistant","timestamp":"2026-12-19T10:05:03Z","message":{"content":[{"type":"text","text":"The second answer."}]}}
`
	c := contextCorrection(ptr("2"))
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, twice)
	c.CapturedAt = time.Date(2026, 12, 19, 10, 5, 0, 0, time.UTC)
	if got := ReadCorrectionContext(c, open); got.Then != "The second answer." {
		t.Errorf("at 10:05 the correction is the second turn; then %q", got.Then)
	}
	c.CapturedAt = time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC) // matches neither turn's time
	if got := ReadCorrectionContext(c, open); got.YouSaid != c.Said.Text || got.Then != "" {
		t.Errorf("ambiguous: said %q then %q; want the recorded words, no follow-up", got.YouSaid, got.Then)
	}
}

type failingReader struct{ data *strings.Reader }

func (f failingReader) Read(p []byte) (int, error) {
	if f.data.Len() == 0 {
		return 0, errors.New("disk went away")
	}
	return f.data.Read(p)
}

// The edges: turn 0 is no turn; the last turn is found; a transcript that cannot be read to its end says so; the
// agent's follow-up is cut after exactly thenLimit runes.
func TestReadCorrectionContext_Edges(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	c := contextCorrection(ptr("0"))
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, contextTranscript)
	if got := ReadCorrectionContext(c, open); got.Found || !strings.Contains(got.Missing, "not a turn number") {
		t.Errorf("turn 0: %+v", got)
	}
	c.TurnID = ptr("3") // the last turn of the transcript
	if got := ReadCorrectionContext(c, open); !got.Found || got.Asked != "but in the tui will I see the corrections?" {
		t.Errorf("the last turn: %+v", got)
	}
	broken := func(string) (io.ReadCloser, error) {
		return io.NopCloser(failingReader{strings.NewReader(contextTranscript)}), nil
	}
	c.TurnID = ptr("9")
	if got := ReadCorrectionContext(c, broken); got.Found || !strings.Contains(got.Missing, "could not be read") {
		t.Errorf("a broken read past the turn: %+v", got)
	}
	for _, n := range []int{thenLimit, thenLimit + 1} {
		long := strings.Repeat("w", n)
		body := strings.Replace(contextTranscript, "You are right, the TUI shows them.", long, 1)
		writeContextTranscript(t, projects, "-x-aimux", c.SessionID, body)
		c.TurnID = ptr("2")
		got := ReadCorrectionContext(c, open)
		cut := strings.HasSuffix(got.Then, "...")
		if (n > thenLimit) != cut || (cut && len([]rune(got.Then)) != thenLimit+3) {
			t.Errorf("a follow-up of %d runes: cut %v, %d runes", n, cut, len([]rune(got.Then)))
		}
	}
}

// Turn 1 is a turn; a correction shorter than the matching prefix is still matched.
func TestReadCorrectionContext_TurnOneAndShortSaid(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	c := contextCorrection(ptr("1"))
	c.Said.Text = "will there be a TUI for it?" // turn 2's words, 27 runes
	writeContextTranscript(t, projects, "-x-aimux", c.SessionID, contextTranscript)
	got := ReadCorrectionContext(c, open)
	if !got.Found || got.Asked != "start" || got.YouSaid != "will there be a TUI for it?" || !strings.HasPrefix(got.Then, "## Review") {
		t.Errorf("turn 1, short correction: %+v", got)
	}
}

// The skills a session used up to and including the corrected turn, once each; the whole session without a turn;
// nothing when the transcript is gone.
func TestTurnSkills(t *testing.T) {
	projects := t.TempDir()
	open := TranscriptOpener([]harness.SessionStore{&provider.Claude{ProjectsDir: projects}}, t.TempDir())
	id := "0a1b2c3d-1111-2222-3333-444455556666"
	body := `{"type":"user","promptSource":"typed","message":{"content":"one"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Skill","input":{"skill":"humanizer"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}}
{"type":"user","promptSource":"typed","message":{"content":"two"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"b","name":"Skill","input":{"skill":"humanizer"}},{"type":"tool_use","id":"c","name":"Skill","input":{"skill":"crafted-code"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","content":"ok"},{"type":"tool_result","tool_use_id":"c","content":"ok"}]}}
{"type":"user","promptSource":"typed","message":{"content":"three"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"d","name":"Skill","input":{"skill":"diagram"}}]}}
`
	writeContextTranscript(t, projects, "-x-aimux", id, body)
	skills := TurnSkills(open)
	if got := strings.Join(skills(id, ptr("2")), ","); got != "humanizer,crafted-code" {
		t.Errorf("up to turn 2: %q", got)
	}
	if got := strings.Join(skills(id, ptr("1")), ","); got != "humanizer" {
		t.Errorf("up to turn 1: %q", got)
	}
	if got := strings.Join(skills(id, nil), ","); got != "humanizer,crafted-code,diagram" {
		t.Errorf("whole session: %q", got)
	}
	if got := skills("0a1b2c3d-9999-2222-3333-444455556666", ptr("1")); got != nil {
		t.Errorf("a missing transcript gave %v", got)
	}
}
