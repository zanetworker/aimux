package views

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/trace"
)

// Text from a transcript, as a hostile or careless one carries it: a window-title change, a screen
// clear, a color and a line break.
const hostile = "a\x1b]0;owned\x07b\x1b[2Jc\x1b[31md\ne\rf"

// What must never reach the terminal from a transcript on a one-line field. A view's own styling
// (its CSI ... m colors) is not in this list; the transcript's color is checked through its plain form.
var oneLineBad = []string{"\x1b]", "\x07", "\x1b[2J", "\n", "\r"}

func carries(t *testing.T, where, s string, bad []string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(s, b) {
			t.Errorf("%s carries %q from the transcript: %q", where, b, s)
		}
	}
}

func TestSetTurns_CleansTranscriptText(t *testing.T) {
	v := NewLogsView(0, "", nil)
	v.SetTurns([]trace.Turn{{
		Number:      1,
		UserLines:   []string{hostile},
		OutputLines: []string{hostile},
		Actions: []trace.ToolSpan{{
			Name: hostile, Snippet: hostile, Input: hostile, ErrorMsg: hostile, FilePath: hostile,
			Content: "line one\n\tindented\x1b[2J", OldString: "x\x1b]0;t\x07\ny", NewString: "p\nq\x1b[31m",
		}},
	}})
	tr := v.Turns()[0]
	a := tr.Actions[0]
	for where, s := range map[string]string{
		"prompt": tr.UserLines[0], "reply": tr.OutputLines[0], "name": a.Name, "snippet": a.Snippet,
		"input": a.Input, "error": a.ErrorMsg, "path": a.FilePath,
	} {
		carries(t, where, s, append(oneLineBad, "\x1b"))
		if s != "abcd e f" {
			t.Errorf("%s = %q, want %q (codes gone, each control character a space)", where, s, "abcd e f")
		}
	}
	// A file's text keeps its lines and indentation; only escape codes go.
	if a.Content != "line one\n\tindented" || a.OldString != "x\ny" || a.NewString != "p\nq" {
		t.Errorf("file text = %q, %q, %q; want lines and tabs kept, escape codes gone", a.Content, a.OldString, a.NewString)
	}
}

func TestLastCol_CleansLastAction(t *testing.T) {
	carries(t, "agents LAST column", lastCol(agent.Agent{LastAction: hostile}), append(oneLineBad, "\x1b"))
}

func TestSessionRow_CleansTitleAndLastAction(t *testing.T) {
	v := NewSessionsView()
	row := v.renderSessionRow(history.Session{ID: "s1", FirstPrompt: hostile, LastAction: hostile, TurnCount: 1}, false, 200)
	carries(t, "session row", row, oneLineBad)
}

func TestPreview_CleansErrorBanner(t *testing.T) {
	p := NewPreviewPane()
	p.SetSize(120, 30)
	_ = p.SetAgent(&agent.Agent{PID: 7, Name: "x", Status: agent.StatusError, LastAction: hostile})
	view := p.View()
	carries(t, "preview", view, []string{"\x1b]", "\x07", "\x1b[2J", "\r"})
	if !strings.Contains(ansi.Strip(view), "ERROR: abcd e f") {
		t.Errorf("preview has no one-line banner %q:\n%s", "ERROR: abcd e f", ansi.Strip(view))
	}
}
