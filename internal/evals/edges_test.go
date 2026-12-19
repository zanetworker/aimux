package evals

import (
	"strings"
	"testing"
)

// clip keeps a text of exactly its limit whole, and cuts one character more.
func TestClip_AtTheLimit(t *testing.T) {
	if got := clip("abcde", 5); got != "abcde" {
		t.Errorf("at the limit: %q", got)
	}
	if got := clip("abcdef", 5); got != "abcde..." {
		t.Errorf("one over: %q", got)
	}
}

// A failed tool result before any turn (a transcript that starts mid-session) is skipped, not attached nowhere.
func TestDigest_ToolErrorBeforeAnyTurn(t *testing.T) {
	turns, err := DigestTurnsErr(strings.NewReader(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","is_error":true,"content":"boom"}]}}` + "\n" +
		`{"type":"user","promptSource":"typed","message":{"content":"hi"}}`))
	if err != nil || len(turns) != 1 || len(turns[0].Errors) != 0 {
		t.Fatalf("turns %+v, err %v", turns, err)
	}
}

// The digest keeps the first turn and as many of the latest as fit, and says how many it left out.
func TestRenderDigest_Budget(t *testing.T) {
	mk := func(n int) Turn {
		return Turn{N: n, Owner: true, User: strings.Repeat("u", 40), Replies: []string{strings.Repeat("r", 40)}}
	}
	turns := []Turn{mk(1), mk(2), mk(3), mk(4)}
	size := func(i int) int { return len(RenderDigest([]Turn{turns[i]}, 1<<20)) }
	total := size(0) + size(1) + size(2) + size(3)
	if got := RenderDigest(turns, total); strings.Contains(got, "left out") {
		t.Errorf("exactly the budget: something left out:\n%s", got)
	}
	// The first and the last two fit exactly: one left out.
	if got := RenderDigest(turns, size(0)+size(2)+size(3)); !strings.Contains(got, "(1 turns left out)") {
		t.Errorf("an exact fit of three:\n%s", got)
	}
	// Only the first fits: the latest is kept anyway, two left out.
	if got := RenderDigest(turns, size(0)); !strings.Contains(got, "(2 turns left out)") {
		t.Errorf("only the first fits:\n%s", got)
	}
	// Three turns over the budget are cut too; two are always kept whole.
	if got := RenderDigest(turns[:3], size(0)); !strings.Contains(got, "(1 turns left out)") {
		t.Errorf("three over budget:\n%s", got)
	}
	if got := RenderDigest(turns[:2], 1); strings.Contains(got, "left out") {
		t.Errorf("two over budget:\n%s", got)
	}
}

// The excerpt is the model's when the turn holds it (even its second reply), else the first reply, else nothing.
func TestExcerptOf(t *testing.T) {
	turn := Turn{Replies: []string{"first answer", "second answer"}}
	if got := excerptOf(turn, "second answer"); got != "second answer" {
		t.Errorf("held excerpt: %q", got)
	}
	if got := excerptOf(turn, ""); got != "first answer" {
		t.Errorf("no excerpt: %q", got)
	}
	if got := excerptOf(Turn{}, "anything"); got != "" {
		t.Errorf("no replies: %q", got)
	}
}

// A turn cannot correct its own reply: the owner's words came before it.
func TestDetect_TurnCannotCorrectItself(t *testing.T) {
	got, problems, _ := detectOn(t, `{"corrections":[{"turn":2,"corrected_turn":2,"kind":"error","failure_type":null}]}`)
	if len(got) != 0 || len(problems) != 1 {
		t.Errorf("self-correction: %+v, problems %q", got, problems)
	}
}

// A version of 0 (or none) in continuous learning's file reads as version 1.
func TestFailureTypesFromCL_VersionZero(t *testing.T) {
	got, err := FailureTypesFromCL([]byte(`{"version":0,"clusters":[{"name":"a_type","description":"d"}]}`))
	if err != nil || got.Version != 1 {
		t.Errorf("version %d, err %v", got.Version, err)
	}
}
