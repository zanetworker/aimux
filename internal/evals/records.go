package evals

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Schema versions of the other contracts.
const (
	ExclusionSchema    = "exclusion/v1"
	FixSchema          = "fix/v1"
	FailureTypesSchema = "failure-types/v1"
)

// Exclusion is one decision that a case is not a real mistake, or (Restores set) the undoing of an earlier decision:
// one line of exclusions.jsonl. The suite is never edited; every reader skips excluded cases.
type Exclusion struct {
	Schema     string    `json:"schema"`
	DecisionID string    `json:"decision_id"`
	CaseKey    string    `json:"case_key"`
	Reason     string    `json:"reason"`
	At         time.Time `json:"at"`
	Restores   *string   `json:"restores"`
}

// Validate checks an exclusion against the contract.
func (e Exclusion) Validate() error {
	var errs []error
	if e.Schema != ExclusionSchema {
		errs = append(errs, fmt.Errorf("schema %q, want %q", e.Schema, ExclusionSchema))
	}
	if e.DecisionID == "" {
		errs = append(errs, errors.New("decision_id is empty"))
	}
	if !keyPattern.MatchString(e.CaseKey) {
		errs = append(errs, fmt.Errorf("case_key %q is not 12 hex digits", e.CaseKey))
	}
	if e.At.IsZero() {
		errs = append(errs, errors.New("at is not set"))
	}
	if e.Restores != nil && *e.Restores == e.DecisionID {
		errs = append(errs, errors.New("restores names its own decision"))
	}
	return errors.Join(errs...)
}

// Excluded is the set of case keys excluded once every decision, in order, is applied: a decision excludes its case,
// a restore undoes the one decision it names. A case stays excluded while any decision on it is in force.
func Excluded(decisions []Exclusion) map[string]bool {
	inForce := map[string]string{} // decision id to case key
	for _, d := range decisions {
		if d.Restores != nil {
			delete(inForce, *d.Restores)
			continue
		}
		inForce[d.DecisionID] = d.CaseKey
	}
	out := map[string]bool{}
	for _, key := range inForce {
		out[key] = true
	}
	return out
}

// Kinds of fix: a fix answers a case; a tip is knowledge that is not a failure and has no case.
const (
	KindFix = "fix"
	KindTip = "tip"
)

// The statuses a fix moves through: proposed, then approved or dropped; applied; verified when its case passes the
// weekly run, regressed when it fails.
const (
	StatusProposed  = "proposed"
	StatusApproved  = "approved"
	StatusDropped   = "dropped"
	StatusApplied   = "applied"
	StatusVerified  = "verified"
	StatusRegressed = "regressed"
)

var (
	fixStatuses = map[string]bool{StatusProposed: true, StatusApproved: true, StatusDropped: true, StatusApplied: true,
		StatusVerified: true, StatusRegressed: true}
	targetTypes = map[string]bool{"rule": true, "skill": true, "hook": true, "tool": true, "knowledge": true}
)

// Fix is a change to the owner's setup that a correction calls for, at one status: one line of fixes.jsonl. Each
// status change is a new line with the same FixID; the latest line wins.
type Fix struct {
	Schema      string    `json:"schema"`
	FixID       string    `json:"fix_id"`
	Kind        string    `json:"kind"`
	CaseKey     *string   `json:"case_key"`
	FailureType string    `json:"failure_type,omitempty"`
	Target      Target    `json:"target"`
	Text        string    `json:"text"`
	Status      string    `json:"status"`
	At          time.Time `json:"at"`
	By          string    `json:"by"`
	Evidence    Evidence  `json:"evidence"`
}

// Target is where a fix lands: a rule, skill, hook, tool or knowledge file, by path.
type Target struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

// Evidence ties a fix to the commit that applied it and the run that verified it.
type Evidence struct {
	Commit *string `json:"commit"`
	RunID  *string `json:"run_id"`
}

