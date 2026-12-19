package evals

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// CorrectionSchema is the version of a correction record this package reads and writes.
const CorrectionSchema = "correction/v1"

// The forms a correction takes: the owner's own words, or a pointer at the step he corrected.
const (
	FormWritten = "written"
	FormStepRef = "step_ref"
)

// The kinds of correction. A detector's "none" (nothing was corrected) is never written.
const (
	KindError      = "error"
	KindPreference = "preference"
)

var (
	keyPattern  = regexp.MustCompile(`^[0-9a-f]{12}$`)
	typePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

// Correction is one place where the owner corrected an agent, found in a finished transcript: one line of
// corrections.jsonl.
type Correction struct {
	Schema string `json:"schema"`
	// CaseKey is CaseKey(SessionID, *TurnID, Ordinal); for a legacy case with no turn id it is its LegacyKey.
	CaseKey   string  `json:"case_key"`
	LegacyKey *string `json:"legacy_key"`
	SessionID string  `json:"session_id"`
	// TurnID is the turn whose answer was corrected; nil only for a legacy case migrated without one.
	TurnID        *string   `json:"turn_id"`
	Ordinal       int       `json:"ordinal"`
	Harness       string    `json:"harness"`
	Project       string    `json:"project"`
	CapturedAt    time.Time `json:"captured_at"`
	Detector      Detector  `json:"detector"`
	Request       string    `json:"request"`
	WrongResponse Excerpt   `json:"wrong_response"`
	Said          Said      `json:"correction"`
	Kind          string    `json:"kind"`
	// FailureType is a failure type's id, "new:<name>" for a type the detector proposes, or nil.
	FailureType *string   `json:"failure_type"`
	Skills      []string  `json:"skills,omitempty"`
	Tools       []string  `json:"tools,omitempty"`
	Redaction   Redaction `json:"redaction"`
}

// Detector names what found a correction, so a change of model or prompt can be told apart in the results.
type Detector struct {
	Model         string `json:"model"`
	PromptVersion string `json:"prompt_version"`
}

// Excerpt is part of the answer that was corrected.
type Excerpt struct {
	Excerpt string `json:"excerpt"`
	TurnID  string `json:"turn_id,omitempty"`
}

// Said is the correction itself: the owner's words (FormWritten), or the step he pointed at (FormStepRef: a turn,
// and a tool call in it when he named one).
type Said struct {
	Form   string `json:"form"`
	Text   string `json:"text,omitempty"`
	TurnID string `json:"turn_id,omitempty"`
	CallID string `json:"call_id,omitempty"`
}

// Redaction says which redaction list was applied to the record's text before it was written.
type Redaction struct {
	ListVersion string `json:"list_version"`
	Applied     bool   `json:"applied"`
}

// Validate checks a correction against the contract and returns every rule it breaks, or nil.
func (c Correction) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if c.Schema != CorrectionSchema {
		bad("schema %q, want %q", c.Schema, CorrectionSchema)
	}
	switch {
	case c.SessionID == "":
		bad("session_id is empty")
	case strings.ContainsAny(c.SessionID, "\r\n"):
		bad("session_id holds a line break, which would make keys ambiguous")
	}
	if c.TurnID != nil && (*c.TurnID == "" || strings.ContainsAny(*c.TurnID, "\r\n")) {
		bad("turn_id %q is empty or holds a line break", *c.TurnID)
	}
	if strings.TrimSpace(c.Request) == "" {
		bad("request is empty")
	}
	if c.Detector.Model == "" || c.Detector.PromptVersion == "" {
		bad("detector names no model or no prompt_version")
	}
	if c.Ordinal < 0 {
		bad("ordinal %d is negative", c.Ordinal)
	}
	if c.LegacyKey != nil && !keyPattern.MatchString(*c.LegacyKey) {
		bad("legacy_key %q is not 12 hex digits", *c.LegacyKey)
	}
	switch {
	case !keyPattern.MatchString(c.CaseKey):
		bad("case_key %q is not 12 hex digits", c.CaseKey)
	case c.TurnID != nil:
		if want := CaseKey(c.SessionID, *c.TurnID, c.Ordinal); c.CaseKey != want {
			bad("case_key %s is not the key of its session, turn and ordinal (%s)", c.CaseKey, want)
		}
	case c.LegacyKey == nil:
		bad("turn_id is null and there is no legacy_key: the case has no identity")
	case c.CaseKey != *c.LegacyKey:
		bad("case_key %s of a case with no turn_id must be its legacy_key %s", c.CaseKey, *c.LegacyKey)
	}
	if c.Harness == "" {
		bad("harness is empty")
	}
	if c.CapturedAt.IsZero() {
		bad("captured_at is not set")
	}
	switch c.Said.Form {
	case FormWritten:
		if strings.TrimSpace(c.Said.Text) == "" {
			bad("a written correction has no text")
		}
	case FormStepRef:
		if c.Said.TurnID == "" {
			bad("a step_ref correction names no turn_id")
		}
	default:
		bad("correction form %q, want %q or %q", c.Said.Form, FormWritten, FormStepRef)
	}
	if c.Kind != KindError && c.Kind != KindPreference {
		bad("kind %q, want %q or %q", c.Kind, KindError, KindPreference)
	}
	if c.FailureType != nil {
		id, proposed := strings.CutPrefix(*c.FailureType, "new:")
		if !typePattern.MatchString(id) {
			what := "a failure type id"
			if proposed {
				what = "a proposed failure type"
			}
			bad("failure_type %q is not %s (lowercase letters, digits and _)", *c.FailureType, what)
		}
	}
	return errors.Join(errs...)
}
