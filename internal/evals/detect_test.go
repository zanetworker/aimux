package evals

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/llm"
)

// answering writes a script standing in for claude that answers every call with reply as its JSON result, and
// records the prompt it was given in prompt.txt beside itself.
func answering(t *testing.T, reply string) (*llm.CLI, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	quoted := strings.ReplaceAll(reply, `\`, `\\`)
	quoted = strings.ReplaceAll(quoted, `"`, `\"`)
	quoted = strings.ReplaceAll(quoted, "\n", `\n`)
	script := "#!/bin/sh\ncat > " + filepath.Join(dir, "prompt.txt") + "\nprintf '%s\\n' \"$@\" >> " + filepath.Join(dir, "prompt.txt") + "\nprintf '%s' '{\"type\":\"result\",\"is_error\":false,\"result\":\"" +
		strings.ReplaceAll(quoted, "'", `'\''`) + "\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	return &llm.CLI{Bin: bin, Timeout: 30 * time.Second}, filepath.Join(dir, "prompt.txt")
}

var types = FailureTypes{Schema: FailureTypesSchema, Version: 1, Types: []FailureType{{ID: "verify_before_concluding", Description: "declares without checking"}}}

func detectOn(t *testing.T, reply string) ([]Correction, []string, string) {
	t.Helper()
	cli, promptFile := answering(t, reply)
	client := &llm.Client{Primary: cli, Label: "detect", Record: func(_ cost.Usage) error { return nil }}
	got, problems, err := Detect(t.Context(), client, "sonnet", Session{ID: "s1", Harness: "claude-code", Project: "aimux"},
		DigestTurns(strings.NewReader(transcript)), types, time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	prompt, _ := os.ReadFile(promptFile) // #nosec G304 -- the test's own file
	return got, problems, string(prompt)
}

// The model names turns; the correction's words and the request are the digest's own, so nothing the model copies
// is ever taken as what the owner said.
func TestDetect(t *testing.T) {
	got, problems, prompt := detectOn(t, "```json\n"+`{"corrections":[{"turn":2,"corrected_turn":1,"kind":"error","failure_type":"verify_before_concluding","wrong_excerpt":"Here they are, as shown above."}]}`+"\n```")
	if len(problems) != 0 || len(got) != 1 {
		t.Fatalf("got %+v, problems %q", got, problems)
	}
	c := got[0]
	if c.Said.Text != "I don't see them" || c.Request != "show me the sessions" || *c.TurnID != "1" || c.Ordinal != 0 ||
		c.CaseKey != CaseKey("s1", "1", 0) || c.Kind != KindError || *c.FailureType != "verify_before_concluding" ||
		c.WrongResponse.Excerpt != "Here they are, as shown above." || c.Detector.Model != "sonnet" || c.Detector.PromptVersion != DetectPromptVersion ||
		c.Project != "aimux" || !c.Redaction.Applied || c.Redaction.ListVersion != RedactionVersion {
		t.Errorf("correction %+v", c)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("not a valid record: %v", err)
	}
	// The correction's time is when the owner said it (turn 2's message), not when the detector read it.
	if want := time.Date(2026, 12, 19, 10, 1, 0, 0, time.UTC); !c.CapturedAt.Equal(want) {
		t.Errorf("captured_at %v, want %v (the correcting message)", c.CapturedAt, want)
	}
	for _, want := range []string{"verify_before_concluding: declares without checking", "## turn 2", "OWNER: I don't see them"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

// What the model names that cannot be a correction is dropped with a reason; nothing it says is trusted blindly.
func TestDetect_RefusesWhatCannotBe(t *testing.T) {
	got, problems, _ := detectOn(t, `{"corrections":[`+
		`{"turn":3,"corrected_turn":2,"kind":"error","failure_type":null},`+ // turn 3 is a notification, not the owner
		`{"turn":2,"corrected_turn":3,"kind":"error","failure_type":null},`+ // corrects a later turn
		`{"turn":9,"corrected_turn":1,"kind":"error","failure_type":null},`+ // no such turn
		`{"turn":2,"corrected_turn":1,"kind":"none","failure_type":null},`+ // not a kind
		`{"turn":2,"corrected_turn":1,"kind":"preference","failure_type":"made up type"},`+ // a type id it invented badly: kept, type dropped
		`{"turn":2,"corrected_turn":1,"kind":"error","failure_type":"new:claims_unseen_output","wrong_excerpt":"not in the turn at all"}]}`)
	// Four refused, and the dropped type is said too (it used to be dropped silently).
	if len(problems) != 5 || !strings.Contains(strings.Join(problems, "\n"), "finding 5: failure type \"made up type\"") {
		t.Errorf("problems %q; want four refused and one type dropped", problems)
	}
	if len(got) != 2 {
		t.Fatalf("got %d corrections, want 2: %+v", len(got), got)
	}
	// Ordinals follow a fixed order (the error before the preference), not the model's.
	if got[0].Kind != KindError || got[0].Ordinal != 0 || *got[0].FailureType != "new:claims_unseen_output" ||
		got[1].Kind != KindPreference || got[1].Ordinal != 1 || got[1].FailureType != nil {
		t.Errorf("corrections %+v %+v", got[0], got[1])
	}
	// An excerpt that is not in the corrected turn is not kept as the agent's words.
	if got[0].WrongResponse.Excerpt == "not in the turn at all" {
		t.Error("an excerpt the turn does not hold was kept")
	}
}

func TestDetect_UnreadableAnswer(t *testing.T) {
	cli, _ := answering(t, "I could not find any corrections, sorry.")
	client := &llm.Client{Primary: cli, Label: "detect", Record: func(_ cost.Usage) error { return nil }}
	_, _, err := Detect(t.Context(), client, "sonnet", Session{ID: "s1", Harness: "claude-code"}, DigestTurns(strings.NewReader(transcript)), types, time.Now())
	if err == nil || !strings.Contains(err.Error(), "no JSON") {
		t.Fatalf("err %v; want the answer refused", err)
	}
	// A session with no turn the owner typed is not sent to a model at all.
	got, problems, err := Detect(t.Context(), client, "sonnet", Session{ID: "s2"}, nil, types, time.Now())
	if err != nil || len(got) != 0 || len(problems) != 0 {
		t.Fatalf("an empty session: %v %v %v", got, problems, err)
	}
}

// An answer without a corrections list is not "nothing found"; a failure type the list does not hold is dropped
// (with a problem), never kept as if it were one; ordinals follow the correcting turns, so a second reading of the
// same session gives the same keys whatever order the model lists them in.
func TestDetect_ReviewRound(t *testing.T) {
	cli, _ := answering(t, `{"found":[]}`)
	client := &llm.Client{Primary: cli, Label: "detect", Record: func(_ cost.Usage) error { return nil }}
	if _, _, err := Detect(t.Context(), client, "sonnet", Session{ID: "s1", Harness: "claude-code"}, DigestTurns(strings.NewReader(transcript)), types, time.Now()); err == nil {
		t.Error("an answer with no corrections list was taken as nothing found")
	}
	got, problems, _ := detectOn(t, `{"corrections":[{"turn":2,"corrected_turn":1,"kind":"error","failure_type":"not_in_the_list"}]}`)
	if len(got) != 1 || got[0].FailureType != nil || len(problems) != 1 || !strings.Contains(problems[0], "not_in_the_list") {
		t.Errorf("unknown type: %+v, problems %q", got, problems)
	}
	// Two corrections of turn 1, listed in either order, get the same case keys.
	a := `{"turn":2,"corrected_turn":1,"kind":"error","failure_type":null}`
	b := `{"turn":2,"corrected_turn":1,"kind":"preference","failure_type":null}`
	first, _, _ := detectOn(t, `{"corrections":[`+a+`,`+b+`]}`)
	second, _, _ := detectOn(t, `{"corrections":[`+b+`,`+a+`]}`)
	keys := func(cs []Correction) map[string]string {
		m := map[string]string{}
		for _, c := range cs {
			m[c.Kind] = c.CaseKey
		}
		return m
	}
	if k1, k2 := keys(first), keys(second); len(first) != 2 || k1["error"] != k2["error"] || k1["preference"] != k2["preference"] {
		t.Errorf("keys depend on the model's order: %v then %v", k1, k2)
	}
}
