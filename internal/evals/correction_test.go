package evals

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }

// validCorrection is a written correction of turn-7's answer, the first of that turn.
func validCorrection() Correction {
	return Correction{
		Schema: CorrectionSchema, CaseKey: CaseKey("s1", "turn-7", 0),
		SessionID: "s1", TurnID: ptr("turn-7"), Ordinal: 0,
		Harness: "claude-code", Project: "research", CapturedAt: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
		Detector:      Detector{Model: "sonnet", PromptVersion: "detect/1"},
		Request:       "show me the ten sessions",
		WrongResponse: Excerpt{Excerpt: "here they are", TurnID: "turn-7"},
		Said:          Said{Form: FormWritten, Text: "I don't see them"},
		Kind:          KindError,
		FailureType:   ptr("invisible_output"),
		Redaction:     Redaction{ListVersion: "1", Applied: true},
	}
}

func TestCorrection_Valid(t *testing.T) {
	if err := validCorrection().Validate(); err != nil {
		t.Fatalf("a valid correction: %v", err)
	}
	stepRef := validCorrection()
	stepRef.Said = Said{Form: FormStepRef, TurnID: "turn-7", CallID: "call-3"}
	if err := stepRef.Validate(); err != nil {
		t.Errorf("a correction that points at a step: %v", err)
	}
	pref := validCorrection()
	pref.Kind, pref.FailureType = KindPreference, nil
	if err := pref.Validate(); err != nil {
		t.Errorf("a preference with no failure type: %v", err)
	}
	proposed := validCorrection()
	proposed.FailureType = ptr("new:claims_unseen_output")
	if err := proposed.Validate(); err != nil {
		t.Errorf("a proposed failure type: %v", err)
	}
	// A legacy case migrated from continuous learning with no turn id: its legacy key is its identity.
	legacy := validCorrection()
	legacy.TurnID, legacy.WrongResponse.TurnID = nil, ""
	legacy.LegacyKey = ptr(LegacyKey("s1", "show me the ten sessions", "I don't see them"))
	legacy.CaseKey = *legacy.LegacyKey
	if err := legacy.Validate(); err != nil {
		t.Errorf("a legacy case with no turn id: %v", err)
	}
}

func TestCorrection_Invalid(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Correction)
		says   string
	}{
		"unknown schema":           {func(c *Correction) { c.Schema = "correction/v2" }, "schema"},
		"key is not 12 hex":        {func(c *Correction) { c.CaseKey = "XYZ" }, "case_key"},
		"key not from the ids":     {func(c *Correction) { c.CaseKey = CaseKey("s1", "turn-7", 1) }, "case_key"},
		"no session":               {func(c *Correction) { c.SessionID = "" }, "session_id"},
		"no turn and no legacy":    {func(c *Correction) { c.TurnID = nil }, "turn_id"},
		"negative ordinal":         {func(c *Correction) { c.Ordinal = -1 }, "ordinal"},
		"no harness":               {func(c *Correction) { c.Harness = "" }, "harness"},
		"no capture time":          {func(c *Correction) { c.CapturedAt = time.Time{} }, "captured_at"},
		"unknown form":             {func(c *Correction) { c.Said.Form = "spoken" }, "form"},
		"written with no words":    {func(c *Correction) { c.Said.Text = " " }, "text"},
		"step_ref with no turn":    {func(c *Correction) { c.Said = Said{Form: FormStepRef} }, "turn_id"},
		"kind none is not written": {func(c *Correction) { c.Kind = "none" }, "kind"},
		"bad failure type":         {func(c *Correction) { c.FailureType = ptr("Has Spaces") }, "failure_type"},
		"empty proposed type":      {func(c *Correction) { c.FailureType = ptr("new:") }, "failure_type"},
		"bad legacy key":           {func(c *Correction) { c.LegacyKey = ptr("nope") }, "legacy_key"},
	} {
		corr := validCorrection()
		c.change(&corr)
		err := corr.Validate()
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want an error naming %s", name, err, c.says)
		}
	}
}

// The record is the design's JSON: field names as written there, a null turn and failure type kept as null.
func TestCorrection_JSONNames(t *testing.T) {
	c := validCorrection()
	c.FailureType = nil
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{`"schema":"correction/v1"`, `"case_key":`, `"legacy_key":null`, `"turn_id":"turn-7"`,
		`"wrong_response":{"excerpt":"here they are","turn_id":"turn-7"}`, `"correction":{"form":"written","text":"I don't see them"}`,
		`"failure_type":null`, `"redaction":{"list_version":"1","applied":true}`, `"detector":{"model":"sonnet","prompt_version":"detect/1"}`} {
		if !strings.Contains(s, want) {
			t.Errorf("JSON lacks %s:\n%s", want, s)
		}
	}
}
