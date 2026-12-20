package evals

import (
	"encoding/json"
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

// sized is a valid fix whose JSON line is exactly n bytes.
func sized(t *testing.T, n int) (Fix, []byte) {
	t.Helper()
	f := Fix{Schema: FixSchema, FixID: "big", Kind: KindPattern, FailureType: "scope_to_what_was_given",
		Target: Target{Type: "rule", Path: "/r.md"}, Status: StatusProposed, At: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), By: "owner"}
	f.Text = "x"
	base, _ := json.Marshal(f)
	f.Text = strings.Repeat("x", n-len(base)+1)
	line, _ := json.Marshal(f)
	if len(line) != n {
		t.Fatalf("built a %d-byte line, want %d", len(line), n)
	}
	return f, line
}

// FixHistory: valid fixes read; every other non-empty line is unreadable with its line number, its ids decoded
// when it is whole JSON (escapes included) and its raw text when it is not; a line one byte past the reader's limit
// is unreadable even though it is a valid fix, and a line exactly at the limit is read.
func TestFixHistory(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	_, atLimit := sized(t, maxLine)
	_, overLimit := sized(t, maxLine+1)
	good := `{"schema":"fix/v1","fix_id":"g1","kind":"pattern","case_key":null,"failure_type":"scope_to_what_was_given","target":{"type":"rule","path":"/r.md"},"text":"x","status":"proposed","at":"2026-12-20T10:00:00Z","by":"owner","evidence":{"commit":null,"run_id":null}}`
	content := strings.Join([]string{
		good, // 1: read
		`{"schema":"fix/v1","fix_id":"\u0070\u0031","status":"x"}`, // 2: whole JSON, not a fix
		"",                                      // 3: blank, skipped
		`{"schema":"fix/v1","fix_id":"p1","sta`, // 4: torn
		string(atLimit),                         // 5: read
		string(overLimit),                       // 6: too long
	}, "\n") + "\n"
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "fixes.jsonl"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	all, unreadable, err := s.FixHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].FixID != "g1" || all[1].FixID != "big" {
		t.Errorf("read %d fixes, want g1 and the one at the limit", len(all))
	}
	if len(unreadable) != 3 {
		t.Fatalf("unreadable %+v, want lines 2, 4 and 6", unreadable)
	}
	u2, u4, u6 := unreadable[0], unreadable[1], unreadable[2]
	if u2.Line != 2 || u2.FixID != "p1" || u2.Raw != "" {
		t.Errorf("line 2: %+v, want id p1 decoded and no raw text", u2)
	}
	if u4.Line != 4 || u4.FixID != "" || !strings.Contains(u4.Raw, `"p1"`) {
		t.Errorf("line 4: %+v, want the torn text kept raw", u4)
	}
	if u6.Line != 6 || u6.FixID != "big" {
		t.Errorf("line 6: %+v, want the over-long line unreadable with its id", u6)
	}
	if _, u, _ := (Store{Dir: t.TempDir()}).FixHistory(); u != nil {
		t.Error("no file read as unreadable lines")
	}
}

// appendIf takes a line exactly at the reader's limit and refuses one byte more.
func TestAppendFixIf_SizeLimit(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	always := func(map[string]Fix, []Fix, []Unreadable) bool { return true }
	f, _ := sized(t, maxLine)
	if wrote, err := s.AppendFixIf(f, always); err != nil || !wrote {
		t.Errorf("a line at the limit: wrote %v, err %v", wrote, err)
	}
	g, _ := sized(t, maxLine+1)
	if _, err := s.AppendFixIf(g, always); err == nil {
		t.Error("a line past the limit was written")
	}
}
