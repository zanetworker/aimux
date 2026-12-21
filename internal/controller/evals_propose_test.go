package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/llm"
)

// proposerScript stands in for claude: it logs each call and answers with reply as its JSON result. Before
// answering it runs before (shell), so a test can change the store while a proposal is being drafted.
func proposerScript(t *testing.T, reply, before string) (*llm.Client, string) {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls.txt")
	quoted := strings.ReplaceAll(reply, `\`, `\\`)
	quoted = strings.ReplaceAll(quoted, `"`, `\"`)
	script := "#!/bin/sh\ncat > /dev/null\necho x >> " + calls + "\n" + before + "\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"" +
		strings.ReplaceAll(quoted, "'", `'\''`) + "\"}'\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	return &llm.Client{Primary: &llm.CLI{Bin: bin, Timeout: 30 * time.Second}, Label: "propose", Record: func(cost.Usage) error { return nil }}, calls
}

// keptStore holds n kept errors of fixType, the first in project a, the rest spread as given.
func keptStore(t *testing.T, now time.Time, projects ...string) (evals.Store, []evals.Correction) {
	t.Helper()
	s := patternStore(t)
	var cs []evals.Correction
	for i, p := range projects {
		c := corr(fmt.Sprintf("s%02d", i), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Hour))
		c.Project = "/x/" + p
		cs = append(cs, c)
	}
	if _, err := s.AppendCorrections(cs); err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if err := Review(s, c.CaseKey, evals.VerdictKeep, nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	return s, cs
}

// The input: a summary over every kept correction, and at most 30 examples spread across projects, those after the
// last applied fix first, newest first within a project; dropped and unreviewed corrections never appear.
func TestProposeInput_SpreadsAcrossProjects(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var rows []reviewed
	for i := range 40 {
		p := "a"
		if i >= 35 {
			p = "b"
		}
		c := corr(fmt.Sprintf("k%02d", i), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Hour))
		c.Project = "/x/" + p
		rows = append(rows, reviewed{c, evals.VerdictKeep})
	}
	dropped := corr("dropped", fixType, evals.KindError, now)
	unreviewed := corr("unreviewed", fixType, evals.KindError, now)
	rows = append(rows, reviewed{dropped, evals.VerdictDrop}, reviewed{unreviewed, ""})
	last := proposal("m1", now.Add(-3*time.Hour-30*time.Minute)) // corrections 1h, 2h, 3h ago come after it
	last.Status, last.Applied = evals.StatusApplied, &evals.Applied{At: last.At, What: "x"}
	skills := func(session string, _ *string) []string {
		if session == "k00" {
			return []string{"humanizer"}
		}
		return nil
	}
	in := proposeInput(rows, evals.FailureType{ID: fixType, Description: "d"}, []evals.Fix{last}, nil, nil, skills, []string{"/root"})
	if in.Summary.Kept != 40 || in.Summary.Projects["/x/a"] != 35 || in.Summary.Projects["/x/b"] != 5 || in.Summary.SinceLastFix != 3 {
		t.Errorf("summary %+v", in.Summary)
	}
	if in.Summary.Skills["humanizer"] != 1 || in.Summary.NoSkills != 39 || len(in.Summary.Past) != 1 || in.Summary.Past[0].Since != 3 {
		t.Errorf("skills %v, no skills %d, past %+v", in.Summary.Skills, in.Summary.NoSkills, in.Summary.Past)
	}
	if len(in.Examples) != 30 {
		t.Fatalf("%d examples, want 30", len(in.Examples))
	}
	got := map[string]bool{}
	for _, e := range in.Examples {
		got[e.CaseKey] = true
		if e.CaseKey == dropped.CaseKey || e.CaseKey == unreviewed.CaseKey {
			t.Errorf("a %s correction became an example", e.CaseKey)
		}
	}
	for i := 35; i < 40; i++ {
		if !got[rows[i].c.CaseKey] {
			t.Errorf("project b's correction %d left out", i)
		}
	}
	for i := range 3 {
		if !got[rows[i].c.CaseKey] || !in.Examples[i].AfterLastFix {
			t.Errorf("correction %d, after the last fix, is not among the first examples", i)
		}
	}
}

