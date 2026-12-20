package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/zanetworker/aimux/internal/controller"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/modelproxy"
)

func someCorrection(session string, at time.Time) evals.Correction {
	turn := "3"
	ft := "invisible_output"
	return evals.Correction{Schema: evals.CorrectionSchema, CaseKey: evals.CaseKey(session, turn, 0), SessionID: session, TurnID: &turn,
		Harness: "claude-code", Project: "research", CapturedAt: at, Detector: evals.Detector{Model: "sonnet", PromptVersion: "detect/1"},
		Request: "show me", Said: evals.Said{Form: evals.FormWritten, Text: "I don't see the ten sessions as short phase timelines at all"},
		Kind: evals.KindError, FailureType: &ft}
}

// The table says when, which project, which type, and what the owner said; preferences say so, and the words are cut
// to fit a line. JSON is the controller's list as it is.
func TestWriteCorrections(t *testing.T) {
	at := time.Date(2026, 12, 19, 14, 10, 0, 0, time.Local)
	pref := someCorrection("s2", at.Add(-time.Hour))
	pref.Kind, pref.FailureType, pref.Said.Text = evals.KindPreference, nil, "use paper diagrams"
	list := controller.CorrectionList{Items: []evals.Correction{someCorrection("s1", at), pref}, Unreadable: 1}
	var out bytes.Buffer
	if err := writeCorrections(&out, list, false); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"WHEN", "PROJECT", "TYPE", "WHAT YOU SAID", "Dec 19 14:10", "research", "invisible_output",
		"(preference)", "use paper diagrams", "1 line of the file could not be read"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	var buf bytes.Buffer
	if err := writeCorrections(&buf, list, true); err != nil {
		t.Fatal(err)
	}
	var back controller.CorrectionList
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil || len(back.Items) != 2 || back.Unreadable != 1 {
		t.Fatalf("json %s: %v", buf.String(), err)
	}
	var empty bytes.Buffer
	_ = writeCorrections(&empty, controller.CorrectionList{}, false)
	if !strings.Contains(empty.String(), "No corrections") {
		t.Errorf("empty: %q", empty.String())
	}
}

// Detection sends transcripts only to a listener that proves it is the model proxy (it signs the nonce with the
// proxy key), serves Claude models (its Anthropic engine is on) and writes its ledger, so every call is metered.
func TestDetectProxyCheck(t *testing.T) {
	const secret, nonce, port = "a-proxy-key", "a-nonce", 7385
	ok := modelproxy.Liveness{Service: modelproxy.LivenessService, Proof: modelproxy.LivenessProof(secret, nonce, port), Engines: []string{"codex", "anthropic"}}
	if err := detectProxyCheck(ok, secret, nonce, port); err != nil {
		t.Fatalf("the proxy: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*modelproxy.Liveness)
		says   string
	}{
		"another program":   {func(l *modelproxy.Liveness) { l.Service = "something" }, "not the model proxy"},
		"a wrong signature": {func(l *modelproxy.Liveness) { l.Proof = "forged" }, "not the model proxy"},
		"no Anthropic":      {func(l *modelproxy.Liveness) { l.Engines = []string{"codex"} }, "Anthropic engine"},
		"ledger off":        {func(l *modelproxy.Liveness) { l.LedgerOff = true }, "ledger"},
	} {
		live := ok
		live.Engines = append([]string(nil), ok.Engines...)
		c.change(&live)
		if err := detectProxyCheck(live, secret, nonce, port); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want refused (%s)", name, err, c.says)
		}
	}
}

