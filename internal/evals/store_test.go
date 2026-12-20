package evals

import (
	"os"
	"path/filepath"
	"strings"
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

// A file whose last line has no line break (a crash mid-write) gets one before new corrections, so a new line is
// never glued to a torn one; two runs at once are refused.
func TestStore_ReviewRound(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "corrections.jsonl"), []byte(`{"schema":"correction/v1","torn`), 0o600); err != nil {
		t.Fatal(err)
	}
	if added, err := s.AppendCorrections([]Correction{validCorrection()}); err != nil || added != 1 {
		t.Fatalf("added %d, %v", added, err)
	}
	got, problems, _ := s.Corrections()
	if len(got) != 1 || len(problems) != 1 {
		t.Fatalf("after a torn line: %d corrections, problems %q; want the new one read and the torn one reported", len(got), problems)
	}
	unlock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(); err == nil || !strings.Contains(err.Error(), "another") {
		t.Errorf("a second lock: %v; want refused", err)
	}
	unlock()
	again, err := s.Lock()
	if err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	again()
}

// AppendFixIf writes only when the check passes against the fixes on file, under the fixes lock, and ends a torn
// last line before writing.
func TestAppendFixIf(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	fix := func(id string) Fix {
		return Fix{Schema: FixSchema, FixID: id, Kind: KindPattern, FailureType: "scope_to_what_was_given",
			Target: Target{Type: "rule", Path: "/r.md"}, Text: "x", Status: StatusProposed, At: at, By: "owner"}
	}
	wrote, err := s.AppendFixIf(fix("f1"), func(latest map[string]Fix, all []Fix, _ []Unreadable) bool { return len(all) == 0 })
	if err != nil || !wrote {
		t.Fatalf("first: wrote %v, err %v", wrote, err)
	}
	wrote, err = s.AppendFixIf(fix("f2"), func(latest map[string]Fix, all []Fix, _ []Unreadable) bool { return len(all) == 0 })
	if err != nil || wrote {
		t.Fatalf("a failing check wrote: %v, %v", wrote, err)
	}
	if _, err := s.AppendFixIf(Fix{FixID: "bad"}, func(map[string]Fix, []Fix, []Unreadable) bool { return true }); err == nil {
		t.Error("an invalid fix was accepted")
	}
	f, _ := os.OpenFile(filepath.Join(s.Dir, "fixes.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"schema":"fix/v1","torn`)
	_ = f.Close()
	wrote, err = s.AppendFixIf(fix("f3"), func(latest map[string]Fix, all []Fix, _ []Unreadable) bool { _, ok := latest["f1"]; return ok })
	if err != nil || !wrote {
		t.Fatalf("after a tear: wrote %v, err %v", wrote, err)
	}
	got, problems, _ := s.Fixes()
	if len(got) != 2 || got[1].FixID != "f3" || len(problems) != 1 {
		t.Errorf("fixes %d, problems %q; want f1, f3 and one torn line", len(got), problems)
	}
}