func proposeOK(root string) string {
	return `{"target":{"type":"rule","path":"` + root + `/rules/scope.md"},"text":"say what was given","why":"spans projects","cases":["CASE"]}`
}

// A proposal is written as one fix line: proposed, by propose, its notes and cases; a revision supersedes the open
// draft in the same line.
func TestProposeFix_Writes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s, cs := keptStore(t, now, "a", "b")
	root := t.TempDir()
	note, _ := AddNote(s, fixType, "a rule, not a skill", now)
	client, _ := proposerScript(t, strings.Replace(proposeOK(root), "CASE", cs[0].CaseKey, 1), "")
	o := ProposeOptions{Store: s, Type: fixType, Model: client, ModelName: "sonnet", Roots: []string{root}, Now: func() time.Time { return now }}
	res, err := ProposeFix(t.Context(), o)
	if err != nil || res.Fix == nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	f := res.Fix
	if f.Status != evals.StatusProposed || f.By != evals.ByPropose || len(f.Notes) != 1 || f.Notes[0] != note.NoteID || f.Cases[0] != cs[0].CaseKey || f.Supersedes != "" {
		t.Errorf("first proposal %+v", f)
	}
	second, err := ProposeFix(t.Context(), o)
	if err != nil || second.Fix.Supersedes != f.FixID || len(second.Fix.Notes) != 0 {
		t.Errorf("revision %+v, err %v; want it to supersede %s and carry no note already carried", second.Fix, err, f.FixID)
	}
	all, _, _ := s.Fixes()
	if open, ok := OpenFix(all, fixType); !ok || open.FixID != second.Fix.FixID {
		t.Errorf("open fix %q, want the revision", open.FixID)
	}
}

// An unknown type, or a type with no kept corrections, is refused before any model call.
func TestProposeFix_RefusesBeforeCalling(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := patternStore(t)
	if _, err := s.AppendCorrections([]evals.Correction{corr("u1", fixType, evals.KindError, now)}); err != nil { // unreviewed only
		t.Fatal(err)
	}
	client, calls := proposerScript(t, `{"decline":"x"}`, "")
	for typ, want := range map[string]string{"not_a_type_here": "not a failure type", fixType: "none of its"} {
		_, err := ProposeFix(t.Context(), ProposeOptions{Store: s, Type: typ, Model: client, Now: func() time.Time { return now }})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", typ, err, want)
		}
	}
	if n := callCount(calls); n != 0 {
		t.Errorf("%d model calls, want none", n)
	}
}

// When the open fix changes while the model drafts (the owner approves it), the proposal is not written.
func TestProposeFix_ChangedMeanwhile(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s, cs := keptStore(t, now, "a")
	root := t.TempDir()
	open := proposal("p1", now.Add(-time.Hour))
	open.Cases = []string{cs[0].CaseKey}
	if err := s.AppendFix(open); err != nil {
		t.Fatal(err)
	}
	approved := open
	approved.Status, approved.At, approved.By = evals.StatusApproved, now, "owner"
	line, _ := jsonLine(approved)
	before := "printf '%s\\n' '" + line + "' >> " + filepath.Join(s.Dir, "fixes.jsonl")
	client, _ := proposerScript(t, strings.Replace(proposeOK(root), "CASE", cs[0].CaseKey, 1), before)
	_, err := ProposeFix(t.Context(), ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now }})
	if !errors.Is(err, ErrFixChanged) {
		t.Fatalf("err %v, want ErrFixChanged", err)
	}
	all, _, _ := s.Fixes()
	if len(all) != 2 {
		t.Errorf("%d fix lines, want the draft and its approval only", len(all))
	}
}