// The list's edges: no table with no corrections, no unreadable line when every line read, words of exactly 70
// characters kept whole and of 71 cut to 70 with an ellipsis.
func TestWriteCorrections_Edges(t *testing.T) {
	var empty strings.Builder
	if err := writeCorrections(&empty, controller.CorrectionList{}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(empty.String(), "WHEN") || strings.Contains(empty.String(), "could not be read") {
		t.Errorf("empty list:\n%s", empty.String())
	}
	exact, long := strings.Repeat("a", 70), strings.Repeat("b", 71)
	c1, c2 := someCorrection("s1", time.Now()), someCorrection("s2", time.Now())
	c1.Said.Text, c2.Said.Text = exact, long
	var b strings.Builder
	if err := writeCorrections(&b, controller.CorrectionList{Items: []evals.Correction{c1, c2}}, false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, exact+"\n") || strings.Contains(out, long) || !strings.Contains(out, strings.Repeat("b", 69)+"…") ||
		strings.Contains(out, "could not be read") {
		t.Errorf("edges:\n%s", out)
	}
}

// The flags are checked before anything is read or sent: a limit below 1, a window or idle time that is not one.
// This calls the check, never the command: a test that ran the command would, if a check broke, run a real
// detection over the owner's sessions with the owner's proxy key.
func TestDetectFlags(t *testing.T) {
	for _, c := range []struct {
		since, idle string
		limit       int
		says        string
	}{
		{"7d", "30m", 0, "--limit 0"},
		{"soon", "30m", 5, "soon"},
		{"7d", "tomorrow", 5, "--idle"},
	} {
		if _, _, err := detectFlags(c.since, c.idle, c.limit); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v: %v; want refused naming %q", c, err, c.says)
		}
	}
	window, idle, err := detectFlags("all", "30m", 1) // exactly 1 is allowed
	if err != nil || window != 0 || idle != 30*time.Minute {
		t.Errorf("all, 30m, 1: %v %v %v", window, idle, err)
	}
}

// The System screens read the last week's corrections through readCorrections (the System reader's own call),
// tested alone: the full SystemReader reads the real proxy key and config, which no test may touch.
func TestReadCorrections_LastWeek(t *testing.T) {
	home := t.TempDir()
	store := evals.Store{Dir: evals.DefaultStoreDir(home)}
	if _, err := store.AppendCorrections([]evals.Correction{someCorrection("s1", time.Now().Add(-time.Hour)),
		someCorrection("s2", time.Now().Add(-30*24*time.Hour))}); err != nil {
		t.Fatal(err)
	}
	got, err := readCorrections(t.Context(), home, systemFindingsWindow, time.Now())
	if err != nil || len(got.Items) != 1 || got.Items[0].SessionID != "s1" {
		t.Fatalf("corrections %+v, err %v; want the one from the last week", got, err)
	}
}

