package views

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zanetworker/aimux/internal/history"
)

func keyRune(k string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)} }

// listed is a session as a scan lists it, in folder dir.
func listed(id, dir string) history.Session {
	now := time.Now()
	return history.Session{ID: id, Provider: "claude", Project: dir, FilePath: dir + "/" + id + ".jsonl", TurnCount: 9, CostUSD: 0.5,
		StartTime: now.Add(-time.Hour), LastActive: now.Add(-time.Hour), Resumable: true, FirstPrompt: "hello " + dir}
}

// y removes the named session from the list, and only it: another row with the
// same id (a copy in another project folder) stays.
func TestSessionsView_DeleteRemovesOnlyTheNamedRow(t *testing.T) {
	v := NewSessionsView()
	v.SetShowAll(true)
	a := listed("11111111-1111-4111-8111-111111111111", "/p/a")
	b := listed(a.ID, "/p/b")
	v.SetSessions([]history.Session{a, b})
	named := v.SelectedSession()
	if named == nil {
		t.Fatal("setup: nothing selected")
	}
	v.Update(keyRune("d"))
	cmd := v.Update(keyRune("y"))
	if cmd == nil {
		t.Fatal("y gave no delete")
	}
	msg, ok := cmd().(SessionDeleteMsg)
	if !ok || msg.Session.FilePath != named.FilePath {
		t.Fatalf("delete = %+v, want %s", msg, named.FilePath)
	}
	if len(v.sessions) != 1 || v.sessions[0].FilePath == named.FilePath {
		t.Errorf("rows left = %+v, want only the other copy", v.sessions)
	}
}

// When a new list no longer holds the session the prompt named, the prompt
// closes: the next key moves the list instead of being taken as "no".
func TestSessionsView_DeletePromptClosesWhenItsSessionGoes(t *testing.T) {
	v := NewSessionsView()
	v.SetShowAll(true)
	a := listed("11111111-1111-4111-8111-111111111111", "/p")
	b := listed("22222222-2222-4222-8222-222222222222", "/p")
	c := listed("33333333-3333-4333-8333-333333333333", "/p")
	v.SetSessions([]history.Session{a, b, c})
	named := *v.SelectedSession()
	v.Update(keyRune("d"))
	var rest []history.Session
	for _, s := range []history.Session{a, b, c} {
		if s.FilePath != named.FilePath {
			rest = append(rest, s)
		}
	}
	v.SetSessions(rest)
	if v.HasActiveInput() {
		t.Error("the prompt stayed open with its session gone")
	}
	// The prompt stays while its session is still listed.
	v.Update(keyRune("d"))
	v.SetSessions(rest)
	if !v.HasActiveInput() {
		t.Error("the prompt closed though its session is still listed")
	}
}

// searchThenDelete opens a content search (F) that returns matches, presses d
// while its result is pending, then delivers the result.
func searchThenDelete(t *testing.T, matches func(named history.Session) []history.ContentMatch) (*SessionsView, history.Session) {
	t.Helper()
	v := NewSessionsView()
	v.SetShowAll(true)
	a := listed("11111111-1111-4111-8111-111111111111", "/p")
	b := listed("22222222-2222-4222-8222-222222222222", "/p")
	v.SetSessions([]history.Session{a, b})
	var named history.Session
	v.SetContentSearch(func(string, string) ([]history.ContentMatch, error) { return matches(named), nil })
	v.Update(keyRune("F"))
	v.Update(keyRune("z"))
	search := v.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if search == nil {
		t.Fatal("setup: no content search started")
	}
	named = *v.SelectedSession()
	v.Update(keyRune("d"))
	if !v.HasActiveInput() {
		t.Fatal("setup: the delete prompt did not open")
	}
	v.HandleContentSearchResult(search().(SessionContentSearchResultMsg))
	return v, named
}

// A search result that leaves the named session off the visible rows closes
// the prompt, and y deletes nothing: the prompt is no longer drawn, so an
// invisible session must not be deleted.
func TestSessionsView_DeletePromptClosesWhenSearchHidesItsSession(t *testing.T) {
	v, _ := searchThenDelete(t, func(history.Session) []history.ContentMatch { return nil })
	if v.HasActiveInput() {
		t.Error("the prompt stayed open with its session hidden by the search")
	}
	if cmd := v.Update(keyRune("y")); cmd != nil {
		if msg, ok := cmd().(SessionDeleteMsg); ok {
			t.Errorf("y deleted %s, hidden by the search", msg.Session.FilePath)
		}
	}
	if len(v.sessions) != 2 {
		t.Errorf("%d sessions left, want both", len(v.sessions))
	}
}

// A search result that keeps the named session visible leaves the prompt, and y deletes it.
func TestSessionsView_DeletePromptStaysWhenSearchKeepsItsSession(t *testing.T) {
	v, named := searchThenDelete(t, func(named history.Session) []history.ContentMatch {
		return []history.ContentMatch{{SessionID: named.ID, FilePath: named.FilePath, Snippet: "[z]"}}
	})
	if !v.HasActiveInput() {
		t.Fatal("the prompt closed though its session is still shown")
	}
	cmd := v.Update(keyRune("y"))
	if cmd == nil {
		t.Fatal("y gave no delete")
	}
	if msg, ok := cmd().(SessionDeleteMsg); !ok || msg.Session.FilePath != named.FilePath {
		t.Errorf("delete = %+v, want %s", msg, named.FilePath)
	}
}