// Two proposals drafted at once: one is written, the other refused.
func TestProposeFix_TwoAtOnce(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s, cs := keptStore(t, now, "a")
	root := t.TempDir()
	client, _ := proposerScript(t, strings.Replace(proposeOK(root), "CASE", cs[0].CaseKey, 1), "sleep 0.3")
	o := ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now }}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = ProposeFix(t.Context(), o) }()
	}
	wg.Wait()
	all, _, _ := s.Fixes()
	changed := 0
	for _, err := range errs {
		if errors.Is(err, ErrFixChanged) {
			changed++
		}
	}
	if len(all) != 1 || changed != 1 {
		t.Errorf("%d fix lines, %d refused (errors %v); want one written and one refused", len(all), changed, errs)
	}
}

// A decline writes nothing and is returned as the model's words.
func TestProposeFix_Declined(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s, _ := keptStore(t, now, "a")
	client, _ := proposerScript(t, `{"decline":"need more projects"}`, "")
	res, err := ProposeFix(t.Context(), ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{t.TempDir()}, Now: func() time.Time { return now }})
	if err != nil || res.Fix != nil || res.Declined != "need more projects" {
		t.Errorf("res %+v, err %v", res, err)
	}
	if all, _, _ := s.Fixes(); len(all) != 0 {
		t.Errorf("a decline wrote %d fix lines", len(all))
	}
}

func jsonLine(f evals.Fix) (string, error) {
	b, err := json.Marshal(f)
	return string(b), err
}

// A broken line about another type, or a torn one that names nothing, does not stop a proposal; one naming this
// type does, before any model call.
func TestProposeFix_UnreadableHistory(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s, cs := keptStore(t, now, "a")
	root := t.TempDir()
	appendRaw(t, filepath.Join(s.Dir, "fixes.jsonl"), `{"schema":"fix/v1","fi`)
	appendRaw(t, filepath.Join(s.Dir, "fixes.jsonl"), `{"schema":"fix/v1","failure_type":"another_type","x":1}`)
	client, calls := proposerScript(t, strings.Replace(proposeOK(root), "CASE", cs[0].CaseKey, 1), "")
	o := ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now }}
	if _, err := ProposeFix(t.Context(), o); err != nil {
		t.Fatalf("blocked by lines about nothing or another type: %v", err)
	}
	appendRaw(t, filepath.Join(s.Dir, "fixes.jsonl"), `{"schema":"fix/v1","failure_type":"`+fixType+`","x":1}`)
	before := callCount(calls)
	if _, err := ProposeFix(t.Context(), o); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("a broken line about the type did not stop the proposal: %v", err)
	}
	if callCount(calls) != before {
		t.Error("the model was called despite the broken line")
	}
}

// An unreadable line in the reviews may be a later drop, so nothing is proposed; a torn line naming the open fix's id
// stops a revision; the proxy is proven again right before the call, and a failed proof stops it.
func TestProposeFix_Round1(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	t.Run("unreadable reviews", func(t *testing.T) {
		s, cs := keptStore(t, now, "a")
		appendRaw(t, filepath.Join(s.Dir, "reviews.jsonl"), `{"schema":"review/v1","case_key":"`+cs[0].CaseKey+`","verdict":"dr`)
		client, calls := proposerScript(t, `{"decline":"x"}`, "")
		_, err := ProposeFix(t.Context(), ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now }})
		if err == nil || !strings.Contains(err.Error(), "review") || callCount(calls) != 0 {
			t.Errorf("err %v, calls %d", err, callCount(calls))
		}
	})
	t.Run("torn line with the open fix's id", func(t *testing.T) {
		s, cs := keptStore(t, now, "a")
		open := proposal("p1", now.Add(-time.Hour))
		open.Cases = []string{cs[0].CaseKey}
		_ = s.AppendFix(open)
		appendRaw(t, filepath.Join(s.Dir, "fixes.jsonl"), `{"schema":"fix/v1","fix_id":"p1","kind":"pat`)
		client, calls := proposerScript(t, `{"decline":"x"}`, "")
		_, err := ProposeFix(t.Context(), ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now }})
		if err == nil || callCount(calls) != 0 {
			t.Errorf("err %v, calls %d; want a refusal before the call", err, callCount(calls))
		}
	})
	t.Run("proof before the call", func(t *testing.T) {
		s, _ := keptStore(t, now, "a")
		client, calls := proposerScript(t, `{"decline":"x"}`, "")
		proved := 0
		o := ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now },
			BeforeCall: func(context.Context) error { proved++; return nil }}
		if _, err := ProposeFix(t.Context(), o); err != nil || proved != 1 || callCount(calls) != 1 {
			t.Errorf("err %v, proved %d, calls %d", err, proved, callCount(calls))
		}
		o.BeforeCall = func(context.Context) error { return errors.New("the proxy moved") }
		if _, err := ProposeFix(t.Context(), o); err == nil || callCount(calls) != 1 {
			t.Errorf("a failed proof: err %v, calls %d", err, callCount(calls))
		}
	})
}