// The dashboard's corrections come from the same store the CLI reads, through the same controller function.
func TestCorrectionsReader(t *testing.T) {
	home := t.TempDir()
	if _, err := (evals.Store{Dir: evals.DefaultStoreDir(home)}).AppendCorrections([]evals.Correction{someCorrection("s1", time.Now().Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	got, err := CorrectionsReader(home)(t.Context(), 24*time.Hour)
	if err != nil || len(got.Items) != 1 || got.Items[0].SessionID != "s1" {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

// With no known home, nothing is read from a relative .aimux in the working folder.
func TestCorrectionsReaders_NoHome(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	if _, err := (evals.Store{Dir: evals.DefaultStoreDir("")}).AppendCorrections([]evals.Correction{someCorrection("local", time.Now())}); err != nil {
		t.Fatal(err)
	}
	if got, err := CorrectionsReader("")(t.Context(), 0); err == nil || len(got.Items) != 0 {
		t.Errorf("dashboard reader with no home: %+v, %v; want an error and nothing read", got, err)
	}
	if got, err := readCorrections(t.Context(), "", 0, time.Now()); err == nil || len(got.Items) != 0 {
		t.Errorf("System screens with no home: %+v, %v", got, err)
	}
}

// The table prints no terminal control sequence a recorded correction may hold; --json keeps the record as it is.
func TestWriteCorrections_Plain(t *testing.T) {
	c := someCorrection("s1", time.Now())
	c.Project, c.Said.Text = "pro\x1b]0;x\aject", "said \x1b[31mthis\x07"
	var b strings.Builder
	if err := writeCorrections(&b, controller.CorrectionList{Items: []evals.Correction{c}}, false); err != nil {
		t.Fatal(err)
	}
	controls := strings.ContainsFunc(strings.ReplaceAll(b.String(), "\n", ""), unicode.IsControl)
	if out := b.String(); controls || !strings.Contains(out, "this") || !strings.Contains(out, "ject") {
		t.Errorf("table: %q", out)
	}
	var j strings.Builder
	if err := writeCorrections(&j, controller.CorrectionList{Items: []evals.Correction{c}}, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(j.String(), `\u001b[31m`) {
		t.Errorf("--json changed the record: %s", j.String())
	}
}

// A store that stalls (here a named pipe no one writes) costs the corrections, not the caller's deadline; a normal
// read still returns its corrections.
func TestReadCorrections_HonoursTheDeadline(t *testing.T) {
	home := t.TempDir()
	dir := evals.DefaultStoreDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "corrections.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := CorrectionsReader(home)(ctx, 0)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("a stalled store: err %v after %v; want an error at the deadline", err, time.Since(start))
	}
	// Unblock the pipe so its reader ends.
	if w, err := os.OpenFile(filepath.Join(dir, "corrections.jsonl"), os.O_WRONLY, 0); err == nil { // #nosec G304 -- the test's own pipe
		_ = w.Close()
	}
	ok := t.TempDir()
	if _, err := (evals.Store{Dir: evals.DefaultStoreDir(ok)}).AppendCorrections([]evals.Correction{someCorrection("s1", time.Now())}); err != nil {
		t.Fatal(err)
	}
	if got, err := CorrectionsReader(ok)(t.Context(), 0); err != nil || len(got.Items) != 1 {
		t.Errorf("a normal read: %+v, %v", got, err)
	}
}

// The review loop: y keeps, x drops, t then a number retypes to that listed type, q stops; what it prints holds no
// terminal control character. It is driven as a function over a temp store, never through the command.
func TestReviewLoop(t *testing.T) {
	store := evals.Store{Dir: evals.DefaultStoreDir(t.TempDir())}
	now := time.Now()
	cs := []evals.Correction{someCorrection("s1", now.Add(-3*time.Hour)), someCorrection("s2", now.Add(-2*time.Hour)),
		someCorrection("s3", now.Add(-time.Hour)), someCorrection("s4", now.Add(-time.Minute))}
	cs[0].Said.Text = "said \x1b[31mthis\x07"
	if _, err := store.AppendCorrections(cs); err != nil {
		t.Fatal(err)
	}
	types := evals.FailureTypes{Schema: evals.FailureTypesSchema, Version: 1, Types: []evals.FailureType{
		{ID: "verify_before_concluding", Description: "d"}, {ID: "scope_to_what_was_given", Description: "d"}}}
	list := controller.CorrectionList{Items: cs}
	var out strings.Builder
	if err := reviewLoop(strings.NewReader("y\nx\nt\n2\nq\n"), &out, store, list, types, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	reviews, _, _ := store.Reviews()
	latest := evals.LatestReviews(reviews)
	if latest[cs[0].CaseKey].Verdict != evals.VerdictKeep || latest[cs[1].CaseKey].Verdict != evals.VerdictDrop {
		t.Errorf("verdicts %+v", latest)
	}
	if r := latest[cs[2].CaseKey]; r.FailureType == nil || *r.FailureType != "scope_to_what_was_given" {
		t.Errorf("retype %+v; want the second listed type", r)
	}
	if _, ok := latest[cs[3].CaseKey]; ok {
		t.Error("q did not stop before the fourth")
	}
	if strings.ContainsFunc(strings.ReplaceAll(out.String(), "\n", ""), unicode.IsControl) || !strings.Contains(out.String(), "this") {
		t.Errorf("output not plain or lost the words:\n%q", out.String())
	}
}

// aimux evals types prints the store's own list, plain.
func TestWriteTypes(t *testing.T) {
	types := evals.FailureTypes{Schema: evals.FailureTypesSchema, Version: 1, Types: []evals.FailureType{
		{ID: "verify_before_concluding", Description: "declares \x1b[2Jwithout checking"}}}
	var b strings.Builder
	if err := writeTypes(&b, types); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "verify_before_concluding") || strings.ContainsFunc(strings.ReplaceAll(out, "\n", ""), unicode.IsControl) {
		t.Errorf("types: %q", out)
	}
	var empty strings.Builder
	_ = writeTypes(&empty, evals.FailureTypes{})
	if !strings.Contains(empty.String(), "No failure types") {
		t.Errorf("empty: %q", empty.String())
	}
}

type failingInput struct{}

func (failingInput) Read([]byte) (int, error) { return 0, errors.New("terminal went away") }

// The loop's edges: the header counts from 1 and shows a preference as such; unreadable lines are said before
// anything is asked; with no types, t says so instead of asking; a number one past the list is refused; a read
// error is returned, not taken for the end; --json is refused for an interactive command.
func TestReviewLoop_Edges(t *testing.T) {
	store := evals.Store{Dir: evals.DefaultStoreDir(t.TempDir())}
	now := time.Now()
	c := someCorrection("s1", now)
	c.Kind = evals.KindPreference
	if _, err := store.AppendCorrections([]evals.Correction{c}); err != nil {
		t.Fatal(err)
	}
	list := controller.CorrectionList{Items: []evals.Correction{c}, Unreadable: 2}
	var out strings.Builder
	if err := reviewLoop(strings.NewReader("t\nq\n"), &out, store, list, evals.FailureTypes{}, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2 lines could not be read", "1 of 1", "(preference)", "No failure types yet"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "type number") {
		t.Error("asked for a number with no types")
	}
	types := evals.FailureTypes{Schema: evals.FailureTypesSchema, Version: 1, Types: []evals.FailureType{{ID: "a_type"}, {ID: "b_type"}}}
	var two strings.Builder
	if err := reviewLoop(strings.NewReader("t\n3\n"), &two, store, controller.CorrectionList{Items: []evals.Correction{c}}, types, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(two.String(), "  1 a_type") || !strings.Contains(two.String(), "  2 b_type") || !strings.Contains(two.String(), "not a listed type") {
		t.Errorf("numbering or bound:\n%s", two.String())
	}
	if r, _, _ := store.Reviews(); len(r) != 0 {
		t.Errorf("a refused number recorded %+v", r)
	}
	if err := reviewLoop(failingInput{}, io.Discard, store, controller.CorrectionList{Items: []evals.Correction{c}}, types, func() time.Time { return now }); err == nil || !strings.Contains(err.Error(), "went away") {
		t.Errorf("read error: %v", err)
	}
	if err := reviewFlags(true); err == nil {
		t.Error("--json accepted for review")
	}
	if err := reviewFlags(false); err != nil {
		t.Error(err)
	}
}

// The patterns table: one row per pattern with its counts, a 13-character week strip, the newest, and its fix line
// ("none" when it has none, "applied · N since" for the latest); plain text; --json is the report.
func TestWritePatterns(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var weeks [controller.PatternWeeks]int
	weeks[12], weeks[0] = 3, 1
	r := controller.PatternReport{Total: 5, New: 2, Patterns: []controller.Pattern{
		{ID: "verify_before_concluding", Label: "verify_before_concluding", All: 4, New: 2, Weeks: weeks, Newest: now.Add(-2 * time.Hour),
			Fixes: []controller.PatternFix{{At: now.Add(-48 * time.Hour), Where: "hooks/verify.sh", Since: 3}}},
		{ID: "scope_to_what_was_given", Label: "scope_to_what_was_given", All: 1, Newest: now.Add(-3 * time.Hour)}, // a type with no fix: "none"
		{ID: "untyped", Label: "(no type yet)", All: 1, Newest: now.Add(-24 * time.Hour)},
	}}
	var b strings.Builder
	if err := writePatterns(&b, r, now, false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"5 corrections · 2 to review", "PATTERN", "CORRECTIONS", "REVIEWED", "2/4", "verify_before_concluding", "applied · 3 since", "(no type yet)", "none", "2h ago"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "█") && !strings.Contains(out, "▇") {
		t.Errorf("no week strip:\n%s", out)
	}
	var j strings.Builder
	if err := writePatterns(&j, r, now, true); err != nil || !strings.Contains(j.String(), `"patterns"`) {
		t.Errorf("json: %v %s", err, j.String())
	}
	var empty strings.Builder
	_ = writePatterns(&empty, controller.PatternReport{}, now, false)
	if !strings.Contains(empty.String(), "No corrections") {
		t.Errorf("empty: %q", empty.String())
	}
}

// More loop edges: no unreadable note when every line read; a typed error shows its type and the count starts at
// 1; 0 is not a listed type; a type a keep
// promotes is offered at the next t; types --json is the list.
func TestReviewLoop_MoreEdges(t *testing.T) {
	store := evals.Store{Dir: evals.DefaultStoreDir(t.TempDir())}
	now := time.Now()
	a, b := someCorrection("s1", now.Add(-time.Hour)), someCorrection("s2", now)
	proposed := "new:claims_unseen_output"
	a.FailureType = &proposed
	if _, err := store.AppendCorrections([]evals.Correction{a, b}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	// y keeps a (promoting its type); on b, t lists the new type, 0 is refused. (t with no types offers p, e and n,
	// TestReviewLoop_KindAndNewType.)
	if err := reviewLoop(strings.NewReader("y\nt\n0\nq\n"), &out, store, controller.CorrectionList{Items: []evals.Correction{a, b}},
		evals.FailureTypes{}, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	o := out.String()
	for _, want := range []string{"1 of 2", "new:claims_unseen_output", "2 of 2", "invisible_output", "1 claims_unseen_output", "not a listed type"} {
		if !strings.Contains(o, want) {
			t.Errorf("missing %q:\n%s", want, o)
		}
	}
	if strings.Contains(o, "could not be read") {
		t.Errorf("an unreadable note with nothing unreadable:\n%s", o)
	}
	reviews, _, _ := store.Reviews()
	if l := evals.LatestReviews(reviews); l[a.CaseKey].Verdict != evals.VerdictKeep || len(l) != 1 {
		t.Errorf("reviews %+v; want only a kept", l)
	}
	var j strings.Builder
	types, _ := store.FailureTypes()
	if err := writeTypesAs(&j, types, true); err != nil || !strings.Contains(j.String(), `"claims_unseen_output"`) {
		t.Errorf("types json: %v %s", err, j.String())
	}
}

// Picking type 1 works (the lowest number is a type), and the patterns table says unreadable lines only when there are.
func TestEvalsEdges_FirstTypeAndUnreadableNote(t *testing.T) {
	store := evals.Store{Dir: evals.DefaultStoreDir(t.TempDir())}
	now := time.Now()
	c := someCorrection("s1", now)
	if _, err := store.AppendCorrections([]evals.Correction{c}); err != nil {
		t.Fatal(err)
	}
	types := evals.FailureTypes{Schema: evals.FailureTypesSchema, Version: 1, Types: []evals.FailureType{{ID: "a_type"}, {ID: "b_type"}}}
	if err := reviewLoop(strings.NewReader("t\n1\n"), io.Discard, store, controller.CorrectionList{Items: []evals.Correction{c}}, types, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	reviews, _, _ := store.Reviews()
	if len(reviews) != 1 || reviews[0].FailureType == nil || *reviews[0].FailureType != "a_type" {
		t.Errorf("type 1: %+v", reviews)
	}
	r := controller.PatternReport{Total: 1, Patterns: []controller.Pattern{{ID: "a_type", Label: "a_type", All: 1}}}
	var none, one strings.Builder
	_ = writePatterns(&none, r, now, false)
	r.Unreadable = 1
	_ = writePatterns(&one, r, now, false)
	if strings.Contains(none.String(), "could not be read") || !strings.Contains(one.String(), "1 lines could not be read") {
		t.Errorf("unreadable note:\n%s\n---\n%s", none.String(), one.String())
	}
}

// The System screens' queue is every undecided correction whatever its age, read within the caller's deadline.
func TestReadEvalsQueue(t *testing.T) {
	home := t.TempDir()
	store := evals.Store{Dir: evals.DefaultStoreDir(home)}
	old, recent := someCorrection("s1", time.Now().Add(-40*24*time.Hour)), someCorrection("s2", time.Now())
	if _, err := store.AppendCorrections([]evals.Correction{old, recent}); err != nil {
		t.Fatal(err)
	}
	if err := controller.Review(store, recent.CaseKey, evals.VerdictKeep, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := readEvalsQueue(t.Context(), home, time.Now())
	if err != nil || len(got.Items) != 1 || got.Items[0].SessionID != "s1" {
		t.Errorf("queue %+v, %v; want only the undecided old one", got, err)
	}
	if _, err := readEvalsQueue(t.Context(), "", time.Now()); err == nil {
		t.Error("no home read something")
	}
}

// The dashboard's Evals readers read the owner's store through the controller, within the request's deadline.
func TestEvalsDashboardReaders(t *testing.T) {
	home := t.TempDir()
	c := someCorrection("s1", time.Now().Add(-time.Hour))
	if _, err := (evals.Store{Dir: evals.DefaultStoreDir(home)}).AppendCorrections([]evals.Correction{c}); err != nil {
		t.Fatal(err)
	}
	r, err := PatternsReader(home)(t.Context(), 0)
	if err != nil || r.Total != 1 || len(r.Patterns) != 1 {
		t.Fatalf("patterns %+v, %v", r, err)
	}
	list, reviews, err := PatternCorrectionsReader(home)(t.Context(), r.Patterns[0].ID, 0)
	if err != nil || len(list.Items) != 1 || reviews == nil {
		t.Errorf("one pattern %+v %v %v", list, reviews, err)
	}
	if _, err := PatternsReader("")(t.Context(), 0); err == nil {
		t.Error("no home read something")
	}
}

// In review, t offers p (preference), e (error) and n (a new type by name) beside the listed types.
func TestReviewLoop_KindAndNewType(t *testing.T) {
	store := evals.Store{Dir: evals.DefaultStoreDir(t.TempDir())}
	now := time.Now()
	a, b := someCorrection("s1", now.Add(-time.Hour)), someCorrection("s2", now)
	if _, err := store.AppendCorrections([]evals.Correction{a, b}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := reviewLoop(strings.NewReader("t\np\nt\nn\nskips_the_tests\n"), &out, store, controller.CorrectionList{Items: []evals.Correction{a, b}},
		evals.FailureTypes{}, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	reviews, _, _ := store.Reviews()
	l := evals.LatestReviews(reviews)
	if k := l[a.CaseKey].Kind; k == nil || *k != evals.KindPreference {
		t.Errorf("p: %+v", l[a.CaseKey])
	}
	if ft := l[b.CaseKey].FailureType; ft == nil || *ft != "skips_the_tests" {
		t.Errorf("n: %+v", l[b.CaseKey])
	}
	if types, _ := store.FailureTypes(); !types.Has("skips_the_tests") {
		t.Errorf("the new type was not added: %+v", types.Types)
	}
	if !strings.Contains(out.String(), "p preference") {
		t.Errorf("the choices are not offered:\n%s", out.String())
	}
}

// A new type name that is not an id is refused with the reason, and the same correction is asked again.
func TestReviewLoop_BadNewTypeName(t *testing.T) {
	store := evals.Store{Dir: evals.DefaultStoreDir(t.TempDir())}
	now := time.Now()
	a := someCorrection("s1", now)
	if _, err := store.AppendCorrections([]evals.Correction{a}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := reviewLoop(strings.NewReader("t\nn\nBad Name\ny\n"), &out, store, controller.CorrectionList{Items: []evals.Correction{a}},
		evals.FailureTypes{}, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	reviews, _, _ := store.Reviews()
	if !strings.Contains(out.String(), "not a failure type id") || strings.Count(out.String(), "1 of 1") != 2 || len(reviews) != 1 || reviews[0].Verdict != evals.VerdictKeep {
		t.Errorf("reviews %+v; output:\n%s", reviews, out.String())
	}
}

// sort's flags: a limit and a batch of at least 1, a batch no larger than 50 (one call's answer stays small).
func TestSortFlags(t *testing.T) {
	for _, c := range []struct {
		limit, batch int
		says         string
	}{{0, 25, "--limit"}, {10, 0, "--batch"}, {10, 51, "--batch"}} {
		if err := sortFlags(c.limit, c.batch); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if err := sortFlags(1, 50); err != nil {
		t.Errorf("1, 50: %v", err)
	}
}

// The report says what was sorted and what was left, and how to confirm.
func TestWriteSortReport(t *testing.T) {
	var b strings.Builder
	if err := writeSortReport(&b, controller.SortReport{Read: 4, Sorted: 3, Left: 2, Problems: []string{"case x: type \"y\" is not in the list"}}, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"read 4", "typed 3", "2 left", "is not in the list", "aimux evals review"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q:\n%s", want, b.String())
		}
	}
}

// sort's edges: a batch of exactly 1 is fine; a report with nothing left or nothing typed says neither.
func TestSortEdges(t *testing.T) {
	if err := sortFlags(1, 1); err != nil {
		t.Errorf("batch 1: %v", err)
	}
	var b strings.Builder
	_ = writeSortReport(&b, controller.SortReport{Read: 2}, false)
	if strings.Contains(b.String(), "left") || strings.Contains(b.String(), "aimux evals review") {
		t.Errorf("nothing left, nothing typed:\n%s", b.String())
	}
}

// The review prints a correction with its context in sections, the answer's lines kept and long answers cut with a
// count; without the transcript it prints the stored excerpts and says why.
func TestWriteReviewItem(t *testing.T) {
	turn := "315"
	ft := "dont_overstate_or_assume_facts"
	c := evals.Correction{Project: "aimux", TurnID: &turn, FailureType: &ft, Kind: evals.KindError,
		CapturedAt: time.Date(2026, 12, 19, 22, 31, 0, 0, time.UTC), Request: "q", WrongResponse: evals.Excerpt{Excerpt: "short"}, Said: evals.Said{Text: "s"}}
	var b strings.Builder
	ctx := controller.CorrectionContext{Found: true, Turn: 315, Asked: "will there be a TUI?", Tools: []string{"Bash ×2"},
		Answer: "Yes.\n\n- the TUI\n- the CLI", YouSaid: "but in the tui?", Then: "You are right."}
	if err := writeReviewItem(&b, 1, 43, c, ctx); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"1 of 43", "dont_overstate_or_assume_facts", "── YOU ASKED", "  will there be a TUI?",
		"── THE AGENT ANSWERED · turn 315 · Bash ×2", "  Yes.\n\n  - the TUI\n  - the CLI\n", "── YOU SAID", "  but in the tui?", "── THEN THE AGENT", "  You are right."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	b.Reset()
	ctx.Answer = strings.Repeat("line\n", 100)
	_ = writeReviewItem(&b, 1, 1, c, ctx)
	if strings.Count(b.String(), "  line\n") != reviewAnswerLines || !strings.Contains(b.String(), "(40 more lines)") {
		t.Errorf("a long answer was not cut at %d lines with a count:\n%s", reviewAnswerLines, b.String())
	}
	b.Reset()
	_ = writeReviewItem(&b, 1, 1, c, controller.CorrectionContext{Missing: "the session's transcript is gone: the stored excerpts only", Asked: "q", Answer: "short", YouSaid: "s"})
	if !strings.Contains(b.String(), "transcript is gone") || !strings.Contains(b.String(), "  short") || strings.Contains(b.String(), "THEN THE AGENT") {
		t.Errorf("without context:\n%s", b.String())
	}
}

// Tool names from a transcript are printed plain, with no terminal controls.
func TestWriteReviewItem_PlainTools(t *testing.T) {
	var b strings.Builder
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Found: true, Turn: 2, Tools: []string{"Bash\x1b[31m"}, Answer: "a"})
	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("a terminal control was printed: %q", b.String())
	}
}

// The answer is cut after exactly reviewAnswerLines lines; the question is never cut; blank lines stay blank.
func TestWriteReviewItem_Limits(t *testing.T) {
	var b strings.Builder
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Answer: strings.Repeat("l\n", reviewAnswerLines)})
	if strings.Contains(b.String(), "more lines") || strings.Count(b.String(), "  l\n") != reviewAnswerLines {
		t.Errorf("an answer of exactly %d lines was cut:\n%s", reviewAnswerLines, b.String())
	}
	b.Reset()
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Answer: strings.Repeat("l\n", reviewAnswerLines+1)})
	if !strings.Contains(b.String(), "(1 more lines)") {
		t.Errorf("one line over was not cut:\n%s", b.String())
	}
	b.Reset()
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Asked: strings.Repeat("q ", 10), Answer: "a\n\nb"})
	if !strings.Contains(b.String(), "  a\n\n  b\n") {
		t.Errorf("blank line not kept blank: %q", b.String())
	}
	long := strings.TrimSpace(strings.Repeat("q\n", reviewAnswerLines+5))
	b.Reset()
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Asked: long, Answer: "a"})
	if strings.Contains(b.String(), "more lines") {
		t.Errorf("the question was cut:\n%s", b.String())
	}
}

// With no turn and no tools the heading is bare; with no excerpt there is no excerpt section.
func TestWriteReviewItem_BareHeading(t *testing.T) {
	var b strings.Builder
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Answer: "a"})
	if !strings.Contains(b.String(), "── THE AGENT ANSWERED\n") || strings.Contains(b.String(), "DETECTOR PICKED") {
		t.Errorf("bare: %q", b.String())
	}
	b.Reset()
	_ = writeReviewItem(&b, 1, 1, evals.Correction{}, controller.CorrectionContext{Answer: "a", Excerpt: "Read: /x"})
	if !strings.Contains(b.String(), "── THE PART THE DETECTOR PICKED\n  Read: /x\n") {
		t.Errorf("excerpt: %q", b.String())
	}
}