// Validate checks a fix against the contract.
func (f Fix) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if f.Schema != FixSchema {
		bad("schema %q, want %q", f.Schema, FixSchema)
	}
	if f.FixID == "" {
		bad("fix_id is empty")
	}
	switch f.Kind {
	case KindFix:
		if f.CaseKey == nil {
			bad("a fix has no case_key")
		}
	case KindTip:
		if f.CaseKey != nil {
			bad("a tip has a case_key; tips answer no case")
		}
	default:
		bad("kind %q, want %q or %q", f.Kind, KindFix, KindTip)
	}
	if f.CaseKey != nil && !keyPattern.MatchString(*f.CaseKey) {
		bad("case_key %q is not 12 hex digits", *f.CaseKey)
	}
	if !targetTypes[f.Target.Type] {
		bad("target type %q, want rule, skill, hook, tool or knowledge", f.Target.Type)
	}
	if f.Target.Path == "" {
		bad("target has no path")
	}
	if !fixStatuses[f.Status] {
		bad("status %q is not a fix status", f.Status)
	}
	if f.At.IsZero() {
		bad("at is not set")
	}
	return errors.Join(errs...)
}

// LatestFixes is each fix at its latest line, by fix id.
func LatestFixes(lines []Fix) map[string]Fix {
	out := map[string]Fix{}
	for _, f := range lines {
		out[f.FixID] = f
	}
	return out
}

// FailureTypes is the list of failure types corrections are sorted into: failure-types.json. It starts as a copy of
// continuous learning's list. Share marks the types exported as tags with every case, so results from other eval
// frameworks come back per failure type.
type FailureTypes struct {
	Schema  string        `json:"schema"`
	Version int           `json:"version"`
	Types   []FailureType `json:"types"`
}

// FailureType is one kind of failure and the cases that show it.
type FailureType struct {
	ID          string   `json:"id"`
	Description string   `json:"description"`
	Examples    []string `json:"examples,omitempty"`
	Share       bool     `json:"share"`
}

// Validate checks the list: its schema, a version, and ids that are well formed and unique, with examples that are
// case keys.
func (f FailureTypes) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if f.Schema != FailureTypesSchema {
		bad("schema %q, want %q", f.Schema, FailureTypesSchema)
	}
	if f.Version < 1 {
		bad("version %d, want 1 or more", f.Version)
	}
	seen := map[string]bool{}
	for _, t := range f.Types {
		if !typePattern.MatchString(t.ID) {
			bad("id %q is not a failure type id (lowercase letters, digits and _)", t.ID)
		}
		if seen[t.ID] {
			bad("id %q appears twice", t.ID)
		}
		seen[t.ID] = true
		for _, k := range t.Examples {
			if !keyPattern.MatchString(k) {
				bad("type %s: example %q is not a case key", t.ID, k)
			}
		}
	}
	return errors.Join(errs...)
}

// Has reports whether the list holds a type with this id.
func (f FailureTypes) Has(id string) bool {
	for _, t := range f.Types {
		if t.ID == id {
			return true
		}
	}
	return false
}

// record is what ReadLines reads: a contract with its own validation.
type record interface {
	Correction | Exclusion | Fix
	Validate() error
}

// ReadLines reads a JSON Lines contract: every valid record in order, and one problem per line that is torn, of
// another schema or breaks the contract, each starting "line N:". Blank lines are skipped. A problem never stops the
// reading: one bad line costs that line only.
func ReadLines[T record](r io.Reader) (records []T, problems []string) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec T
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			problems = append(problems, fmt.Sprintf("line %d: not a record: %v", n, err))
			continue
		}
		if err := rec.Validate(); err != nil {
			problems = append(problems, fmt.Sprintf("line %d: %v", n, strings.ReplaceAll(err.Error(), "\n", "; ")))
			continue
		}
		records = append(records, rec)
	}
	if err := scanner.Err(); err != nil {
		problems = append(problems, fmt.Sprintf("reading stopped: %v", err))
	}
	return records, problems
}
