package autoroute

import "testing"

// RunNow: a decided route runs; an undecided one runs only when its
// suggestion is Page and the person attached the page (readable and "Use
// this page" on); anything else waits for the person, including a blocked
// override or steering (no mode).
func TestResult_RunNow(t *testing.T) {
	attached := Facts{PageReadable: true, UsePage: true}
	for name, tc := range map[string]struct {
		r    Result
		f    Facts
		want bool
	}{
		"decided web":            {Result{Mode: "web", Decided: true}, attached, true},
		"decided override":       {Result{Mode: "workspace", Decided: true, Source: SourceOverride}, attached, true},
		"unsure, page suggested": {Result{Mode: "page"}, attached, true},
		"unsure, web suggested":  {Result{Mode: "web"}, attached, false},
		"unsure, workspace":      {Result{Mode: "workspace"}, attached, false},
		"unsure, both":           {Result{Mode: "both"}, attached, false},
		"blocked override":       {Result{Source: SourceOverrideBlocked}, attached, false},
		"steering, no mode":      {Result{Reason: ReasonSteering}, attached, false},
		"decided but no mode":    {Result{Decided: true}, attached, false},
	} {
		if got := tc.r.RunNow(tc.f); got != tc.want {
			t.Errorf("%s: RunNow = %v, want %v", name, got, tc.want)
		}
	}
}
