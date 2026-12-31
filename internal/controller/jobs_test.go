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
	l := jobs.Listing{Jobs: []jobs.Job{{State: jobs.OK, Running: true}, {State: jobs.OK}, {State: jobs.Failed}, {State: jobs.Off}, {State: jobs.Off, Paused: true}}}
	total, parts := JobTally(l)
	if got, want := total+": "+strings.Join(parts, ", "), "5 jobs: 1 failed, 2 ok, 1 off, 1 paused, 1 running"; got != want {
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
		"off":     {State: jobs.Off},
		"paused":  {State: jobs.Off, Paused: true},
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

func TestActOnJobRemotely_OnlyListedJobs(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"com.me.tidy", "com.me.backup"} {
		if err := os.WriteFile(filepath.Join(dir, label+".plist"), []byte(`{"Label":"`+label+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = print ] && printf '\\tstate = not running\\n' || echo \"$@\" >> " + home + "/did\n"
	if err := os.WriteFile(filepath.Join(bin, "plutil"), []byte("#!/bin/sh\nPATH=/usr/bin:/bin\nfor f; do :; done\ncat \"$f\"\n"), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	cfg := config.JobsConfig{Launchd: config.LaunchdJobsConfig{LabelPrefixes: []string{"com.me."}}}
	ctx := context.Background()
	for _, listed := range [][]string{nil, {"tidy"}, {"com.me"}, {""}} {
		cfg.RemoteRun = listed
		if _, err := ActOnJobRemotely(ctx, cfg, home, "com.me.backup", JobRun); !errors.Is(err, jobs.ErrNotRemote) {
			t.Errorf("with %q listed: %v", listed, err)
		}
	}
	cfg.RemoteRun = []string{"backup"}
	for _, name := range []string{"nope", "backup"} { // a phone names a job by its label
		if _, err := ActOnJobRemotely(ctx, cfg, home, name, JobRun); !errors.Is(err, jobs.ErrNoJob) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "did")); err == nil {
		t.Fatal("a refused job was started")
	}
	for _, listed := range []string{"tidy", "com.me.tidy"} { // by name or by label
		cfg.RemoteRun = []string{listed}
		if said, err := ActOnJobRemotely(ctx, cfg, home, "com.me.tidy", JobRun); err != nil || said != "tidy started." {
			t.Errorf("with %q listed: %q, %v", listed, said, err)
		}
	}
}

func TestActOnJob_SaysWhatHappened(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, more := range map[string]string{"tidy": "", "server": `,"RunAtLoad":true`} {
		if err := os.WriteFile(filepath.Join(dir, "com.me."+name+".plist"), []byte(`{"Label":"com.me.`+name+`"`+more+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	for name, script := range map[string]string{
		"plutil": "for f; do :; done\ncat \"$f\"\n",
		"launchctl": `cd '` + home + `' || exit 1
case "$1" in
print) [ -e "off-${2##*/}" ] && { echo "Could not find service" >&2; exit 113; }; printf '\tstate = not running\n';;
bootout) touch "off-${2##*/}";;
bootstrap) rm "off-$(basename "$3" .plist)";;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nPATH=/usr/bin:/bin\n"+script), 0o700); err != nil { // #nosec G306 -- a program
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	cfg := config.JobsConfig{Launchd: config.LaunchdJobsConfig{LabelPrefixes: []string{"com.me."}}}
	for _, step := range []struct {
		name string
		act  JobAction
		want string
	}{
		{"tidy", JobRun, "tidy started."},
		{"tidy", JobPause, "tidy is paused. It will not start until you resume it."},
		{"tidy", JobResume, "tidy is on again. It starts at its next time."},
		{"server", JobPause, "server is paused. It will not start until you resume it."},
		{"server", JobResume, "server is on again. It also started now, as its job file asks."},
	} {
		if said, err := ActOnJob(context.Background(), cfg, home, step.name, step.act); err != nil || said != step.want {
			t.Errorf("%s %s = %q, %v; want %q", step.act, step.name, said, err, step.want)
		}
	}
	if said, err := ActOnJob(context.Background(), cfg, home, "tidy", "stop"); err == nil || said != "" {
		t.Errorf("an unknown action: %q, %v", said, err)
	}
}
