package evals

import (
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

// An exclusion takes a case out of the suite; a later line can restore it by naming the decision it undoes. Readers
// skip excluded cases; the suite itself is never edited.
func TestExcluded(t *testing.T) {
	a, b := CaseKey("s", "t1", 0), CaseKey("s", "t2", 0)
	decisions := []Exclusion{
		{Schema: ExclusionSchema, DecisionID: "d1", CaseKey: a, Reason: "not a real mistake", At: at},
		{Schema: ExclusionSchema, DecisionID: "d2", CaseKey: b, Reason: "duplicate", At: at},
		{Schema: ExclusionSchema, DecisionID: "d3", CaseKey: b, At: at, Restores: ptr("d2")},
		{Schema: ExclusionSchema, DecisionID: "d4", CaseKey: a, At: at, Restores: ptr("unknown")}, // restores nothing
	}
	got := Excluded(decisions)
	if !got[a] || got[b] || len(got) != 1 {
		t.Fatalf("excluded %v; want only %s (b was restored)", got, a)
	}
	// Excluded twice and restored once: still excluded.
	twice := append(decisions[:1:1], Exclusion{Schema: ExclusionSchema, DecisionID: "d5", CaseKey: a, At: at},
		Exclusion{Schema: ExclusionSchema, DecisionID: "d6", CaseKey: a, At: at, Restores: ptr("d1")})
	if !Excluded(twice)[a] {
		t.Error("a case excluded by two decisions, one restored, should stay excluded")
	}
	if len(Excluded(nil)) != 0 {
		t.Error("no decisions, no exclusions")
	}
}

func TestExclusion_Validate(t *testing.T) {
	ok := Exclusion{Schema: ExclusionSchema, DecisionID: "d1", CaseKey: CaseKey("s", "t", 0), Reason: "x", At: at}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(*Exclusion)
		says   string
	}{
		"schema":          {func(e *Exclusion) { e.Schema = "x" }, "schema"},
		"no decision id":  {func(e *Exclusion) { e.DecisionID = "" }, "decision_id"},
		"bad key":         {func(e *Exclusion) { e.CaseKey = "k" }, "case_key"},
		"no time":         {func(e *Exclusion) { e.At = time.Time{} }, "at"},
		"restores itself": {func(e *Exclusion) { e.Restores = ptr("d1") }, "restores"},
	} {
		e := ok
		c.change(&e)
		if err := e.Validate(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want an error naming %s", name, err, c.says)
		}
	}
}

// Each status change of a fix is a new line with the same fix_id; the latest line wins.
func TestLatestFixes(t *testing.T) {
	key := CaseKey("s", "t", 0)
	f := Fix{Schema: FixSchema, FixID: "f1", Kind: KindFix, CaseKey: &key, Target: Target{Type: "rule", Path: "CLAUDE.md"},
		Text: "restate tool output", Status: StatusProposed, At: at, By: "detector"}
	approved, applied := f, f
	approved.Status, approved.At = StatusApproved, at.Add(time.Hour)
	applied.Status, applied.At = StatusApplied, at.Add(2*time.Hour)
	tip := Fix{Schema: FixSchema, FixID: "t1", Kind: KindTip, Target: Target{Type: "knowledge", Path: "k.md"}, Text: "x",
		Status: StatusApproved, At: at, By: "me"}
	got := LatestFixes([]Fix{f, approved, tip, applied})
	if len(got) != 2 || got["f1"].Status != StatusApplied || got["t1"].Status != StatusApproved {
		t.Fatalf("latest %+v", got)
	}
}

