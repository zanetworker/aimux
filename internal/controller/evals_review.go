package controller

import (
	"sort"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

// Review records one decision of the owner's on a correction: keep, drop, or retype (a new failure type, a new
// kind, or both). The TUI's Evals view and `aimux evals review` call this; the dashboard reads only.
func Review(store evals.Store, caseKey, verdict string, failureType, kind *string, now time.Time) error {
	return store.AppendReview(evals.Review{Schema: evals.ReviewSchema, CaseKey: caseKey, Verdict: verdict,
		FailureType: failureType, Kind: kind, At: now, By: "owner"})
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
	typeOf := map[string]string{}
	for _, c := range list.Items {
		verdict, ft, _ := ReviewState(c, latest)
		if verdict != "" {
			continue
		}
		if ft != nil {
			typeOf[c.CaseKey] = *ft
		}
		out.Items = append(out.Items, c)
	}
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := typeOf[out.Items[i].CaseKey], typeOf[out.Items[j].CaseKey]
		if (a == "") != (b == "") {
			return b == ""
		}
		if a != b {
			return a < b
		}
		return out.Items[i].CapturedAt.Before(out.Items[j].CapturedAt)
	})
	return out, nil
}
