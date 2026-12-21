package sessioncontext

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/history"
)

// codeTexts are texts that hold code in some form. Each is dropped whole,
// whatever its Markdown would make of it: the round-6 review's examples,
// and the fence, indentation, line-ending and whitespace cases before them.
var codeTexts = map[string]string{
	"inline span then fence, lone CR": "before\r```inline```\r```\rPRIVATE\r```\rafter",
	"indented after fence, CRLF":      "~~~\r\nfirst\r\n~~~\r\n    PRIVATE\r\nafter",
	"quoted fence":                    "~~~\r\nfirst\r\n~~~\r\n> ~~~~md\r\n> ~~~\r\n> PRIVATE\r\n> ~~~~",
	"nested quote fence":              "see\n> > ```\n> > PRIVATE",
	"four backticks":                  "before\n````md\nouter\n```go\nPRIVATE\n```\n````\nafter",
	"tilde fence":                     "before\n~~~\nPRIVATE\n~~~",
	"unclosed fence":                  "before\n```\nPRIVATE",
	"inline triple backticks":         "run ```PRIVATE``` now",
	"tab close":                       "before\n```\ncode\n\t```\nPRIVATE",
	"nbsp close":                      "before\n```\ncode\n\u00a0```\nPRIVATE",
	"indented four spaces":            "why?\n\n    PRIVATE()\n    more()",
	"indented first line":             "    PRIVATE()",
	"tab-indented line":               "look\n\tPRIVATE",
	"mixed endings":                   "before\n~~~\r\nfirst\r\n~~~\r\n~~~\nPRIVATE\n~~~\nafter",
}

func TestHasCode(t *testing.T) {
	for name, text := range codeTexts {
		if !hasCode(text) {
			t.Errorf("%s: not taken for code", name)
		}
	}
	for name, text := range map[string]string{
		"prose":          "Use the queue, not retries.\n\nThen ship it.",
		"three spaces":   "a list:\n   - item",
		"two backticks":  "the `x` field and ``y``",
		"tilde in prose": "around ~~ 5 minutes",
		"quote":          "> a quoted line",
		"empty":          "",
	} {
		if hasCode(text) {
			t.Errorf("%s: taken for code", name)
		}
	}
}

// An exchange with code in its question or its reply is left out whole,
// with a marker; prose exchanges are kept as written.
func TestExtract_CodeExchangesLeftOutWhole(t *testing.T) {
	cases := map[string]string{
		// Lone CR ends a line too: the indented line after it is code.
		"tab after lone CR":    "look\r\tPRIVATE",
		"spaces after lone CR": "look\r    PRIVATE",
	}
	for name, text := range codeTexts {
		cases[name] = text
	}
	for name, text := range cases {
		for _, inUser := range []bool{true, false} {
			tr := newTranscript(t)
			tr.user("first prose question").reply("first prose answer", "")
			if inUser {
				tr.user(text).reply("SAFE-REPLY", "")
			} else {
				tr.user("SAFE-QUESTION").reply(text, "")
			}
			s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
			got, err := extractOf(t, s)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, bad := range []string{"PRIVATE", "SAFE-REPLY", "SAFE-QUESTION", "first\n"} {
				if strings.Contains(got, bad) {
					t.Errorf("%s (in user %v): context holds %q:\n%s", name, inUser, bad, got)
				}
			}
			if !strings.Contains(got, codeExchange) || !strings.Contains(got, "first prose answer") {
				t.Errorf("%s (in user %v): context:\n%s", name, inUser, got)
			}
		}
	}
}

// A plain-prose exchange is kept intact, system reminders removed.
func TestExtract_ProseKeptIntact(t *testing.T) {
	tr := newTranscript(t)
	tr.user("why is it slow?<system-reminder>REMINDER-MARKER</system-reminder>").reply("Because of the cache.\n\nFixed now:\n- one\n- two", "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "REMINDER-MARKER") || strings.Contains(got, codeExchange) {
		t.Fatalf("context:\n%s", got)
	}
	if !strings.Contains(got, "why is it slow?") || !strings.Contains(got, "Because of the cache.\n\nFixed now:\n- one\n- two") {
		t.Fatalf("prose changed:\n%s", got)
	}
}

// Code exchanges do not use up the 3 slots: prose exchanges further back
// fill them, newest first, and each skipped one leaves a marker in place.
func TestExtract_ProseFillsTheThreeSlots(t *testing.T) {
	tr := newTranscript(t)
	tr.user("prose 1").reply("answer 1", "")
	tr.user("prose 2").reply("answer 2", "")
	tr.user("code A").reply("```\nX\n```", "")
	tr.user("prose 3").reply("answer 3", "")
	tr.user("code B").reply("    indented()", "")
	tr.user("prose 4").reply("answer 4", "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"prose 2", "prose 3", "prose 4"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "prose 1") || strings.Contains(got, "code A") || strings.Contains(got, "code B") {
		t.Fatalf("context:\n%s", got)
	}
	if n := strings.Count(got, codeExchange); n != 2 {
		t.Fatalf("%d markers, want 2:\n%s", n, got)
	}
	if i2, iA, i3, iB, i4 := strings.Index(got, "prose 2"), strings.Index(got, codeExchange), strings.Index(got, "prose 3"), strings.LastIndex(got, codeExchange), strings.Index(got, "prose 4"); i2 >= iA || iA >= i3 || i3 >= iB || iB >= i4 {
		t.Fatalf("not in order:\n%s", got)
	}
}

