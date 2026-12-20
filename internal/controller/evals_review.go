package controller

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

// Review records one decision of the owner's on a correction: keep, drop, or retype (a new failure type, a new
// kind, or both). The TUI's Evals view and `aimux evals review` call this; the dashboard reads only.
// When the decision leaves an error kept with a type the detector proposed (new:<name>), <name> is added to aimux's
// failure-type list first, so a failure there records nothing and the decision can simply be made again.
func Review(store evals.Store, caseKey, verdict string, failureType, kind *string, now time.Time) error {
	review := evals.Review{Schema: evals.ReviewSchema, CaseKey: caseKey, Verdict: verdict, FailureType: failureType,
		Kind: kind, At: now, By: "owner"}
	if err := review.Validate(); err != nil {
		return fmt.Errorf("review of %s: %w", caseKey, err)
	}
	all, _, err := store.Corrections()
	if err != nil {
		return err
	}
	reviews, _, err := store.Reviews()
	if err != nil {
		return err
	}
	latest := evals.LatestReviews(append(reviews, review))
	for _, c := range all {
		if c.CaseKey != caseKey {
			continue
		}
		got, ft, k := ReviewState(c, latest)
		if got == evals.VerdictKeep && ft != nil && k != evals.KindPreference {
			if name, proposed := strings.CutPrefix(*ft, "new:"); proposed {
				if err := store.AddFailureType(evals.FailureType{ID: name, Description: "proposed by the detector, kept " + now.Format("2006-01-02")}); err != nil {
					return fmt.Errorf("add the proposed type %s: %w", name, err)
				}
				review.FailureType = &name // the correction now counts under the type itself, not new:<name>
			}
		}
		break
	}
	return store.AppendReview(review)
}

// ReviewState is a correction as the owner's reviews leave it: the verdict ("" while it is new), and the failure
// type and kind, overridden by the latest review that set them.
func ReviewState(c evals.Correction, latest map[string]evals.Review) (verdict string, failureType *string, kind string) {
	failureType, kind = c.FailureType, c.Kind
	r, ok := latest[c.CaseKey]
	if !ok {
		return "", failureType, kind
	}
	if r.FailureType != nil {
		failureType = r.FailureType
	}
	if r.Kind != nil {
		kind = *r.Kind
	}
	return r.Verdict, failureType, kind
}

// ReviewQueue is every correction within window of now (0 is every one) with no verdict yet, grouped by failure type
// as reviewed (untyped last) and oldest first in each, so reviewing walks one pattern at a time.
func ReviewQueue(store evals.Store, window time.Duration, now time.Time) (CorrectionList, error) {
	list, err := Corrections(store, window, now)
	if err != nil {
		return list, err
	}
	reviews, problems, err := store.Reviews()
	if err != nil {
		return list, err
	}
	latest := evals.LatestReviews(reviews)
	out := CorrectionList{Items: []evals.Correction{}, Unreadable: list.Unreadable + len(problems)}
	for _, c := range list.Items {
		verdict, ft, kind := ReviewState(c, latest)
		if verdict != "" {
			continue
		}
		// Shown as reviewed so far: a retype of a still-new correction moves it.
		c.FailureType, c.Kind = ft, kind
		out.Items = append(out.Items, c)
	}
	// Typed errors by type, then preferences, then untyped; oldest first within each.
	group := func(c evals.Correction) (int, string) {
		switch {
		case c.Kind == evals.KindPreference:
			return 1, ""
		case c.FailureType == nil:
			return 2, ""
		default:
			return 0, *c.FailureType
		}
	}
	sort.SliceStable(out.Items, func(i, j int) bool {
		gi, ti := group(out.Items[i])
		gj, tj := group(out.Items[j])
		if gi != gj {
			return gi < gj
		}
		if ti != tj {
			return ti < tj
		}
		return out.Items[i].CapturedAt.Before(out.Items[j].CapturedAt)
	})
	return out, nil
}

// ReviewNewType adds a failure type the owner names in review to aimux's list and moves the correction to it. A
// name that is not a type id is refused before anything is recorded.
func ReviewNewType(store evals.Store, caseKey, name string, now time.Time) error {
	if err := store.AddFailureType(evals.FailureType{ID: name, Description: "named in review, " + now.Format("2006-01-02")}); err != nil {
		return fmt.Errorf("new type %q: %w", name, err)
	}
	return Review(store, caseKey, evals.VerdictRetype, &name, nil, now)
}
