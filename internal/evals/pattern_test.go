package evals

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func patternFix(status string) Fix {
	return Fix{Schema: FixSchema, FixID: "f1", Kind: KindPattern, FailureType: "verify_before_concluding",
		Target: Target{Type: "hook", Path: "~/.claude/hooks/verify.sh"}, Text: "check before claiming", Status: status,
		At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), By: "owner"}
}

// A pattern fix answers a failure type, not a case: it needs the type, takes no case, and is never verified or
// regressed (only a case's replay says that).
func TestFix_PatternKind(t *testing.T) {
	if err := patternFix(StatusApplied).Validate(); err != nil {
		t.Errorf("a pattern fix: %v", err)
	}
	withCase := patternFix(StatusApplied)
	key := CaseKey("s1", "1", 0)
	withCase.CaseKey = &key
	noType := patternFix(StatusApplied)
	noType.FailureType = ""
	for name, f := range map[string]Fix{"with a case": withCase, "without a type": noType,
		"verified": patternFix(StatusVerified), "regressed": patternFix(StatusRegressed)} {
		if err := f.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The store keeps its own failure types (missing file: none) and fixes; adding a type twice keeps one.
func TestStore_FailureTypesAndFixes(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "evaluations")}
	if got, err := s.FailureTypes(); err != nil || len(got.Types) != 0 {
		t.Fatalf("no file: %+v, %v", got, err)
	}
	for range 2 {
		if err := s.AddFailureType(FailureType{ID: "claims_unseen_output", Description: "says it showed what it did not"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddFailureType(FailureType{ID: "Not An Id"}); err == nil {
		t.Error("a bad id was added")
	}
	got, err := s.FailureTypes()
	if err != nil || len(got.Types) != 1 || !got.Has("claims_unseen_output") || got.Validate() != nil {
		t.Fatalf("types %+v, %v", got, err)
	}
	if st, err := os.Stat(filepath.Join(s.Dir, "failure-types.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("file: %v, %v", st, err)
	}
	if err := s.AppendFix(patternFix(StatusApplied)); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendFix(patternFix(StatusVerified)); err == nil {
		t.Error("an invalid fix was written")
	}
	fixes, problems, err := s.Fixes()
	if err != nil || len(fixes) != 1 || len(problems) != 0 {
		t.Errorf("fixes %+v, %q, %v", fixes, problems, err)
	}
}

// A pattern fix's failure type must be an id; a record longer than the reader takes is refused on write.
func TestFix_PatternTypeAndLength(t *testing.T) {
	bad := patternFix(StatusApplied)
	bad.FailureType = "Not An Id"
	if err := bad.Validate(); err == nil {
		t.Error("a bad failure type accepted")
	}
	long := patternFix(StatusApplied)
	long.Text = strings.Repeat("x", maxLine+1)
	if err := (Store{Dir: t.TempDir()}).AppendFix(long); err == nil {
		t.Error("a line the reader would skip was written")
	}
}
