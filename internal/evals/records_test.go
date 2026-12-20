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

// Review round 1: the rules a contract needs that the first version let through.
func TestContracts_ReviewRound1(t *testing.T) {
	// A restore undoes a decision on its own case only: naming another case's decision changes nothing.
	a, b := CaseKey("s", "t1", 0), CaseKey("s", "t2", 0)
	got := Excluded([]Exclusion{
		{Schema: ExclusionSchema, DecisionID: "d1", CaseKey: a, At: at},
		{Schema: ExclusionSchema, DecisionID: "d2", CaseKey: b, At: at, Restores: ptr("d1")},
	})
	if !got[a] {
		t.Error("a restore on another case undid this case's exclusion")
	}
	// A tip answers no case, so it can never be verified or regressed by one.
	tip := Fix{Schema: FixSchema, FixID: "t1", Kind: KindTip, Target: Target{Type: "knowledge", Path: "k.md"}, Text: "x", At: at, By: "me"}
	for _, s := range []string{StatusVerified, StatusRegressed} {
		tip.Status = s
		if err := tip.Validate(); err == nil || !strings.Contains(err.Error(), "status") {
			t.Errorf("tip %s: %v; want refused", s, err)
		}
	}
	// Version 1 is the first version.
	if err := (FailureTypes{Schema: FailureTypesSchema, Version: 1}).Validate(); err != nil {
		t.Errorf("version 1: %v", err)
	}
}

func TestCorrection_ReviewRound1(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Correction)
		says   string
	}{
		"empty turn id":            {func(c *Correction) { c.TurnID = ptr(""); c.CaseKey = CaseKey("s1", "", 0) }, "turn_id"},
		"newline in session id":    {func(c *Correction) { c.SessionID = "s1\nx"; c.CaseKey = CaseKey("s1\nx", "turn-7", 0) }, "session_id"},
		"newline in turn id":       {func(c *Correction) { c.TurnID = ptr("t\n1"); c.CaseKey = CaseKey("s1", "t\n1", 0) }, "turn_id"},
		"no request":               {func(c *Correction) { c.Request = "" }, "request"},
		"no detector model":        {func(c *Correction) { c.Detector.Model = "" }, "detector"},
		"no detector prompt":       {func(c *Correction) { c.Detector.PromptVersion = "" }, "detector"},
		"legacy key is not its id": {func(c *Correction) { c.TurnID = nil; c.LegacyKey = ptr(CaseKey("o", "t", 0)) }, "legacy_key"},
	} {
		corr := validCorrection()
		c.change(&corr)
		if err := corr.Validate(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want an error naming %s", name, err, c.says)
		}
	}
}

// A line over the size limit is reported and skipped; the lines after it are still read.
func TestReadLines_OversizedLineIsSkipped(t *testing.T) {
	key := CaseKey("s", "t", 0)
	line := func(id string) string {
		return `{"schema":"exclusion/v1","decision_id":"` + id + `","case_key":"` + key + `","at":"2026-12-19T12:00:00Z"}`
	}
	huge := `{"schema":"exclusion/v1","reason":"` + strings.Repeat("x", maxLine) + `"}`
	got, problems := ReadLines[Exclusion](strings.NewReader(line("d1") + "\n" + huge + "\n" + line("d3") + "\n"))
	if len(got) != 2 || got[1].DecisionID != "d3" {
		t.Fatalf("records %+v; want d1 and d3", got)
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "line 2:") || !strings.Contains(problems[0], "longer than") {
		t.Fatalf("problems %q", problems)
	}
	// A line exactly at the limit is read.
	exact := line("d4")
	exact = exact[:len(exact)-1] + `,"reason":"` + strings.Repeat("y", maxLine-len(exact)-12) + `"}`
	if len(exact) != maxLine {
		t.Fatalf("test line is %d bytes, want %d", len(exact), maxLine)
	}
	if got, problems := ReadLines[Exclusion](strings.NewReader(exact)); len(got) != 1 || len(problems) != 0 {
		t.Fatalf("a line at the limit: %d records, problems %q", len(got), problems)
	}
	// A last line with no newline is read too.
	if got, _ := ReadLines[Exclusion](strings.NewReader(line("d5"))); len(got) != 1 {
		t.Fatal("a last line with no newline was lost")
	}
}

