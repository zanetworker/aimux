package controller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/llm"
)

const typedSession = `{"type":"user","promptSource":"typed","cwd":"/work/aimux","message":{"content":"show me the sessions"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Here they are, as shown above."}]}}
{"type":"user","promptSource":"typed","message":{"content":"I don't see them"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Listing them now."}]}}
`

const automatedSession = `{"type":"user","promptSource":"sdk","message":{"content":"summarise this"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}
`

// detectorScript stands in for claude: it counts its calls in calls.txt beside itself and answers with one correction.
func detectorScript(t *testing.T) (*llm.Client, string) {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls.txt")
	answer := `{\"corrections\":[{\"turn\":2,\"corrected_turn\":1,\"kind\":\"error\",\"failure_type\":\"verify_before_concluding\",\"wrong_excerpt\":\"Here they are\"}]}`
	script := "#!/bin/sh\ncat >/dev/null\necho x >> " + calls + "\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"" + answer + "\"}'\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	return &llm.Client{Primary: &llm.CLI{Bin: bin, Timeout: 30 * time.Second}, Label: "detect", Record: func(cost.Usage) error { return nil }}, calls
}

func writeTranscript(t *testing.T, projects, name, body string, modified time.Time) {
	t.Helper()
	dir := filepath.Join(projects, "-work-aimux")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name+".jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, modified, modified); err != nil {
		t.Fatal(err)
	}
}

func callCount(path string) int {
	data, _ := os.ReadFile(path) // #nosec G304 -- the test's own file
	return strings.Count(string(data), "x")
}

