package evals

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Notes are appended and read back in order; a note with no text, a bad type id or text past the limit is refused
// and nothing is written; a torn line is reported and the rest are read.
func TestNotes_AppendAndRead(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	note := func(id, typ, text string) Note {
		return Note{Schema: NoteSchema, NoteID: id, FailureType: typ, Text: text, At: at, By: "owner"}
	}
	for _, n := range []Note{note("n1", "scope_to_what_was_given", "a hook, not a skill"), note("n2", "scope_to_what_was_given", "every project")} {
		if err := s.AppendNote(n); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []Note{note("n3", "scope_to_what_was_given", "  "), note("n4", "Not A Type", "x"),
		note("n5", "scope_to_what_was_given", strings.Repeat("é", 2001)), note("", "scope_to_what_was_given", "x")} {
		if err := s.AppendNote(bad); err == nil {
			t.Errorf("note %q (%q, %d runes) was accepted", bad.NoteID, bad.FailureType, len([]rune(bad.Text)))
		}
	}
	got, problems, err := s.Notes()
	if err != nil || len(problems) != 0 || len(got) != 2 || got[0].NoteID != "n1" || got[1].Text != "every project" {
		t.Fatalf("notes %+v, problems %q, err %v", got, problems, err)
	}
	// 2000 runes exactly is the limit, and is kept.
	if err := s.AppendNote(note("n6", "scope_to_what_was_given", strings.Repeat("é", 2000))); err != nil {
		t.Errorf("a 2000-rune note was refused: %v", err)
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, "notes.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"schema":"note/v1","torn`)
	_ = f.Close()
	if err := s.AppendNote(note("n7", "scope_to_what_was_given", "after the tear")); err != nil {
		t.Fatal(err)
	}
	got, problems, _ = s.Notes()
	if len(got) != 4 || got[3].NoteID != "n7" || len(problems) != 1 {
		t.Errorf("after a torn line: %d notes, problems %q; want 4 and one problem", len(got), problems)
	}
}

// A store with no notes file reads as no notes.
func TestNotes_NoFile(t *testing.T) {
	got, problems, err := Store{Dir: t.TempDir()}.Notes()
	if err != nil || len(got) != 0 || len(problems) != 0 {
		t.Errorf("got %v, %q, %v", got, problems, err)
	}
}
