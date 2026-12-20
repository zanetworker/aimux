package controller

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/zanetworker/aimux/internal/evals"
)

// SortOptions is one sorting run: which store, which model, how many corrections per call and in all.
type SortOptions struct {
	Store     evals.Store
	Model     evals.Model // an llm.Client labelled "sort", through the model proxy
	ModelName string
	Batch     int // corrections per model call
	Limit     int // at most this many corrections in one run
	Now       func() time.Time
	// BeforeCall, when set, runs before each call; an error stops the run (the CLI proves the proxy again here).
	BeforeCall func(context.Context) error
}

// SortReport is what one run did.
type SortReport struct {
	Read     int      `json:"read"`     // corrections sent to the model
	Sorted   int      `json:"sorted"`   // given a type
	Left     int      `json:"left"`     // untyped corrections beyond the limit, for the next run
	Problems []string `json:"problems"` // answers that were dropped, with the reason
}

// SortUntyped proposes a failure type for the errors that have none and no decision yet, newest first, through the
// model: each proposal is recorded as a retype by "sort", which leaves the correction new, so the owner's review
// confirms it (y) or corrects it (t). Preferences, typed and decided corrections are left alone.
func SortUntyped(ctx context.Context, o SortOptions) (SortReport, error) {
	report := SortReport{Problems: []string{}}
	unlock, err := o.Store.Lock()
	if err != nil {
		return report, err
	}
	defer unlock()
	types, err := o.Store.FailureTypes()
	if err != nil {
		return report, err
	}
	rows, _, _, err := readReviewed(o.Store)
	if err != nil {
		return report, err
	}
	var todo []evals.Correction
	for _, r := range rows {
		if r.verdict == "" && r.c.Kind == evals.KindError && r.c.FailureType == nil {
			todo = append(todo, r.c)
		}
	}
	sort.SliceStable(todo, func(i, j int) bool { return todo[i].CapturedAt.After(todo[j].CapturedAt) })
	if o.Limit > 0 && len(todo) > o.Limit {
		report.Left = len(todo) - o.Limit
		todo = todo[:o.Limit]
	}
	batch := max(1, o.Batch)
	for start := 0; start < len(todo); start += batch {
		if o.BeforeCall != nil {
			if err := o.BeforeCall(ctx); err != nil {
				return report, err
			}
		}
		items := todo[start:min(len(todo), start+batch)]
		got, problems, err := evals.Sort(ctx, o.Model, o.ModelName, items, types)
		if err != nil {
			return report, fmt.Errorf("sort corrections %d to %d: %w", start+1, start+len(items), err)
		}
		report.Read += len(items)
		report.Problems = append(report.Problems, problems...)
		for _, a := range got {
			ft := a.Type
			if err := o.Store.AppendReview(evals.Review{Schema: evals.ReviewSchema, CaseKey: a.CaseKey, Verdict: evals.VerdictRetype,
				FailureType: &ft, At: o.Now(), By: "sort"}); err != nil {
				return report, err
			}
			report.Sorted++
		}
	}
	return report, nil
}
