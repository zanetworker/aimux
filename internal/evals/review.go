package evals

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ReviewSchema is the schema of one line of reviews.jsonl.
const ReviewSchema = "review/v1"

// The owner's verdicts on a correction.
const (
	VerdictKeep   = "keep"   // a real mistake: it counts in its pattern and becomes a case
	VerdictDrop   = "drop"   // not a mistake: left out of every count and of the suite
	VerdictRetype = "retype" // the type or kind changes; the verdict before it stands
)

// Review is one decision of the owner's on a correction: one line of reviews.jsonl, append only. Reviews are
// authoritative: the latest decision on a case wins (LatestReviews), and exclusions are derived from them.
// FailureType and Kind, when set, change the correction's type and kind; a keep or a drop may set them too.
type Review struct {
	Schema      string    `json:"schema"`
	CaseKey     string    `json:"case_key"`
	Verdict     string    `json:"verdict"`
	FailureType *string   `json:"failure_type,omitempty"`
	Kind        *string   `json:"kind,omitempty"`
	At          time.Time `json:"at"`
	By          string    `json:"by,omitempty"`
}

// Validate checks a review against the contract.
func (r Review) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if r.Schema != ReviewSchema {
		bad("schema %q, want %q", r.Schema, ReviewSchema)
	}
	if !keyPattern.MatchString(r.CaseKey) {
		bad("case_key %q is not 12 hex digits", r.CaseKey)
	}
	switch r.Verdict {
	case VerdictKeep, VerdictDrop:
	case VerdictRetype:
		if r.FailureType == nil && r.Kind == nil {
			bad("a retype sets neither failure_type nor kind")
		}
	default:
		bad("verdict %q is not keep, drop or retype", r.Verdict)
	}
	if r.FailureType != nil {
		if id, _ := strings.CutPrefix(*r.FailureType, "new:"); !typePattern.MatchString(id) {
			bad("failure_type %q is not a failure type id (lowercase letters, digits and _, or new:<id>)", *r.FailureType)
		}
	}
	if r.Kind != nil && *r.Kind != KindError && *r.Kind != KindPreference {
		bad("kind %q is not error or preference", *r.Kind)
	}
	if r.At.IsZero() {
		bad("at is not set")
	}
	return errors.Join(errs...)
}

// LatestReviews is each case's standing review, the decisions applied in time order (a tie goes to the later line).
// Verdict and type are independent: a retype keeps the verdict before it, and a later keep or drop keeps the type
// and kind an earlier review set. A case with no keep or drop yet has verdict "" (still new).
func LatestReviews(reviews []Review) map[string]Review {
	ordered := make([]Review, len(reviews))
	copy(ordered, reviews)
	// Stable, so the later of two lines at the same moment stays later.
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].At.Before(ordered[j].At) })
	out := map[string]Review{}
	for _, r := range ordered {
		cur := out[r.CaseKey]
		cur.Schema, cur.CaseKey, cur.At, cur.By = r.Schema, r.CaseKey, r.At, r.By
		if r.Verdict != VerdictRetype {
			cur.Verdict = r.Verdict
		}
		if r.FailureType != nil {
			cur.FailureType = r.FailureType
		}
		if r.Kind != nil {
			cur.Kind = r.Kind
		}
		out[r.CaseKey] = cur
	}
	return out
}
