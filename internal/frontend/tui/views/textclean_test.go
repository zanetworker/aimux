package views

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/zanetworker/aimux/internal/agent"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/trace"
)

// fillStrings sets every exported string in v (nested structs, pointers and slices included, a slice
// given one element) to s, and returns how many it set.
func fillStrings(v reflect.Value, s string) int {
	n := 0
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			v.SetString(s)
			n++
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				n += fillStrings(v.Field(i), s)
			}
		}
	case reflect.Pointer:
		if v.CanSet() {
			v.Set(reflect.New(v.Type().Elem()))
			n += fillStrings(v.Elem(), s)
		}
	case reflect.Slice:
		if v.CanSet() {
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			n += fillStrings(v.Index(0), s)
		}
	}
	return n
}

// dirtyStrings lists the path of every exported string in v that still carries an escape or control
// character (a newline or tab is allowed only in a field that keeps its lines).
func dirtyStrings(v reflect.Value, path string, keep bool) []string {
	var bad []string
	switch v.Kind() {
	case reflect.String:
		for _, r := range v.String() {
			if r == 0x1b || (isControl(r) && (!keep || (r != '\n' && r != '\t'))) {
				return []string{path + "=" + strings.ReplaceAll(v.String(), "\x1b", "ESC")}
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			if f.IsExported() {
				bad = append(bad, dirtyStrings(v.Field(i), path+"."+f.Name, keepsLines[f.Name])...)
			}
		}
	case reflect.Pointer:
		if !v.IsNil() {
			bad = append(bad, dirtyStrings(v.Elem(), path, keep)...)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			bad = append(bad, dirtyStrings(v.Index(i), path+"[]", keep)...)
		}
	}
	return bad
}

func isControl(r rune) bool { return r < 0x20 || (r >= 0x7f && r < 0xa0) }

// Every string field of a turn, the trace view's drawn copy, is cleaned, including any field added
// later: this fails the day a new text field of a turn would reach the screen uncleaned.
func TestShownCopy_CleansEveryStringField(t *testing.T) {
	for name, sample := range map[string]any{"trace.Turn": &trace.Turn{}} {
		v := reflect.ValueOf(sample).Elem()
		if n := fillStrings(v, hostile); n == 0 {
			t.Fatalf("%s: no string fields filled", name)
		}
		cleaned := reflect.ValueOf(shownCopy(v.Interface()))
		if bad := dirtyStrings(cleaned, name, false); len(bad) > 0 {
			t.Errorf("%s fields still carry escape or control characters:\n  %s", name, strings.Join(bad, "\n  "))
		}
		// The original is untouched: callers' data (export, actions) stays as it was.
		if bad := dirtyStrings(v, name, false); len(bad) == 0 {
			t.Errorf("%s: shownCopy changed the original", name)
		}
	}
}

func TestShownCopy_KeepsLinesOnlyWhereTheyMatter(t *testing.T) {
	got := shownCopy(trace.ToolSpan{Content: "a\n\tb\x1b[2J", Snippet: "a\nb"}).(trace.ToolSpan)
	if got.Content != "a\n\tb" || got.Snippet != "a b" {
		t.Errorf("content %q, snippet %q; want %q and %q", got.Content, got.Snippet, "a\n\tb", "a b")
	}
}

// Export reads the turns as parsed; only what is drawn is cleaned.
func TestSetTurns_ExportGetsTheTurnsAsParsed(t *testing.T) {
	v := NewLogsView(0, "", nil)
	v.SetTurns([]trace.Turn{{Number: 1, UserLines: []string{hostile}}})
	if got := v.Turns()[0].UserLines[0]; got != hostile {
		t.Errorf("Turns() = %q, want the parsed text %q", got, hostile)
	}
	if got := v.shownTurns()[0].UserLines[0]; got != "abcd e f" {
		t.Errorf("drawn text = %q, want %q", got, "abcd e f")
	}
}

func TestSetAgentsAndSessions_DrawCleanedText(t *testing.T) {
	a := NewAgentsView()
	a.SetAgents([]agent.Agent{{PID: 1, Name: hostile, GitBranch: hostile, Model: hostile, LastAction: hostile}})
	view := a.View()
	carries(t, "agents view", view, []string{"\x1b]", "\x07", "\x1b[2J", "\r"})
	if strings.Count(ansi.Strip(view), "abcd e f") < 2 {
		t.Errorf("agents view does not show the cleaned name and branch on their row:\n%s", ansi.Strip(view))
	}

	s := NewSessionsView()
	s.SetSize(200, 30)
	now := time.Now()
	s.SetSessions([]history.Session{{ID: "s1", Provider: "claude", Project: "/p", StartTime: now.Add(-time.Hour), LastActive: now,
		FirstPrompt: hostile, LastAction: hostile, GitBranch: hostile, TurnCount: 10}})
	sv := s.View()
	carries(t, "sessions view", sv, []string{"\x1b]", "\x07", "\x1b[2J", "\r"})
	if !strings.Contains(ansi.Strip(sv), "abcd e f") {
		t.Errorf("sessions view does not show the cleaned title (an empty list proves nothing):\n%s", ansi.Strip(sv))
	}
}

// A pointer inside what a view draws is followed, and the caller's value behind it is left alone.
func TestShownCopy_FollowsPointers(t *testing.T) {
	orig := &trace.ToolSpan{Name: hostile}
	got := shownCopy(struct{ Step *trace.ToolSpan }{orig}).(struct{ Step *trace.ToolSpan })
	if got.Step.Name != "abcd e f" {
		t.Errorf("name behind pointer = %q, want %q", got.Step.Name, "abcd e f")
	}
	if orig.Name != hostile {
		t.Errorf("the caller's value changed: %q", orig.Name)
	}
}

// A search hit's snippet is transcript text too: it is drawn cleaned.
func TestContentSearchSnippet_IsCleaned(t *testing.T) {
	v := NewSessionsView()
	v.HandleContentSearchResult(SessionContentSearchResultMsg{Matches: []history.ContentMatch{{SessionID: "s1", Snippet: hostile}}})
	if got := v.ContentSearchSnippet("s1"); got != "abcd e f" {
		t.Errorf("snippet = %q, want %q", got, "abcd e f")
	}
}

// The lists act on what they were given (resume, delete, cleanup compare prompts and paths), so only
// the drawn text is cleaned: the selected item is the caller's, byte for byte.
func TestSetAgentsAndSessions_ActOnTheDataGiven(t *testing.T) {
	a := NewAgentsView()
	a.SetAgents([]agent.Agent{{PID: 1, Name: hostile, SessionFile: "/x/\x1bodd.jsonl"}})
	if got := a.Selected(); got == nil || got.Name != hostile || got.SessionFile != "/x/\x1bodd.jsonl" {
		t.Errorf("selected agent = %+v, want the data as given", got)
	}
	s := NewSessionsView()
	now := time.Now()
	s.SetSessions([]history.Session{{ID: "s1", Provider: "claude", Project: "/p", StartTime: now.Add(-time.Hour), LastActive: now,
		FirstPrompt: hostile, FilePath: "/x/\x1bodd.jsonl", TurnCount: 10}})
	if got := s.SelectedSession(); got == nil || got.FirstPrompt != hostile || got.FilePath != "/x/\x1bodd.jsonl" {
		t.Errorf("selected session = %+v, want the data as given", got)
	}
}