func TestFix_Validate(t *testing.T) {
	key := CaseKey("s", "t", 0)
	ok := Fix{Schema: FixSchema, FixID: "f1", Kind: KindFix, CaseKey: &key, Target: Target{Type: "skill", Path: "x/SKILL.md"},
		Text: "t", Status: StatusProposed, At: at, By: "me"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	tip := ok
	tip.Kind, tip.CaseKey = KindTip, nil
	if err := tip.Validate(); err != nil {
		t.Errorf("a tip with no case: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*Fix)
		says   string
	}{
		"schema":              {func(f *Fix) { f.Schema = "x" }, "schema"},
		"no fix id":           {func(f *Fix) { f.FixID = "" }, "fix_id"},
		"unknown kind":        {func(f *Fix) { f.Kind = "patch" }, "kind"},
		"fix with no case":    {func(f *Fix) { f.CaseKey = nil }, "case_key"},
		"tip with a case":     {func(f *Fix) { f.Kind = KindTip }, "case_key"},
		"bad case key":        {func(f *Fix) { f.CaseKey = ptr("zz") }, "case_key"},
		"unknown target":      {func(f *Fix) { f.Target.Type = "prompt" }, "target"},
		"target with no path": {func(f *Fix) { f.Target.Path = "" }, "target"},
		"unknown status":      {func(f *Fix) { f.Status = "done" }, "status"},
		"no time":             {func(f *Fix) { f.At = time.Time{} }, "at"},
	} {
		f := ok
		c.change(&f)
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want an error naming %s", name, err, c.says)
		}
	}
}

func TestFailureTypes_Validate(t *testing.T) {
	ok := FailureTypes{Schema: FailureTypesSchema, Version: 22, Types: []FailureType{
		{ID: "verify_before_concluding", Description: "d", Examples: []string{CaseKey("s", "t", 0)}, Share: true},
		{ID: "invisible_output", Description: "d"},
	}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if !ok.Has("invisible_output") || ok.Has("missing") {
		t.Error("Has answers wrong")
	}
	for name, c := range map[string]struct {
		change func(*FailureTypes)
		says   string
	}{
		"schema":       {func(f *FailureTypes) { f.Schema = "x" }, "schema"},
		"no version":   {func(f *FailureTypes) { f.Version = 0 }, "version"},
		"duplicate id": {func(f *FailureTypes) { f.Types = append(f.Types, FailureType{ID: "invisible_output"}) }, "twice"},
		"bad id":       {func(f *FailureTypes) { f.Types[1].ID = "Bad Id" }, "id"},
		"bad example":  {func(f *FailureTypes) { f.Types[0].Examples = []string{"nope"} }, "example"},
	} {
		f := FailureTypes{Schema: ok.Schema, Version: ok.Version, Types: append([]FailureType(nil), ok.Types...)}
		f.Types[0].Examples = append([]string(nil), ok.Types[0].Examples...)
		c.change(&f)
		if err := f.Validate(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want an error naming %s", name, err, c.says)
		}
	}
}

// One reader for every JSON Lines contract: valid records in order; a torn line, a line of another schema, or one
// that breaks the contract is reported with its line number and skipped, never fatal.
func TestReadLines(t *testing.T) {
	key := CaseKey("s", "t", 0)
	input := strings.Join([]string{
		`{"schema":"exclusion/v1","decision_id":"d1","case_key":"` + key + `","reason":"r","at":"2026-12-19T12:00:00Z"}`,
		`{"schema":"exclusion/v1","decision_id":"d2","case_key`, // torn
		``,
		`{"schema":"exclusion/v2","decision_id":"d3","case_key":"` + key + `","at":"2026-12-19T12:00:00Z"}`,
		`{"schema":"exclusion/v1","decision_id":"","case_key":"` + key + `","at":"2026-12-19T12:00:00Z"}`,
		`{"schema":"exclusion/v1","decision_id":"d4","case_key":"` + key + `","at":"2026-12-19T13:00:00Z","restores":"d1"}`,
	}, "\n")
	got, problems := ReadLines[Exclusion](strings.NewReader(input))
	if len(got) != 2 || got[0].DecisionID != "d1" || got[1].DecisionID != "d4" {
		t.Fatalf("records %+v", got)
	}
	if len(problems) != 3 || !strings.HasPrefix(problems[0], "line 2:") || !strings.HasPrefix(problems[1], "line 4:") ||
		!strings.HasPrefix(problems[2], "line 5:") {
		t.Fatalf("problems %q; want lines 2, 4 and 5", problems)
	}
}