// Examples after the last fix are spread across projects too when they alone pass the cap.
func TestProposeInput_PostFixSpread(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var rows []reviewed
	for i := range 40 {
		p := "a"
		if i%10 == 9 {
			p = "b" // 4 of 40 in b
		}
		c := corr(fmt.Sprintf("k%02d", i), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Minute))
		c.Project = "/x/" + p
		rows = append(rows, reviewed{c, evals.VerdictKeep})
	}
	last := proposal("m1", now.Add(-24*time.Hour)) // every correction comes after it
	last.Status, last.Applied = evals.StatusApplied, &evals.Applied{At: last.At, What: "x"}
	in := proposeInput(rows, evals.FailureType{ID: fixType}, []evals.Fix{last}, nil, nil, nil, nil)
	b := 0
	for _, e := range in.Examples {
		if e.Project == "/x/b" {
			b++
		}
	}
	if len(in.Examples) != 30 || b != 4 {
		t.Errorf("%d examples, %d from b; want 30 with all 4 of b", len(in.Examples), b)
	}
}

// The type's description from aimux's list goes into the prompt.
func TestProposeFix_TypeDescription(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s, _ := keptStore(t, now, "a")
	if err := s.AddFailureType(evals.FailureType{ID: fixType, Description: "DESCRIPTION-OF-THE-TYPE"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	client, _ := proposerScript(t, `{"decline":"x"}`, "cat /dev/null")
	prompt := filepath.Join(dir, "prompt.txt")
	client.Primary.(*llm.CLI).Bin = writeRecorder(t, dir, prompt)
	if _, err := ProposeFix(t.Context(), ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{t.TempDir()}, Now: func() time.Time { return now }}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(prompt) // #nosec G304 -- the test's own file
	if !strings.Contains(string(data), "DESCRIPTION-OF-THE-TYPE") {
		t.Error("the type's description is not in the prompt")
	}
}

// writeRecorder is a claude stand-in that keeps its input in prompt and declines.
func writeRecorder(t *testing.T, dir, prompt string) string {
	t.Helper()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat > " + prompt + "\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"{\\\"decline\\\":\\\"x\\\"}\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	return bin
}

// When corrections after the last fix alone pass the cap, they fill it: older ones from another project wait.
func TestProposeInput_PostFixFillTheCap(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var rows []reviewed
	for i := range 31 { // project a: 31 after the fix
		c := corr(fmt.Sprintf("a%02d", i), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Minute))
		c.Project = "/x/a"
		rows = append(rows, reviewed{c, evals.VerdictKeep})
	}
	for i := range 5 { // project b: 5 before it
		c := corr(fmt.Sprintf("b%02d", i), fixType, evals.KindError, now.Add(-time.Duration(48+i)*time.Hour))
		c.Project = "/x/b"
		rows = append(rows, reviewed{c, evals.VerdictKeep})
	}
	last := proposal("m1", now.Add(-24*time.Hour))
	last.Status, last.Applied = evals.StatusApplied, &evals.Applied{At: last.At, What: "x"}
	in := proposeInput(rows, evals.FailureType{ID: fixType}, []evals.Fix{last}, nil, nil, nil, nil)
	if len(in.Examples) != maxExamples {
		t.Fatalf("%d examples, want %d", len(in.Examples), maxExamples)
	}
	for _, e := range in.Examples {
		if !e.AfterLastFix {
			t.Errorf("%s, from before the fix, took a place a later correction needed", e.CaseKey)
		}
	}
}

// Two projects with corrections after the fix: the cap holds when the turn passes from one to the other.
func TestProposeInput_CapAcrossProjects(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var rows []reviewed
	for i := range 40 {
		c := corr(fmt.Sprintf("c%02d", i), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Minute))
		c.Project = "/x/" + string(rune('a'+i%4)) // four projects: the cap falls in the middle of a turn
		rows = append(rows, reviewed{c, evals.VerdictKeep})
	}
	last := proposal("m1", now.Add(-24*time.Hour))
	last.Status, last.Applied = evals.StatusApplied, &evals.Applied{At: last.At, What: "x"}
	if in := proposeInput(rows, evals.FailureType{ID: fixType}, []evals.Fix{last}, nil, nil, nil, nil); len(in.Examples) != maxExamples {
		t.Errorf("%d examples, want %d", len(in.Examples), maxExamples)
	}
}