// When every recent exchange holds code, nothing useful is left: the
// attachment is refused with a reason that says so.
func TestExtract_AllCodeRefused(t *testing.T) {
	tr := newTranscript(t)
	for i := 0; i < 4; i++ {
		tr.user(fmt.Sprintf("q%d", i)).reply("```\nX\n```", "")
	}
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	_, err := extractOf(t, s)
	e, ok := errcode.Of(err)
	if !ok || e.Code != errcode.AttachmentFailed || !strings.Contains(e.Message, "code") {
		t.Fatalf("err = %v, want attachment_failed naming code", err)
	}
}

// A code exchange is never sent, so a credential in it does not block the
// prose exchanges that are.
func TestExtract_SecretInACodeExchangeDoesNotBlock(t *testing.T) {
	tr := newTranscript(t)
	tr.user("prose q").reply("prose a", "")
	tr.user("config?").reply("```\nTOKEN="+fakeGitHubToken+"\n```", "")
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if err != nil {
		t.Fatalf("err = %v, want the prose exchange", err)
	}
	if strings.Contains(got, "ghp_") || !strings.Contains(got, "prose a") {
		t.Fatalf("context:\n%s", got)
	}
}

// Indentation is measured after Markdown quote prefixes, with tabs taken
// to the next multiple of 4 columns; any tab in it counts as code.
func TestHasCode_IndentationAfterQuotesAndTabs(t *testing.T) {
	for _, text := range []string{
		"look\n\n \tPRIVATE()",
		">     PRIVATE()",
		"> > \tx",
		"  \t x",
		">\tPRIVATE",
		">>    x",
		// list and other container prefixes: any 4-space run or tab anywhere
		"-     PRIVATE()",
		"- >     PRIVATE()",
		"1.     PRIVATE()",
		"* > -     PRIVATE()",
		"word\tafter a tab",
		"prose with    a wide gap",
	} {
		if !hasCode(text) {
			t.Errorf("%q not taken for code", text)
		}
	}
	for _, text := range []string{
		"- item\n  - nested item",
		"> quoted prose\n>  still prose",
		"   three spaces",
		"- a list item\n- another, with   three spaces inside",
		"1. step one\n2. step two",
	} {
		if hasCode(text) {
			t.Errorf("%q taken for code", text)
		}
	}
}

// Only the last exchangeWindow turns are considered: an old prose
// exchange behind recent code exchanges is never shared; the question is
// refused instead.
func TestExtract_WindowNeverReachesOldProse(t *testing.T) {
	tr := newTranscript(t)
	tr.user("OLD-PROSE-Q").reply("OLD-PROSE-A", "")
	for i := 0; i < 12; i++ {
		tr.user(fmt.Sprintf("code %d", i)).reply("```\nX\n```", "")
	}
	s := history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	got, err := extractOf(t, s)
	if e, ok := errcode.Of(err); !ok || e.Code != errcode.AttachmentFailed {
		t.Fatalf("err = %v (context %q), want attachment_failed", err, got)
	}
	// Prose just inside the window is still used.
	tr = newTranscript(t)
	tr.user("IN-WINDOW-Q").reply("IN-WINDOW-A", "")
	for i := 0; i < exchangeWindow-1; i++ {
		tr.user(fmt.Sprintf("code %d", i)).reply("```\nX\n```", "")
	}
	s = history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	if got, err := extractOf(t, s); err != nil || !strings.Contains(got, "IN-WINDOW-A") {
		t.Fatalf("in window: %q %v", got, err)
	}
	// One more code exchange pushes it out.
	tr.user("code last").reply("```\nX\n```", "")
	s = history.Session{ID: "s1", FilePath: tr.write(), LastActive: tr.at}
	if _, err := extractOf(t, s); err == nil {
		t.Fatal("prose just outside the window was shared")
	}
}

// Omission markers count against the budget too: once the newest exchange
// has used it up, older markers are not added past maxTokens.
func TestAssemble_MarkersStayWithinTheBudget(t *testing.T) {
	ex := []exchange{
		{user: "old question", reply: "old answer"},
		{code: true}, {code: true}, {code: true}, {code: true},
		{user: "q", reply: strings.Repeat("a", maxTokens*4)},
	}
	out := assemble(ex)
	if got := tokens(out); got > maxTokens {
		t.Fatalf("assembled %d tokens, budget %d", got, maxTokens)
	}
	if len(out) > maxBytes {
		t.Fatalf("assembled %d bytes, cap %d", len(out), maxBytes)
	}
}
