package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/jobs"
)

// jobsHarness is an app with three launchd jobs under its home, read through a real health script.
func jobsHarness(t *testing.T, width, height int) *harness {
	t.Helper()
	h := newHarness(t, width, height)
	dir := filepath.Join(h.home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&log, "line %d\n", i)
	}
	at := func(ago time.Duration) string { return time.Now().Add(-ago).Format("2006-01-02 15:04") }
	health := `echo '{"jobs":[
{"label":"com.me.oce-map","status":"error","schedule":"daily 07:30","last_run":"` + at(11*time.Hour+30*time.Minute) + `","error_line":"ERROR: collector failed: the cluster asks for a login","description":"Draws the map.","log":"` + filepath.Join(h.home, "map.log") + `"},
{"label":"com.me.wiki-tidy","status":"waiting","schedule":"daily 02:00","last_run":"` + at(22*time.Hour+30*time.Minute) + `","log":"` + filepath.Join(h.home, "none.log") + `"},
{"label":"com.me.backup","status":"overdue-soon","overdue":true,"schedule":"always on","last_run":"` + at(3*24*time.Hour+time.Hour) + `"}]}'`
	for path, text := range map[string]string{
		filepath.Join(dir, "com.me.oce-map.plist"):   "",
		filepath.Join(dir, "com.me.wiki-tidy.plist"): "",
		filepath.Join(dir, "com.me.backup.plist"):    "",
		filepath.Join(h.home, "map.log"):             log.String(),
		filepath.Join(h.home, "health.sh"):           health,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.app.cfg.Jobs = config.JobsConfig{Launchd: config.LaunchdJobsConfig{LabelPrefixes: []string{"com.me."}, HealthCommand: []string{"/bin/sh", "~/health.sh"}}}
	return h
}

func TestScreen_Jobs(t *testing.T) {
	wide := jobsHarness(t, 120, 30)
	wide.settle(wide.command("jobs"))
	wide.golden("jobs-list-120x30")
	narrow := jobsHarness(t, 80, 24)
	narrow.settle(narrow.command("jobs"))
	narrow.golden("jobs-list-80x24")
	for _, h := range []*harness{wide, narrow} {
		if extra, widest := h.overflow(); extra > 0 || widest > h.width {
			t.Errorf("%d wide: %d lines too many, widest %d", h.width, extra, widest)
		}
	}
}

func TestJobs_EnterOpensTheLogAtItsEndAndEscGoesBack(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	h.settle(h.press("enter"))
	s := h.screen()
	if !strings.Contains(s, "line 60") || strings.Contains(s, "line 1\n") {
		t.Errorf("the log does not open at its end:\n%s", s)
	}
	h.press("g")
	if s := h.screen(); !strings.Contains(s, "line 1\n") || strings.Contains(s, "line 60") {
		t.Errorf("g does not go to the top:\n%s", s)
	}
	h.press("G", "k")
	if s := h.screen(); strings.Contains(s, "line 60") || !strings.Contains(s, "line 59") {
		t.Errorf("k does not scroll up one line:\n%s", s)
	}
	h.press("esc")
	if s := h.screen(); !strings.Contains(s, "wiki-tidy") || h.app.currentView != viewJobs {
		t.Errorf("Esc does not go back to the list:\n%s", s)
	}
	h.press("esc")
	if h.app.currentView != viewAgents {
		t.Errorf("Esc on the list leaves view %v, want the agents", h.app.currentView)
	}
}

func TestJobs_ALogThatCannotBeReadSaysSo(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	h.settle(h.press("j", "j", "enter"))
	if s := h.screen(); !strings.Contains(s, "wiki-tidy: it has written no log") {
		t.Errorf("screen:\n%s", s)
	}
}

func TestJobs_ALogThatArrivesAfterTheOwnerWentBackDoesNotOpen(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	late := h.press("enter")
	h.press("esc")
	h.settle(late)
	if s := h.screen(); strings.Contains(s, "line 60") {
		t.Errorf("a late log opened over the list:\n%s", s)
	}
}