// A search result that shows only another session hides the named one: the
// prompt closes and y deletes neither.
func TestSessionsView_DeletePromptClosesWhenSearchShowsOnlyAnother(t *testing.T) {
	v, named := searchThenDelete(t, func(named history.Session) []history.ContentMatch {
		other := "11111111-1111-4111-8111-111111111111"
		if named.ID == other {
			other = "22222222-2222-4222-8222-222222222222"
		}
		return []history.ContentMatch{{SessionID: other, FilePath: "/p/" + other + ".jsonl", Snippet: "[z]"}}
	})
	if v.HasActiveInput() {
		t.Errorf("the prompt stayed open; %s is hidden by the search", named.FilePath)
	}
	if cmd := v.Update(keyRune("y")); cmd != nil {
		if msg, ok := cmd().(SessionDeleteMsg); ok {
			t.Errorf("y deleted %s", msg.Session.FilePath)
		}
	}
}

// A search result that still shows the named session but ranks another first
// moves the cursor (back to the top row) off it: the highlighted row is no
// longer the one the prompt named, so the prompt closes and y deletes nothing.
func TestSessionsView_DeletePromptClosesWhenSearchReordersItsSession(t *testing.T) {
	v, named := searchThenDelete(t, func(named history.Session) []history.ContentMatch {
		other := "11111111-1111-4111-8111-111111111111"
		if named.ID == other {
			other = "22222222-2222-4222-8222-222222222222"
		}
		return []history.ContentMatch{
			{SessionID: other, FilePath: "/p/" + other + ".jsonl", Snippet: "[z]"},
			{SessionID: named.ID, FilePath: named.FilePath, Snippet: "[z]"},
		}
	})
	if sel := v.SelectedSession(); sel == nil || sel.FilePath == named.FilePath {
		t.Fatalf("setup: selected %+v, want the other session on top", sel)
	}
	if v.HasActiveInput() {
		t.Error("the prompt stayed open while another row is highlighted")
	}
	if cmd := v.Update(keyRune("y")); cmd != nil {
		if msg, ok := cmd().(SessionDeleteMsg); ok {
			t.Errorf("y deleted %s, which is not the highlighted row", msg.Session.FilePath)
		}
	}
}

// Two copies of one transcript (same id, different folders): when the other
// copy becomes the highlighted row, the prompt closes; it named a file, not an id.
func TestSessionsView_DeletePromptClosesWhenAnotherCopyIsHighlighted(t *testing.T) {
	v := NewSessionsView()
	v.SetShowAll(true)
	a := listed("11111111-1111-4111-8111-111111111111", "/p/a")
	b := listed(a.ID, "/p/b")
	v.SetSessions([]history.Session{a, b})
	named := *v.SelectedSession()
	other := a
	if named.FilePath == a.FilePath {
		other = b
	}
	v.Update(keyRune("d"))
	other.Starred = true // a scan finds the other copy pinned: it moves to the top row
	rows := []history.Session{named, other}
	v.SetSessions(rows)
	if sel := v.SelectedSession(); sel == nil || sel.FilePath != other.FilePath {
		t.Fatalf("setup: selected %+v, want the other copy %s", sel, other.FilePath)
	}
	if v.HasActiveInput() {
		t.Error("the prompt stayed open on the other copy")
	}
	if cmd := v.Update(keyRune("y")); cmd != nil {
		if msg, ok := cmd().(SessionDeleteMsg); ok {
			t.Errorf("y deleted %s", msg.Session.FilePath)
		}
	}
}

// y checks the highlighted row itself: if the rows change by a path that does
// not close the prompt (here the path filter is set behind its back, as no key
// can while the prompt is open), y deletes nothing rather than whatever is now
// highlighted.
func TestSessionsView_DeleteYChecksTheHighlightedRow(t *testing.T) {
	v := NewSessionsView()
	v.SetShowAll(true)
	a := listed("11111111-1111-4111-8111-111111111111", "/p/a")
	b := listed("22222222-2222-4222-8222-222222222222", "/p/b")
	v.SetSessions([]history.Session{a, b})
	named := *v.SelectedSession()
	other := a
	if named.FilePath == a.FilePath {
		other = b
	}
	v.Update(keyRune("d"))
	v.dirFilterText = other.Project // only the other folder is shown now
	if sel := v.SelectedSession(); sel == nil || sel.FilePath != other.FilePath {
		t.Fatalf("setup: selected %+v, want %s", sel, other.FilePath)
	}
	if cmd := v.Update(keyRune("y")); cmd != nil {
		if msg, ok := cmd().(SessionDeleteMsg); ok {
			t.Errorf("y deleted %s, not the session the prompt named", msg.Session.FilePath)
		}
	}
}