// With no fix on record the cap holds across four projects too, when the turn passes between them.
func TestProposeInput_CapWithoutAFix(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var rows []reviewed
	for i := range 40 {
		c := corr(fmt.Sprintf("n%02d", i), fixType, evals.KindError, now.Add(-time.Duration(i+1)*time.Minute))
		c.Project = "/x/" + string(rune('a'+i%4))
		rows = append(rows, reviewed{c, evals.VerdictKeep})
	}
	if in := proposeInput(rows, evals.FailureType{ID: fixType}, nil, nil, nil, nil, nil); len(in.Examples) != maxExamples {
		t.Errorf("%d examples, want %d", len(in.Examples), maxExamples)
	}
}

// A caller that names the open fix it saw is refused when another is open now, and an approved fix is revised only
// when the caller says to withdraw that approval.
func TestProposeFix_ExpectAndWithdraw(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	s, cs := keptStore(t, now, "a")
	open := proposal("p1", now.Add(-time.Hour))
	open.Cases = []string{cs[0].CaseKey}
	_ = s.AppendFix(open)
	_ = SetFixStatus(s, "p1", evals.StatusApproved, nil, nil, now.Add(-30*time.Minute))
	client, calls := proposerScript(t, strings.Replace(proposeOK(root), "CASE", cs[0].CaseKey, 1), "")
	base := ProposeOptions{Store: s, Type: fixType, Model: client, Roots: []string{root}, Now: func() time.Time { return now }}
	none := ""
	o := base
	o.Expect = &none // the owner saw no open fix
	if _, err := ProposeFix(t.Context(), o); !errors.Is(err, ErrFixChanged) {
		t.Errorf("expected none, p1 open: %v", err)
	}
	p1 := "p1"
	o.Expect = &p1
	if _, err := ProposeFix(t.Context(), o); err == nil || !strings.Contains(err.Error(), "withdraw") {
		t.Errorf("approved without withdrawing: %v", err)
	}
	if n := callCount(calls); n != 0 {
		t.Errorf("%d model calls before the refusals, want none", n)
	}
	o.WithdrawApproval = true
	if res, err := ProposeFix(t.Context(), o); err != nil || res.Fix == nil || res.Fix.Supersedes != "p1" {
		t.Errorf("withdrawing: %+v, %v", res, err)
	}
}