// Finished sessions the owner typed in are read once each; an active one waits, an automated one costs no model call.
func TestDetectCorrections(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	writeTranscript(t, projects, "aaaa1111-done", typedSession, now.Add(-2*time.Hour))
	writeTranscript(t, projects, "bbbb2222-active", typedSession, now.Add(-time.Minute))
	writeTranscript(t, projects, "cccc3333-auto", automatedSession, now.Add(-3*time.Hour))
	writeTranscript(t, projects, "dddd4444-old", typedSession, now.Add(-30*24*time.Hour))
	client, calls := detectorScript(t)
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	opts := DetectOptions{ProjectsDir: projects, Store: store, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 7 * 24 * time.Hour, Limit: 10, Now: func() time.Time { return now }}

	report, err := DetectCorrections(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if report.Read != 2 || report.Added != 1 || report.Waiting != 1 || callCount(calls) != 1 {
		t.Fatalf("report %+v, model calls %d; want 2 read (one with no typed turn), 1 added, 1 still active, 1 call", report, callCount(calls))
	}
	got, _, _ := store.Corrections()
	if len(got) != 1 || got[0].SessionID != "aaaa1111-done" || got[0].Project != "aimux" || got[0].Said.Text != "I don't see them" {
		t.Fatalf("corrections %+v", got)
	}
	// Run again: nothing changed, so nothing is read and no model is called.
	if report, _ := DetectCorrections(t.Context(), opts); report.Read != 0 || callCount(calls) != 1 {
		t.Errorf("second run %+v, calls %d; want nothing read", report, callCount(calls))
	}
	// A transcript that changed since is read again; its correction is not added twice.
	writeTranscript(t, projects, "aaaa1111-done", typedSession+"\n", now.Add(-time.Hour))
	if report, _ := DetectCorrections(t.Context(), opts); report.Read != 1 || report.Added != 0 || callCount(calls) != 2 {
		t.Errorf("after a change %+v, calls %d; want one read, nothing new", report, callCount(calls))
	}
}

// The limit bounds the model calls of one run; the rest are left for the next and counted as left.
func TestDetectCorrections_Limit(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	for i, name := range []string{"s1", "s2", "s3"} {
		writeTranscript(t, projects, name, typedSession, now.Add(-time.Duration(i+1)*time.Hour))
	}
	client, calls := detectorScript(t)
	opts := DetectOptions{ProjectsDir: projects, Store: evals.Store{Dir: t.TempDir()}, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 24 * time.Hour, Limit: 2, Now: func() time.Time { return now }}
	report, err := DetectCorrections(t.Context(), opts)
	if err != nil || report.Read != 2 || report.Left != 1 || callCount(calls) != 2 {
		t.Fatalf("report %+v, err %v, calls %d; want 2 read and 1 left", report, err, callCount(calls))
	}
}

// The frontends read corrections newest first, within a window; lines that are not corrections are counted, not
// hidden.
func TestCorrections(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	store := evals.Store{Dir: t.TempDir()}
	mk := func(session string, at time.Time) evals.Correction {
		turn := "1"
		return evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
			Harness: "claude-code", Project: "aimux", CapturedAt: at, Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
			Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "no"}, Kind: evals.KindError}
	}
	if _, err := store.AppendCorrections([]evals.Correction{mk("old", now.Add(-10*24*time.Hour)), mk("a", now.Add(-2*time.Hour)), mk("b", now.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(store.Dir, "corrections.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("torn line\n")
	_ = f.Close()
	got, err := Corrections(store, 7*24*time.Hour, now)
	if err != nil || len(got.Items) != 2 || got.Items[0].SessionID != "b" || got.Items[1].SessionID != "a" || got.Unreadable != 1 {
		t.Fatalf("corrections %+v, err %v; want b then a, one unreadable line", got, err)
	}
	if all, _ := Corrections(store, 0, now); len(all.Items) != 3 {
		t.Errorf("no window: %d, want every correction", len(all.Items))
	}
}

// A window of 0 (--since all) reads every finished session, however old; a run in which every reading failed is an
// error, not a quiet success; two runs at once are refused.
func TestDetectCorrections_ReviewRound(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	writeTranscript(t, projects, "old", typedSession, now.Add(-400*24*time.Hour))
	client, calls := detectorScript(t)
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	opts := DetectOptions{ProjectsDir: projects, Store: store, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 0, Limit: 5, Now: func() time.Time { return now }}
	if report, err := DetectCorrections(t.Context(), opts); err != nil || report.Read != 1 || callCount(calls) != 1 {
		t.Fatalf("since all: %+v, %v, calls %d; want the old session read", report, err, callCount(calls))
	}

	writeTranscript(t, projects, "new", typedSession, now.Add(-time.Hour))
	broken := &llm.Client{Primary: &llm.CLI{Bin: filepath.Join(t.TempDir(), "missing"), Timeout: time.Second}, Label: "detect", Record: func(cost.Usage) error { return nil }}
	opts.Model = broken
	if report, err := DetectCorrections(t.Context(), opts); err == nil || len(report.Failures) != 1 {
		t.Errorf("every reading failed: %+v, err %v; want an error", report, err)
	}

	unlock, err := store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	opts.Model = client
	if _, err := DetectCorrections(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "another") {
		t.Errorf("a run while another holds the store: %v; want refused", err)
	}
}

// The proxy is proved again before each session's call: when it stops answering as the proxy mid-run, the run stops
// and sends nothing more.
func TestDetectCorrections_ReprovesBeforeEachSession(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	for i, name := range []string{"s1", "s2", "s3"} {
		writeTranscript(t, projects, name, typedSession, now.Add(-time.Duration(i+1)*time.Hour))
	}
	client, calls := detectorScript(t)
	checks := 0
	opts := DetectOptions{ProjectsDir: projects, Store: evals.Store{Dir: t.TempDir()}, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 24 * time.Hour, Limit: 5, Now: func() time.Time { return now },
		BeforeCall: func(context.Context) error {
			checks++
			if checks == 2 {
				return errors.New("not the model proxy")
			}
			return nil
		}}
	report, err := DetectCorrections(t.Context(), opts)
	if err == nil || !strings.Contains(err.Error(), "not the model proxy") || callCount(calls) != 1 || report.Read != 1 {
		t.Fatalf("report %+v, err %v, calls %d; want one session read, then stopped", report, err, callCount(calls))
	}
}

// The edges are inclusive where a person would expect: a transcript exactly --since old is read, one exactly --idle
// old has finished, exactly --limit sessions leave none for later, and a correction exactly at the window's edge is
// listed.
func TestDetectCorrections_Edges(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	writeTranscript(t, projects, "at-since", typedSession, now.Add(-24*time.Hour))
	writeTranscript(t, projects, "at-idle", typedSession, now.Add(-30*time.Minute))
	client, calls := detectorScript(t)
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	opts := DetectOptions{ProjectsDir: projects, Store: store, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 24 * time.Hour, Limit: 2, Now: func() time.Time { return now }}
	report, err := DetectCorrections(t.Context(), opts)
	if err != nil || report.Read != 2 || report.Waiting != 0 || report.Left != 0 || callCount(calls) != 2 {
		t.Fatalf("report %+v, err %v, calls %d; want both read, none waiting or left", report, err, callCount(calls))
	}
	// A limit of 0 from a caller other than the CLI means no limit, not "read nothing".
	writeTranscript(t, projects, "third", typedSession+"\n", now.Add(-time.Hour))
	opts.Limit = 0
	if report, err := DetectCorrections(t.Context(), opts); err != nil || report.Read != 1 || report.Left != 0 {
		t.Errorf("limit 0: %+v, %v; want the new session read", report, err)
	}
	edgeStore := evals.Store{Dir: t.TempDir()}
	turn := "1"
	edge := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey("edge", turn, 0), SessionID: "edge", TurnID: &turn,
		Harness: "claude-code", Project: "aimux", CapturedAt: now.Add(-7 * 24 * time.Hour), Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
		Request: "r", Said: evals.Said{Form: evals.FormWritten, Text: "no"}, Kind: evals.KindError}
	if _, err := edgeStore.AppendCorrections([]evals.Correction{edge}); err != nil {
		t.Fatal(err)
	}
	if got, err := Corrections(edgeStore, 7*24*time.Hour, now); err != nil || len(got.Items) != 1 {
		t.Errorf("a correction exactly 7 days old in a 7-day window: %+v, %v; want it listed", got, err)
	}
}

// A correction already held from another detector (a migrated one, under its own key) is not recorded again: same
// session, same words.
func TestDetectCorrections_SkipsWhatIsHeld(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	writeTranscript(t, projects, "aaaa1111-done", typedSession, now.Add(-2*time.Hour))
	client, _ := detectorScript(t)
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	legacy := evals.LegacyKey("aaaa1111-done", "show me the sessions", "I don't see them")
	held := evals.Correction{Schema: evals.CorrectionSchema, CaseKey: legacy, LegacyKey: &legacy, SessionID: "aaaa1111-done",
		Harness: "claude-code", Project: "aimux", CapturedAt: now.Add(-3 * time.Hour), Detector: evals.Detector{Model: "cl", PromptVersion: "cl"},
		Request: "show me the sessions", Said: evals.Said{Form: evals.FormWritten, Text: "I  don't see them"}, Kind: evals.KindError}
	if _, err := store.AppendCorrections([]evals.Correction{held}); err != nil {
		t.Fatal(err)
	}
	opts := DetectOptions{ProjectsDir: projects, Store: store, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 7 * 24 * time.Hour, Limit: 5, Now: func() time.Time { return now }}
	report, err := DetectCorrections(t.Context(), opts)
	if err != nil || report.Read != 1 || report.Found != 1 || report.Added != 0 {
		t.Errorf("report %+v, %v; want found 1, added 0 (already held)", report, err)
	}
	all, _, _ := store.Corrections()
	if len(all) != 1 {
		t.Errorf("%d corrections; want the held one only", len(all))
	}
}

// Two findings from the same message of yours (an error and a preference) are both kept: the words check is against
// what the store already held, not between findings of the same reading.
func TestDetectCorrections_KeepsTwoFindingsOfOneMessage(t *testing.T) {
	now := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	projects := t.TempDir()
	writeTranscript(t, projects, "aaaa1111-done", typedSession, now.Add(-2*time.Hour))
	dir := t.TempDir()
	answer := `{\"corrections\":[{\"turn\":2,\"corrected_turn\":1,\"kind\":\"error\",\"failure_type\":null},{\"turn\":2,\"corrected_turn\":1,\"kind\":\"preference\",\"failure_type\":null}]}`
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"" + answer + "\"}'\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	client := &llm.Client{Primary: &llm.CLI{Bin: bin, Timeout: 30 * time.Second}, Label: "detect", Record: func(cost.Usage) error { return nil }}
	store := evals.Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	report, err := DetectCorrections(t.Context(), DetectOptions{ProjectsDir: projects, Store: store, Model: client, ModelName: "sonnet",
		IdleFor: 30 * time.Minute, Since: 7 * 24 * time.Hour, Limit: 5, Now: func() time.Time { return now }})
	if err != nil || report.Found != 2 || report.Added != 2 {
		t.Errorf("report %+v, %v; want both findings added", report, err)
	}
}
