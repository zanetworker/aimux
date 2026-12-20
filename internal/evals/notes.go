package evals

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NoteSchema is the schema of a line of notes.jsonl.
const NoteSchema = "note/v1"

// maxNoteRunes is the longest note kept.
const maxNoteRunes = 2000

// Note is something the owner wrote about a failure type, for the next proposal to answer. It belongs to the type,
// not to a draft, so notes carry from one draft to the next.
type Note struct {
	Schema      string    `json:"schema"`
	NoteID      string    `json:"note_id"`
	FailureType string    `json:"failure_type"`
	Text        string    `json:"text"`
	At          time.Time `json:"at"`
	By          string    `json:"by"`
}

// Validate checks a note line.
func (n Note) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if n.Schema != NoteSchema {
		bad("schema %q, want %q", n.Schema, NoteSchema)
	}
	if n.NoteID == "" {
		bad("note_id is empty")
	}
	if !typePattern.MatchString(n.FailureType) {
		bad("failure_type %q is not a failure type id", n.FailureType)
	}
	switch runes := len([]rune(n.Text)); {
	case strings.TrimSpace(n.Text) == "":
		bad("the note has no text")
	case runes > maxNoteRunes:
		bad("the note is %d characters, longer than %d", runes, maxNoteRunes)
	}
	if n.At.IsZero() {
		bad("at is not set")
	}
	return errors.Join(errs...)
}

func (s Store) notesPath() string { return filepath.Join(s.Dir, "notes.jsonl") }

// Notes reads every note line, and the lines that could not be read.
func (s Store) Notes() ([]Note, []string, error) {
	f, err := os.Open(s.notesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read notes: %w", err)
	}
	defer func() { _ = f.Close() }()
	got, problems := ReadLines[Note](f)
	return got, problems, nil
}

// AppendNote appends one valid note line.
func (s Store) AppendNote(n Note) error {
	if err := n.Validate(); err != nil {
		return fmt.Errorf("note %s: %w", n.NoteID, err)
	}
	line, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("encode note: %w", err)
	}
	if err := s.appendLines(s.notesPath(), [][]byte{line}); err != nil {
		return fmt.Errorf("write note: %w", err)
	}
	return nil
}