// A line exactly at the limit that ends in "\r\n" is still read: the line break does not count.
func TestReadLines_LimitWithCRLF(t *testing.T) {
	key := CaseKey("s", "t", 0)
	line := `{"schema":"exclusion/v1","decision_id":"d1","case_key":"` + key + `","at":"2026-12-19T12:00:00Z"}`
	line = line[:len(line)-1] + `,"reason":"` + strings.Repeat("y", maxLine-len(line)-12) + `"}`
	if len(line) != maxLine {
		t.Fatalf("test line is %d bytes, want %d", len(line), maxLine)
	}
	got, problems := ReadLines[Exclusion](strings.NewReader(line + "\r\n" + line + "\r\n"))
	if len(got) != 2 || len(problems) != 0 {
		t.Fatalf("%d records, problems %q; want both lines read", len(got), problems)
	}
}

// A fix aimux proposes carries its reason, the cases it answers, and for a hook what the hook checks; once applied it
// carries when it took effect and what changed. Migrated fixes, which have none of these, stay valid.
func TestFix_ProposalRules(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	commit := "abc1234"
	proposal := func() Fix {
		return Fix{Schema: FixSchema, FixID: "f1", Kind: KindPattern, FailureType: "scope_to_what_was_given",
			Target: Target{Type: "rule", Path: "/h/.claude/rules/scope.md"}, Text: "say what was given", Status: StatusProposed,
			At: at, By: ByPropose, Why: "spans 13 projects", Cases: []string{"aaaaaaaaaaaa"}}
	}
	cases := []struct {
		name string
		edit func(*Fix)
		want string // "" means valid
	}{
		{"complete proposal", func(*Fix) {}, ""},
		{"no why", func(f *Fix) { f.Why = "" }, "why"},
		{"no cases", func(f *Fix) { f.Cases = nil }, "cases"},
		{"hook without its spec", func(f *Fix) { f.Target.Type = "hook" }, "hook"},
		{"hook with its spec", func(f *Fix) {
			f.Target.Type = "hook"
			f.Hook = &Hook{Trigger: "PreToolUse Write", Condition: "claim with no source", FalsePositives: "quotes"}
		}, ""},
		{"hook spec missing its condition", func(f *Fix) {
			f.Target.Type = "hook"
			f.Hook = &Hook{Trigger: "PreToolUse Write", FalsePositives: "quotes"}
		}, "hook"},
		{"a change with no path", func(f *Fix) { f.Changes = []Change{{Target: Target{Type: "rule"}, Text: "x"}} }, "change"},
		{"a change of an unknown type", func(f *Fix) { f.Changes = []Change{{Target: Target{Type: "wiki", Path: "/p"}, Text: "x"}} }, "change 1"},
		{"a second change with no text", func(f *Fix) {
			f.Changes = []Change{{Target: Target{Type: "rule", Path: "/a"}, Text: "x"}, {Target: Target{Type: "rule", Path: "/b"}}}
		}, "change 2"},
		{"applied without when", func(f *Fix) { f.Status = StatusApplied }, "applied"},
		{"applied without what changed", func(f *Fix) { f.Status = StatusApplied; f.Applied = &Applied{At: at} }, "what changed"},
		{"applied with what changed", func(f *Fix) { f.Status = StatusApplied; f.Applied = &Applied{At: at, What: "added the rule"} }, ""},
		{"applied with a commit", func(f *Fix) {
			f.Status = StatusApplied
			f.Applied = &Applied{At: at}
			f.Evidence.Commit = &commit
		}, ""},
		{"migrated applied line", func(f *Fix) {
			*f = Fix{Schema: FixSchema, FixID: "m1", Kind: KindPattern, FailureType: "scope_to_what_was_given",
				Target: Target{Type: "skill", Path: "/h/s/SKILL.md"}, Text: "x", Status: StatusApplied, At: at, By: "cl"}
		}, ""},
	}
	for _, c := range cases {
		f := proposal()
		c.edit(&f)
		err := f.Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: error %v, want one naming %q", c.name, err, c.want)
		}
	}
}

// A proposal needs text, and each case key must be a case key.
func TestFix_ProposalTextAndCaseKeys(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	f := Fix{Schema: FixSchema, FixID: "f1", Kind: KindPattern, FailureType: "scope_to_what_was_given",
		Target: Target{Type: "rule", Path: "/r.md"}, Text: "  ", Status: StatusProposed, At: at, By: ByPropose,
		Why: "w", Cases: []string{"aaaaaaaaaaaa"}}
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "text") {
		t.Errorf("blank text: %v", err)
	}
	f.Text, f.Cases = "x", []string{"not-a-key"}
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "case") {
		t.Errorf("bad case key: %v", err)
	}
	blank := " "
	f.Cases, f.Status, f.Applied, f.Evidence.Commit = []string{"aaaaaaaaaaaa"}, StatusApplied, &Applied{At: at}, &blank
	if err := f.Validate(); err == nil {
		t.Error("a blank commit passed as evidence")
	}
}
