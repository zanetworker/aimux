package controller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/cost"
	"github.com/zanetworker/aimux/internal/evals"
	"github.com/zanetworker/aimux/internal/llm"
)

// sorterScript stands in for claude: it answers every case_key it is sent with one type, and counts its calls.
func sorterScript(t *testing.T, typ string) (*llm.Client, string) {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls.txt")
	value := `\\\"` + typ + `\\\"` // a JSON string, escaped twice (the reply holds JSON inside JSON)
	if typ == "NULL" {
		value = "null"
	}
	script := "#!/bin/sh\nkeys=$(sed -n 's/^case_key: //p')\necho x >> " + calls + "\nbody=''\nfor k in $keys; do\n" +
		"  [ -n \"$body\" ] && body=\"$body,\"\n  body=\"$body{\\\\\\\"case_key\\\\\\\":\\\\\\\"$k\\\\\\\",\\\\\\\"type\\\\\\\":" + value + "}\"\ndone\n" +
		"printf '%s' \"{\\\"type\\\":\\\"result\\\",\\\"is_error\\\":false,\\\"result\\\":\\\"{\\\\\\\"types\\\\\\\":[$body]}\\\"}\"\n"
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { // #nosec G306 -- an executable test script
		t.Fatal(err)
	}
	return &llm.Client{Primary: &llm.CLI{Bin: bin, Timeout: 30 * time.Second}, Label: "sort", Record: func(cost.Usage) error { return nil }}, calls
}

