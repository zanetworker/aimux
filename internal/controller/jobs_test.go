package controller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zanetworker/aimux/internal/config"
	"github.com/zanetworker/aimux/internal/jobs"
)

func TestJobs_NoneIsNoError(t *testing.T) {
	l, err := ListJobs(context.Background(), config.JobsConfig{}, t.TempDir())
	if err != nil || len(l.Jobs) != 0 {
		t.Errorf("list = %+v, %v", l, err)
	}
	if _, err := JobLog(context.Background(), config.JobsConfig{}, t.TempDir(), "x", 5); !errors.Is(err, jobs.ErrNoJob) {
		t.Errorf("log: %v", err)
	}
}

func TestJobs_ReadsUnderHomeAndExpandsTilde(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, "a.log")
	for path, text := range map[string]string{
		filepath.Join(dir, "com.me.a.plist"): "",
		log:                                  "hello\n",
		filepath.Join(home, "health.sh"):     `echo '{"jobs":[{"label":"com.me.a","status":"error","log":"` + log + `"}]}'`,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.JobsConfig{Launchd: config.LaunchdJobsConfig{LabelPrefixes: []string{"com.me."}, HealthCommand: []string{"/bin/sh", "~/health.sh"}}}
	l, err := ListJobs(context.Background(), cfg, home)
	if err != nil || l.Warning != "" || len(l.Jobs) != 1 || l.Jobs[0].State != jobs.Failed {
		t.Fatalf("list = %+v, %v", l, err)
	}
	got, err := JobLog(context.Background(), cfg, home, "a", 5)
	if err != nil || strings.Join(got.Lines, "|") != "hello" {
		t.Errorf("log = %+v, %v", got, err)
	}
}

func TestJobTally(t *testing.T) {
	l := jobs.Listing{Jobs: []jobs.Job{{State: jobs.OK, Running: true}, {State: jobs.OK}, {State: jobs.Failed}, {State: jobs.Off}}}
	total, parts := JobTally(l)
	if got, want := total+": "+strings.Join(parts, ", "), "4 jobs: 1 failed, 2 ok, 1 off, 1 running"; got != want {
		t.Errorf("tally = %q, want %q", got, want)
	}
	if total, parts := JobTally(jobs.Listing{Jobs: []jobs.Job{{State: jobs.OK}}}); total != "1 job" || len(parts) != 1 {
		t.Errorf("one job: %q %q", total, parts)
	}
}

func TestJobWords(t *testing.T) {
	for want, j := range map[string]jobs.Job{
		"running": {State: jobs.OK, Running: true},
		"failed":  {State: jobs.Failed, Running: true}, // running again does not hide it
		"ok":      {State: jobs.OK},
	} {
		if got := JobWord(j); got != want {
			t.Errorf("JobWord(%+v) = %q, want %q", j, got, want)
		}
	}
	if got := JobLastRun(jobs.Job{Running: true, LastRun: "2026-12-28 12:00"}, time.Now()); got != "now" {
		t.Errorf("a running job last ran %q, want now", got)
	}
	now := time.Date(2026, 12, 31, 12, 0, 30, 0, time.Local)
	for last, want := range map[string]string{
		"2026-12-31 12:00": "just now", "2026-12-31 10:59": "1h ago", "2026-12-28 12:00": "3d ago", "": "-", "last week": "last week",
	} {
		if got := JobLastRun(jobs.Job{LastRun: last}, now); got != want {
			t.Errorf("JobLastRun(%q) = %q, want %q", last, got, want)
		}
	}
}