func TestJobs_RefreshKeepsTheSelectedJob(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	h.press("j", "j") // wiki-tidy
	fixed := `echo '{"jobs":[{"label":"com.me.oce-map","status":"ok"},{"label":"com.me.wiki-tidy","status":"error"},{"label":"com.me.backup","status":"ok"}]}'`
	if err := os.WriteFile(filepath.Join(h.home, "health.sh"), []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}
	h.settle(h.press("r"))
	if j, ok := h.app.jobsView.Selected(); !ok || j.Name != "wiki-tidy" || j.State != "failed" {
		t.Errorf("selected = %+v", j)
	}
}

func TestJobs_WithoutAnySaysSo(t *testing.T) {
	h := newHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	if s := h.screen(); !strings.Contains(s, "No launchd jobs") {
		t.Errorf("screen:\n%s", s)
	}
}

func TestJobs_LongLogLinesWrapSoNoneIsCut(t *testing.T) {
	h := jobsHarness(t, 80, 24)
	long := "START " + strings.Repeat("word ", 60) + "FINISH"
	if err := os.WriteFile(filepath.Join(h.home, "map.log"), []byte(strings.Repeat("early\n", 40)+long+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.settle(h.command("jobs"))
	h.settle(h.press("enter"))
	if s := h.screen(); !strings.Contains(s, "START") || !strings.Contains(s, "FINISH") {
		t.Errorf("a long line is cut:\n%s", s)
	}
	if extra, widest := h.overflow(); extra > 0 || widest > 80 {
		t.Errorf("%d lines too many, widest %d", extra, widest)
	}
	h.press("g")
	h.press("G")
	if s := h.screen(); !strings.Contains(s, "FINISH") {
		t.Errorf("G does not reach the end of a wrapped log:\n%s", s)
	}
}

func TestJobs_AnOlderReadingOfALogDoesNotReplaceANewerOne(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	h.settle(h.press("enter"))
	old := jobLogMsg{name: h.app.jobsView.LogOf(), seq: h.app.jobLogSeq, log: jobs.Log{Lines: []string{"OLD"}}}
	h.settle(h.press("r"))
	m, _ := h.app.Update(old)
	if s := m.(App).View(); strings.Contains(s, "OLD") || !strings.Contains(s, "line 60") {
		t.Errorf("an older log replaced the newer:\n%s", s)
	}
}

func TestJobs_AShorterLogAfterScrollingUpStillShows(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.settle(h.command("jobs"))
	h.settle(h.press("enter"))
	h.press("g")
	if err := os.WriteFile(filepath.Join(h.home, "map.log"), []byte("fresh start\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.settle(h.press("r"))
	if s := h.screen(); !strings.Contains(s, "fresh start") {
		t.Errorf("the rotated log is not shown:\n%s", s)
	}
	var log strings.Builder // it grows again: G goes to its end, wherever the view was before
	for i := range 25 {
		fmt.Fprintf(&log, "again %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(h.home, "map.log"), []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	h.settle(h.press("r"))
	h.press("G")
	if s := h.screen(); !strings.Contains(s, "again 24") {
		t.Errorf("G does not reach the end:\n%s", s)
	}
}

func TestJobs_ALongWarningLeavesTheJobsVisible(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	if err := os.WriteFile(filepath.Join(h.home, "health.sh"), []byte("i=0; while [ $i -lt 200 ]; do echo traceback line $i >&2; i=$((i+1)); done; exit 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.settle(h.command("jobs"))
	s := h.screen()
	for _, want := range []string{"the health command failed", "oce-map", "wiki-tidy", "backup"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in:\n%s", want, s)
		}
	}
}

func TestJobs_EscLeavesTheLogAndKeepsTheHiddenAgentsFilter(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.app.filterInput.SetValue("foo")
	h.settle(h.command("jobs"))
	h.settle(h.press("enter"))
	h.press("esc")
	if s := h.screen(); !strings.Contains(s, "wiki-tidy") || h.app.jobsView.LogOf() != "" {
		t.Errorf("Esc does not go back to the list:\n%s", s)
	}
	if v := h.app.filterInput.Value(); v != "foo" {
		t.Errorf("the agents filter is %q, want foo", v)
	}
}

func TestJobs_LOpensThemFromTheAgents(t *testing.T) {
	h := jobsHarness(t, 240, 24)
	if s := h.screen(); !strings.Contains(s, "L jobs") {
		t.Errorf("the agents screen does not say how to open the jobs:\n%s", s)
	}
	h.settle(h.press("L"))
	if s := h.screen(); h.app.currentView != viewJobs || !strings.Contains(s, "wiki-tidy") {
		t.Errorf("L does not open the jobs:\n%s", s)
	}
}

// readJobsBehind reads the jobs as the refresh loop does, with the owner elsewhere.
func (h *harness) readJobsBehind() {
	m, cmd := h.app.readJobs()
	h.app = m.(App)
	h.settle(cmd)
}

func (h *harness) writeHealth(script string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.home, "health.sh"), []byte(script), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func TestJobs_TheHeaderCountsWhatNeedsALookOnItsOwn(t *testing.T) {
	h := jobsHarness(t, 200, 24)
	h.settle(h.send(tickMsg(time.Now())))
	if s := h.screen(); h.app.currentView != viewAgents || !strings.Contains(s, "✕1 failed !1 overdue") {
		t.Fatalf("the agents screen does not count the jobs:\n%s", s)
	}
	h.writeHealth(`echo '{"jobs":[{"label":"com.me.oce-map","status":"ok"},{"label":"com.me.wiki-tidy","status":"ok"},{"label":"com.me.backup","status":"ok"}]}'`)
	h.readJobsBehind()
	if s := h.screen(); strings.Contains(s, "overdue") || strings.Contains(s, "✕1 failed") {
		t.Errorf("fixed jobs still show in the header:\n%s", s)
	}
}

func TestJobs_AreReadAgainAfterFiveMinutes(t *testing.T) {
	h := newHarness(t, 100, 24)
	if !h.app.jobsDue(time.Now()) {
		t.Error("not due before the first reading")
	}
	m, _ := h.app.readJobs()
	at := m.(App).jobsReadAt
	if m.(App).jobsDue(at.Add(5*time.Minute-time.Second)) || !m.(App).jobsDue(at.Add(5*time.Minute)) {
		t.Error("due at another time than 5 minutes after the last reading")
	}
}

func TestJobs_AReadingThatFellShortKeepsTheCount(t *testing.T) {
	h := jobsHarness(t, 200, 24)
	h.readJobsBehind()
	h.send(jobsMsg{seq: h.app.jobsSeq, err: os.ErrPermission})
	h.writeHealth("exit 1") // the exit codes still list, but nothing says the jobs recovered
	h.readJobsBehind()
	if s := h.screen(); !strings.Contains(s, "✕1 failed !1 overdue") {
		t.Errorf("the count went away without a good reading:\n%s", s)
	}
}

func TestJobs_ReadingBehindDoesNotMoveTheCursorBeforeTheFirstVisit(t *testing.T) {
	h := jobsHarness(t, 100, 24)
	h.readJobsBehind()
	h.writeHealth(`echo '{"jobs":[{"label":"com.me.oce-map","status":"ok"},{"label":"com.me.wiki-tidy","status":"error"},{"label":"com.me.backup","status":"error"}]}'`)
	h.settle(h.command("jobs"))
	if j, _ := h.app.jobsView.Selected(); j.State != jobs.Failed {
		t.Errorf("opened on %s (%s), want the first that failed", j.Name, j.State)
	}
}
