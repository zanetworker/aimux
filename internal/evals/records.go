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
			// A restore undoes a decision on its own case only.
			if inForce[*d.Restores] == d.CaseKey {
				delete(inForce, *d.Restores)
			}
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
	// KindPattern is a fix that answers a failure type, not one case: one pattern can have several. Only a case's
	// replay says verified or regressed, so a pattern fix stops at applied.
	KindPattern = "pattern"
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

	// The fields below are set on fixes aimux proposes (By is ByPropose, and every later status line repeats them);
	// fixes migrated from CL have none of them.

	// Why says why this target can carry the fix and why earlier fixes did not hold.
	Why string `json:"why,omitempty"`
	// Cases are the case keys of the examples the fix answers, fixed when it was proposed.
	Cases []string `json:"cases,omitempty"`
	// Changes are further coordinated changes beside Target and Text, approved and applied with them.
	Changes []Change `json:"changes,omitempty"`
	// Hook is what a hook proposal checks; set when Target.Type is "hook".
	Hook *Hook `json:"hook,omitempty"`
	// Supersedes is the fix this one replaces; the replaced one is closed by this line alone.
	Supersedes string `json:"supersedes,omitempty"`
	// Notes are the ids of the owner's notes the proposal's prompt carried.
	Notes []string `json:"notes,omitempty"`
	// Applied says when the change took effect and what changed (or Evidence.Commit names the commit).
	Applied *Applied `json:"applied,omitempty"`
}

// ByPropose marks a fix aimux drafted.
const ByPropose = "propose"

// Change is one more target and its text in a fix that needs several coordinated changes.
type Change struct {
	Target Target `json:"target"`
	Text   string `json:"text"`
}

// Hook is what a proposed hook does: the event that triggers it, the condition it checks in what the agent sends,
// and the false positives it expects.
type Hook struct {
	Trigger        string `json:"trigger"`
	Condition      string `json:"condition"`
	FalsePositives string `json:"false_positives"`
}

// Applied is when an approved fix took effect, and in words what changed when no commit names it.
type Applied struct {
	At   time.Time `json:"at"`
	What string    `json:"what,omitempty"`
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
		if f.Status == StatusVerified || f.Status == StatusRegressed {
			bad("status %q needs a case, and a tip has none", f.Status)
		}
	case KindPattern:
		if f.CaseKey != nil {
			bad("a pattern fix has a case_key; it answers a failure type")
		}
		if !typePattern.MatchString(f.FailureType) {
			bad("a pattern fix's failure_type %q is not a failure type id", f.FailureType)
		}
		if f.Status == StatusVerified || f.Status == StatusRegressed {
			bad("status %q needs a case's replay, and a pattern fix has none", f.Status)
		}
	default:
		bad("kind %q, want %q, %q or %q", f.Kind, KindFix, KindTip, KindPattern)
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
	if f.By == ByPropose || f.Why != "" {
		if strings.TrimSpace(f.Why) == "" {
			bad("a proposed fix has no why")
		}
		if strings.TrimSpace(f.Text) == "" {
			bad("a proposed fix has no text")
		}
		if len(f.Cases) == 0 {
			bad("a proposed fix names no cases")
		}
		for _, k := range f.Cases {
			if !keyPattern.MatchString(k) {
				bad("case %q is not a case key", k)
			}
		}
		if f.Target.Type == "hook" && (f.Hook == nil || f.Hook.Trigger == "" || f.Hook.Condition == "" || f.Hook.FalsePositives == "") {
			bad("a proposed hook needs its trigger, condition and false positives")
		}
		if f.Status == StatusApplied {
			switch {
			case f.Applied == nil || f.Applied.At.IsZero():
				bad("an applied proposal does not say when it was applied")
			case strings.TrimSpace(f.Applied.What) == "" && f.Evidence.Commit == nil:
				bad("an applied proposal does not say what changed or name a commit")
			}
		}
	}
	if f.Evidence.Commit != nil && strings.TrimSpace(*f.Evidence.Commit) == "" {
		bad("the commit is blank")
	}
	for i, c := range f.Changes {
		if !targetTypes[c.Target.Type] || c.Target.Path == "" || c.Text == "" {
			bad("change %d needs a known target type, a path and text", i+1)
		}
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
	Correction | Exclusion | Fix | Note | Review
	Validate() error
}

// maxLine is the longest line ReadLines reads, in bytes; a longer one is reported and skipped.
const maxLine = 1 << 20

// ReadLines reads a JSON Lines contract: every valid record in order, and one problem per line that is torn, too
// long, of another schema or breaks the contract, each starting "line N:". Blank lines are skipped. A problem never
// stops the reading: one bad line costs that line only.
func ReadLines[T record](r io.Reader) (records []T, problems []string) {
	br := bufio.NewReader(r)
	for n := 1; ; n++ {
		raw, tooLong, err := readLine(br)
		if err != nil && err != io.EOF {
			problems = append(problems, fmt.Sprintf("line %d: reading stopped: %v", n, err))
			break
		}
		if tooLong {
			problems = append(problems, fmt.Sprintf("line %d: longer than %d bytes, skipped", n, maxLine))
		} else if line := strings.TrimSpace(string(raw)); line != "" {
			if rec, problem := decode[T](line); problem != "" {
				problems = append(problems, fmt.Sprintf("line %d: %s", n, problem))
			} else {
				records = append(records, rec)
			}
		}
		if err == io.EOF {
			break
		}
	}
	return records, problems
}

// readLine reads one line without its line break, keeping at most maxLine bytes: a longer line is read to its end and
// reported as too long, never kept. err is io.EOF at the end of the input, with the last line, if any, in line.
func readLine(br *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		frag, err := br.ReadSlice('\n')
		if !tooLong {
			line = append(line, frag...)
			if len(line) > maxLine+2 { // room for "\r\n"
				tooLong, line = true, nil
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		line = []byte(strings.TrimRight(string(line), "\r\n"))
		if len(line) > maxLine {
			tooLong, line = true, nil
		}
		return line, tooLong, err
	}
}

// decode reads one record and checks it, returning a problem instead when the line is not one.
func decode[T record](line string) (rec T, problem string) {
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		return rec, fmt.Sprintf("not a record: %v", err)
	}
	if err := rec.Validate(); err != nil {
		return rec, strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	return rec, ""
}