// Untyped, undecided errors are sorted in batches, newest first, at most Limit; each proposal is a retype by
// "sort" that leaves the correction new; typed, decided and preference corrections are left alone.
func TestSortUntyped(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := patternStore(t)
	var cs []evals.Correction
	for i := range 5 {
		cs = append(cs, corr(string(rune('a'+i)), "", evals.KindError, now.Add(-time.Duration(i+1)*time.Hour)))
	}
	cs = append(cs, corr("typed", "verify_before_concluding", evals.KindError, now), corr("pref", "", evals.KindPreference, now),
		corr("kept", "", evals.KindError, now))
	if _, err := store.AppendCorrections(cs); err != nil {
		t.Fatal(err)
	}
	if err := Review(store, evals.CaseKey("kept", "2", 0), evals.VerdictKeep, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := store.AddFailureType(evals.FailureType{ID: "verify_before_concluding", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	client, calls := sorterScript(t, "verify_before_concluding")
	report, err := SortUntyped(t.Context(), SortOptions{Store: store, Model: client, ModelName: "sonnet", Batch: 2, Limit: 4, Now: func() time.Time { return now }})
	if err != nil || report.Read != 4 || report.Sorted != 4 || report.Left != 1 {
		t.Fatalf("report %+v, %v", report, err)
	}
	if data, _ := os.ReadFile(calls); strings.Count(string(data), "x") != 2 { // #nosec G304 -- the test's own file
		t.Errorf("calls %q; want two batches of two", data)
	}
	reviews, _, _ := store.Reviews()
	latest := evals.LatestReviews(reviews)
	a := latest[evals.CaseKey("a", "2", 0)]
	if a.By != "sort" || a.Verdict != "" || a.FailureType == nil || *a.FailureType != "verify_before_concluding" {
		t.Errorf("a: %+v; want a retype by sort, still new", a)
	}
	if _, ok := latest[evals.CaseKey("e", "2", 0)]; ok {
		t.Error("the oldest beyond the limit was sorted")
	}
	for _, untouched := range []string{"typed", "pref"} {
		if _, ok := latest[evals.CaseKey(untouched, "2", 0)]; ok {
			t.Errorf("%s was sorted", untouched)
		}
	}
	// Run again: the four already have a type, so only the fifth is read.
	again, _ := SortUntyped(t.Context(), SortOptions{Store: store, Model: client, ModelName: "sonnet", Batch: 2, Limit: 10, Now: func() time.Time { return now }})
	if again.Read != 1 {
		t.Errorf("second run read %d; want only the one left", again.Read)
	}
}

// A decision the owner makes while a call is running wins: the proposal for that correction is dropped.
func TestSortUntyped_OwnerDecisionWins(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := patternStore(t)
	a := corr("a", "", evals.KindError, now.Add(-time.Hour))
	if _, err := store.AppendCorrections([]evals.Correction{a}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddFailureType(evals.FailureType{ID: "verify_before_concluding", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	client, _ := sorterScript(t, "verify_before_concluding")
	mine := "scope_to_what_was_given"
	report, err := SortUntyped(t.Context(), SortOptions{Store: store, Model: client, ModelName: "sonnet", Batch: 5, Limit: 5, Now: func() time.Time { return now.Add(time.Minute) },
		BeforeCall: func(context.Context) error { // the owner retypes it while the call is on its way
			return Review(store, a.CaseKey, evals.VerdictRetype, &mine, nil, now)
		}})
	if err != nil || report.Sorted != 0 {
		t.Fatalf("report %+v, %v; want the proposal dropped", report, err)
	}
	reviews, _, _ := store.Reviews()
	if l := evals.LatestReviews(reviews)[a.CaseKey]; l.FailureType == nil || *l.FailureType != mine {
		t.Errorf("latest %+v; want the owner's type", l)
	}
}

// A correction the model cannot place is not sent again by the next run (with the same prompt), so the older ones
// get their turn; a reply that is not usable still counts what was sent; unreadable review lines stop the run.
func TestSortUntyped_Progress(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := patternStore(t)
	if _, err := store.AppendCorrections([]evals.Correction{corr("new", "", evals.KindError, now.Add(-time.Hour)), corr("old", "", evals.KindError, now.Add(-2*time.Hour))}); err != nil {
		t.Fatal(err)
	}
	nulls, _ := sorterScript(t, "NULL")
	opts := SortOptions{Store: store, Model: nulls, ModelName: "sonnet", Batch: 1, Limit: 1, Now: func() time.Time { return now }}
	first, err := SortUntyped(t.Context(), opts)
	if err != nil || first.Read != 1 || first.Sorted != 0 {
		t.Fatalf("first %+v, %v", first, err)
	}
	second, err := SortUntyped(t.Context(), opts)
	if err != nil || second.Read != 1 || second.Left != 0 {
		t.Errorf("second %+v, %v; want the older one read and none left", second, err)
	}
	broken := patternStore(t)
	if _, err := broken.AppendCorrections([]evals.Correction{corr("x", "", evals.KindError, now)}); err != nil {
		t.Fatal(err)
	}
	bad, _ := sorterScript(t, "Not A Type")
	if r, _ := SortUntyped(t.Context(), SortOptions{Store: broken, Model: bad, ModelName: "sonnet", Batch: 5, Limit: 5, Now: func() time.Time { return now }}); r.Read != 1 {
		t.Errorf("an unusable answer: read %d; want 1 counted", r.Read)
	}
	appendRaw(t, filepath.Join(broken.Dir, "reviews.jsonl"), `{"schema":"review/v1","torn`)
	if _, err := SortUntyped(t.Context(), SortOptions{Store: broken, Model: bad, ModelName: "sonnet", Batch: 5, Limit: 5, Now: func() time.Time { return now }}); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("unreadable reviews: %v; want the run refused", err)
	}
}

// Exactly Limit corrections leaves none for later.
func TestSortUntyped_ExactlyTheLimit(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := patternStore(t)
	if _, err := store.AppendCorrections([]evals.Correction{corr("a", "", evals.KindError, now), corr("b", "", evals.KindError, now.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	client, _ := sorterScript(t, "NULL")
	if r, err := SortUntyped(t.Context(), SortOptions{Store: store, Model: client, ModelName: "sonnet", Batch: 5, Limit: 2, Now: func() time.Time { return now }}); err != nil || r.Read != 2 || r.Left != 0 {
		t.Errorf("report %+v, %v", r, err)
	}
}

// A correction whose only review is the owner's kind change (made before the run) is sorted like the rest; a Limit
// of 0 is no limit.
func TestSortUntyped_KindOnlyReviewAndNoLimit(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := patternStore(t)
	a := corr("a", "", evals.KindPreference, now.Add(-time.Hour))
	b := corr("b", "", evals.KindError, now.Add(-2*time.Hour))
	if _, err := store.AppendCorrections([]evals.Correction{a, b}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddFailureType(evals.FailureType{ID: "verify_before_concluding", Description: "d"}); err != nil {
		t.Fatal(err)
	}
	kind := evals.KindError
	if err := Review(store, a.CaseKey, evals.VerdictRetype, nil, &kind, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	client, _ := sorterScript(t, "verify_before_concluding")
	r, err := SortUntyped(t.Context(), SortOptions{Store: store, Model: client, ModelName: "sonnet", Batch: 5, Limit: 0, Now: func() time.Time { return now }})
	if err != nil || r.Read != 2 || r.Sorted != 2 {
		t.Errorf("report %+v, %v; want both sorted", r, err)
	}
}

// When the proxy check before a call fails, the run stops and nothing is sent.
func TestSortUntyped_StopsWhenTheCheckFails(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := patternStore(t)
	if _, err := store.AppendCorrections([]evals.Correction{corr("a", "", evals.KindError, now)}); err != nil {
		t.Fatal(err)
	}
	client, calls := sorterScript(t, "NULL")
	_, err := SortUntyped(t.Context(), SortOptions{Store: store, Model: client, ModelName: "sonnet", Batch: 5, Limit: 5, Now: func() time.Time { return now },
		BeforeCall: func(context.Context) error { return errors.New("not the model proxy") }})
	if data, _ := os.ReadFile(calls); err == nil || !strings.Contains(err.Error(), "not the model proxy") || len(data) != 0 { // #nosec G304 -- the test's own file
		t.Errorf("err %v, calls %q; want stopped before any call", err, data)
	}
}
