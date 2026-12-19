package evals

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// New corrections are appended once each, by case key; the file is the owner's alone (0600 in a 0700 folder).
func TestStore_AppendOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "evaluations")
	s := Store{Dir: dir}
	a := validCorrection()
	b := validCorrection()
	b.Ordinal, b.CaseKey = 1, CaseKey("s1", "turn-7", 1)
	added, err := s.AppendCorrections([]Correction{a, b, a})
	if err != nil || added != 2 {
		t.Fatalf("added %d, err %v; want 2", added, err)
	}
	if added, err := s.AppendCorrections([]Correction{b}); err != nil || added != 0 {
		t.Fatalf("again: added %d, err %v; want 0", added, err)
	}
	got, problems, err := s.Corrections()
	if err != nil || len(problems) != 0 || len(got) != 2 || got[0].CaseKey != a.CaseKey || got[1].CaseKey != b.CaseKey {
		t.Fatalf("read back %d, problems %q, err %v", len(got), problems, err)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "corrections.jsonl"): 0o600} {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: mode %v, err %v; want %v", path, st.Mode().Perm(), err, want)
		}
	}
	// No file yet: no corrections and no error.
	if got, _, err := (Store{Dir: filepath.Join(t.TempDir(), "none")}).Corrections(); err != nil || len(got) != 0 {
		t.Errorf("no file: %d, %v", len(got), err)
	}
}

// A session is read again only when its transcript changed since the detector last read it.
func TestStore_Seen(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if s.Seen("s1", 100, at) {
		t.Fatal("seen before it was marked")
	}
	if err := s.MarkSeen("s1", 100, at); err != nil {
		t.Fatal(err)
	}
	if !s.Seen("s1", 100, at) || s.Seen("s1", 120, at) || s.Seen("s1", 100, at.Add(time.Second)) || s.Seen("s2", 100, at) {
		t.Error("Seen answers wrong")
	}
	// A second store over the same folder reads what the first marked.
	if !(Store{Dir: s.Dir}).Seen("s1", 100, at) {
		t.Error("the mark did not persist")
	}
}
