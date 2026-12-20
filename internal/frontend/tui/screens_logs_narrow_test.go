package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeEditTranscript writes a session whose one turn edits a file with long, tab-indented lines,
// the shape that ran past a narrow trace pane before its lines were cut at the pane's edge.
func writeEditTranscript(t *testing.T, home, project, sessionID string, start time.Time) string {
	t.Helper()
	ts := func(s int) string {
		return start.Add(time.Duration(s) * time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	cwd := "/src/" + project
	edit := `{"file_path":"` + cwd + `/handlers/charges.go","old_string":"func CreateCharge(w http.ResponseWriter, r *http.Request) {","new_string":"func CreateCharge(w http.ResponseWriter, r *http.Request) {\n\tkey := r.Header.Get(\"Idempotency-Key\")\n\tif prior, ok := store.Lookup(key); ok {\n\t\twriteJSON(w, prior)\n\t}"}`
	lines := []string{
		`{"type":"user","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(0) + `","message":{"role":"user","content":"Add idempotency keys to POST /charges so retries never double-charge"}}`,
		`{"type":"assistant","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(20) + `","message":{"model":"claude-opus-5-5","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Edit","input":` + edit + `}],"usage":{"input_tokens":24600,"output_tokens":9700}}}`,
		`{"type":"user","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(22) + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"Applied edit to handlers/charges.go"}]}}`,
		`{"type":"assistant","sessionId":"` + sessionID + `","cwd":"` + cwd + `","timestamp":"` + ts(140) + `","message":{"model":"claude-opus-5-5","role":"assistant","content":[{"type":"text","text":"Idempotency keys are stored for 24h; a retried request returns the original charge."}],"usage":{"input_tokens":1500,"output_tokens":400}}}`,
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

// TestScreen_LogsNarrowExpanded: a 48-column trace with a turn opened, labeled GOOD and its cost
// line on. Every line, the diff's long code lines included, stops at the edge of the screen.
func TestScreen_LogsNarrowExpanded(t *testing.T) {
	now := time.Now()
	h := newHarness(t, 48, 30)
	agents := fixtureSessions(now)
	agents[0].SessionFile = writeEditTranscript(t, h.home, "api", fixtureAPISession, fixtureTranscriptStart)
	h.refresh(agents...)
	h.settle(h.press("t"))
	h.settle(h.press("enter"))
	h.settle(h.press("a"))
	h.settle(h.press("$"))
	h.golden("logs-narrow-expanded-48x30")
}
