package provider

import (
	"strings"
	"testing"
)

// A turn keeps the user's text as written (indentation and blank lines),
// beside the trimmed lines, so code a user pasted can still be told apart.
func TestParseClaude_KeepsUserTextAsWritten(t *testing.T) {
	text := "why does this fail?\n\n    func f() {\n        return\n    }"
	line := `{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":` + jsonString(text) + `}}`
	turns := parseClaudeJSONL(line + "\n")
	if len(turns) != 1 || turns[0].UserText != text {
		t.Fatalf("turns = %+v", turns)
	}
	if strings.Join(turns[0].UserLines, "\n") != "why does this fail?\nfunc f() {\nreturn\n}" {
		t.Fatalf("user lines changed: %q", turns[0].UserLines)
	}
}

func jsonString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// A reply keeps its text as written beside the trimmed OutputText, so an
// indented code block that opens it is still indented.
func TestParseClaude_KeepsReplyTextAsWritten(t *testing.T) {
	text := "    secret()\n    more()"
	user := `{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"q"}}`
	reply := `{"type":"assistant","timestamp":"2026-12-01T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":` + jsonString(text) + `},{"type":"text","text":"  second"}]}}`
	turns := parseClaudeJSONL(user + "\n" + reply + "\n")
	if len(turns) != 1 || turns[0].OutputRaw != text+"\n\n  second" {
		t.Fatalf("raw = %q", turns[0].OutputRaw)
	}
	if turns[0].OutputText != "secret()\n    more()\n\nsecond" {
		t.Fatalf("output text changed: %q", turns[0].OutputText)
	}
}
