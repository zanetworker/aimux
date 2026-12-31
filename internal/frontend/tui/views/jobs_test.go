package views

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zanetworker/aimux/internal/jobs"
)

func jobsLog(n int) jobs.Log {
	l := jobs.Log{Path: "/x.log"}
	for i := range n {
		l.Lines = append(l.Lines, fmt.Sprintf("line %d.", i+1))
	}
	return l
}

// logShown is the first and last log line on the screen, and how many there are.
func logShown(v *JobsView) (first, last string, n int) {
	for _, l := range strings.Split(v.View(), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "line ") {
			if n++; n == 1 {
				first = l
			}
			last = l
		}
	}
	return first, last, n
}

func TestJobsView_LogScroll(t *testing.T) {
	v := NewJobsView()
	v.SetSize(60, 12) // 10 log lines
	v.SetListing(jobs.Listing{Jobs: []jobs.Job{{Name: "a", Label: "a"}}}, nil)
	v.OpenLog()
	v.SetLog("a", jobsLog(50), nil)
	want := func(what, first, last string, n int) {
		t.Helper()
		if f, l, c := logShown(v); f != first || l != last || c != n {
			t.Errorf("%s: %s to %s (%d lines), want %s to %s (%d)", what, f, l, c, first, last, n)
		}
	}
	want("opened", "line 41.", "line 50.", 10)
	v.HandleKey("k")
	want("one up", "line 40.", "line 49.", 10)
	v.HandleKey("d")
	want("never past the end", "line 41.", "line 50.", 10)
	v.HandleKey("g")
	v.HandleKey("k")
	want("the top", "line 1.", "line 10.", 10)

	v.SetLog("a", jobsLog(15), nil) // rotated
	want("a shorter log", "line 1.", "line 10.", 10)
	v.HandleKey("j")
	want("one down from its top", "line 2.", "line 11.", 10)
	v.HandleKey("G")
	want("its end", "line 6.", "line 15.", 10)

	v.HandleKey("g")
	v.SetSize(60, 32)
	want("a taller terminal shows all", "line 1.", "line 15.", 15)
	v.SetLog("a", jobs.Log{Path: "/x.log"}, nil)
	if s := v.View(); !strings.Contains(s, "empty") {
		t.Errorf("an empty log:\n%s", s)
	}
}
