package controller

import (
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
	script := "#!/bin/sh\nkeys=$(sed -n 's/^case_key: //p')\necho x >> " + calls + "\nbody=''\nfor k in $keys; do\n" +
		"  [ -n \"$body\" ] && body=\"$body,\"\n  body=\"$body{\\\\\\\"case_key\\\\\\\":\\\\\\\"$k\\\\\\\",\\\\\\\"type\\\\\\\":\\\\\\\"" + typ + "\\\\\\\"}\"\ndone\n" +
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
