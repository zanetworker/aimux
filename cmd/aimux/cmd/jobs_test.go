package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"

	"github.com/zanetworker/aimux/internal/jobs"
)

// jobsHome is a home with two launchd jobs, a health script and a config that points at them.
func jobsHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	log := filepath.Join(home, "tidy.log")
	for path, text := range map[string]string{
		"Library/LaunchAgents/com.me.tidy.plist":   `{"Label":"com.me.tidy"}`,
		"Library/LaunchAgents/com.me.backup.plist": `{"Label":"com.me.backup"}`,
		"tidy.log":           "start\nstep\nERROR: it broke\n",
		"health.sh":          `echo '{"jobs":[{"label":"com.me.tidy","status":"error","schedule":"daily 02:00","last_run":"2026-12-30 02:32","error_line":"ERROR: it broke","log":"` + log + `"},{"label":"com.me.backup","status":"ok","schedule":"weekly Sun 04:00"}]}'`,
		".aimux/config.yaml": "jobs:\n  launchd:\n    label_prefixes: [com.me.]\n    health_command: [/bin/sh, ~/health.sh]\n",
	} {
		full := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func runJobs(t *testing.T, args ...string) (string, error) {
	t.Helper()
	was := jsonOutput
	t.Cleanup(func() { jsonOutput = was })
	c := newJobsCmd()
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), err
}

func jobsFixture() (jobs.Listing, time.Time) {
	return jobs.Listing{Jobs: []jobs.Job{
		{Name: "competitive-refresh", State: jobs.Failed, LastRun: "2026-12-30 10:37", Schedule: "weekly Sun 01:00", Problem: "TIMEOUT: platforms killed after 900s, and then it went on about it"},
		{Name: "oce-map", LogPath: "/x/map.log", State: jobs.Overdue, Schedule: "daily 07:30", Problem: "it has not run when it should have"},
		{Name: "backup", State: jobs.OK, Running: true, LastRun: "2026-12-31 00:31", Schedule: "always on"},
		{Name: "tidy", State: jobs.OK, LastRun: "2026-12-30 02:32", Schedule: "daily 02:00"},
		{Name: "old", State: jobs.Off, Schedule: "at login"},
	}}, time.Date(2026, 12, 31, 0, 41, 0, 0, time.Local)
}

func TestWriteJobs_PipedIsWholeAndPlain(t *testing.T) {
	l, now := jobsFixture()
	var out bytes.Buffer
	if err := writeJobs(&out, l, jobsStyle{now: now}); err != nil {
		t.Fatal(err)
	}
	want := `5 jobs  1 failed · 1 overdue · 2 ok · 1 off · 1 running

NEEDS A LOOK         LAST RUN  SCHEDULE          WHY
competitive-refresh  14h ago   weekly Sun 01:00  TIMEOUT: platforms killed after 900s, and then it went on about it
oce-map              -         daily 07:30       it has not run when it should have
Read a log: aimux jobs logs oce-map

JOB                  LAST RUN  SCHEDULE          STATE
backup               now       always on         running
tidy                 22h ago   daily 02:00       ok
old                  -         at login          off
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestWriteJobs_FitsTheTerminal(t *testing.T) {
	l, now := jobsFixture()
	for _, width := range []int{100, 80, 60} {
		var out bytes.Buffer
		if err := writeJobs(&out, l, jobsStyle{now: now, width: width, color: true}); err != nil {
			t.Fatal(err)
		}
		plain := escapes.ReplaceAllString(out.String(), "")
		for _, line := range strings.Split(plain, "\n") {
			if n := runewidth.StringWidth(line); n > width {
				t.Errorf("width %d: %d columns: %q", width, n, line)
			}
		}
		if !strings.Contains(plain, "TIMEOUT: platforms killed") { // narrow, the reason goes under its job
			t.Errorf("width %d: the reason is gone:\n%s", width, plain)
		}
		if !strings.Contains(out.String(), "\x1b[31m") {
			t.Errorf("width %d: a failure is not red", width)
		}
	}
}

func TestWriteJobs_TheLogHintCanBeCopied(t *testing.T) {
	name := "com.amazon.codewhisperer.launcher.of.everything"
	for path, want := range map[string]bool{"/x/log": true, "": false} {
		var out bytes.Buffer
		l := jobs.Listing{Jobs: []jobs.Job{{Name: name, State: jobs.Failed, LogPath: path}}}
		if err := writeJobs(&out, l, jobsStyle{width: 60}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), "\n  aimux jobs logs "+name+"\n"); got != want {
			t.Errorf("log %q: hint = %v, want %v:\n%s", path, got, want, out.String())
		}
	}
}

func TestWriteJobs_TheLogHintIsSafeToPaste(t *testing.T) {
	for name, want := range map[string]string{"a b;rm": "aimux jobs logs 'a b;rm'\n", "-x": "aimux jobs logs -- -x\n"} {
		var out bytes.Buffer
		l := jobs.Listing{Jobs: []jobs.Job{{Name: name, State: jobs.Failed, LogPath: "/x"}}}
		if err := writeJobs(&out, l, jobsStyle{}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}

func TestWriteJobs_AllFineHasNoProblemTable(t *testing.T) {
	var out bytes.Buffer
	l := jobs.Listing{Warning: "the health command failed: exit status 3", Jobs: []jobs.Job{{Name: "tidy", State: jobs.OK}}}
	if err := writeJobs(&out, l, jobsStyle{}); err != nil {
		t.Fatal(err)
	}
	want := "1 job  1 ok\n! the health command failed: exit status 3\n\nJOB   LAST RUN  SCHEDULE  STATE\ntidy  -         -         ok\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestJobs_ListReadsTheConfig(t *testing.T) {
	jobsHome(t)
	out, err := runJobs(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2 jobs  1 failed", "tidy", "it broke", "backup"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestJobs_JSON(t *testing.T) {
	jobsHome(t)
	out, err := runJobs(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Jobs []struct{ Name, State, Problem string }
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	if len(doc.Jobs) != 2 || doc.Jobs[0].Name != "tidy" || doc.Jobs[0].State != "failed" || doc.Jobs[0].Problem != "ERROR: it broke" {
		t.Errorf("doc = %+v", doc)
	}
}

func TestJobs_Logs(t *testing.T) {
	jobsHome(t)
	out, err := runJobs(t, "logs", "tidy", "-n", "2")
	if err != nil || out != "step\nERROR: it broke\n" {
		t.Errorf("logs = %q, %v", out, err)
	}
	if _, err := runJobs(t, "logs", "nope"); err == nil || !strings.Contains(err.Error(), "no such job: nope") {
		t.Errorf("unknown job: %v", err)
	}
	if _, err := runJobs(t, "logs", "tidy", "-n", "0"); err == nil || !strings.Contains(err.Error(), "at least 1") {
		t.Errorf("no lines: %v", err)
	}
}

func TestJobs_WithoutAnyJobs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if out, err := runJobs(t); err != nil || !strings.Contains(out, "No launchd jobs") {
		t.Errorf("out = %q, %v", out, err)
	}
	if out, err := runJobs(t, "--json"); err != nil || !strings.Contains(out, `"jobs": []`) {
		t.Errorf("json = %q, %v", out, err)
	}
}

// The health command runs in a process group of its own, so Ctrl+C reaches it only through aimux.
func TestJobs_CtrlCStopsTheHealthCommand(t *testing.T) {
	for _, args := range [][]string{{}, {"logs", "tidy"}} {
		jobsHome(t)
		home := os.Getenv("HOME")
		started := filepath.Join(home, "started")
		if err := os.WriteFile(filepath.Join(home, "health.sh"), []byte("touch "+started+"\nexec sleep 14\n"), 0o600); err != nil { // #nosec G703 -- a temp home
			t.Fatal(err)
		}
		// Caught here too, so an aimux that ignores the signal fails the test and does not end it.
		caught := make(chan os.Signal, 1)
		signal.Notify(caught, os.Interrupt)
		defer signal.Stop(caught)
		go func() {
			for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(started); err == nil { // #nosec G703 -- a temp home
					_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
					return
				}
			}
		}()
		out, err := runJobs(t, args...)
		if err == nil || !strings.Contains(err.Error(), "interrupted") || strings.Contains(out, "tidy  ") {
			t.Errorf("%v: error %v, want interrupted and no list:\n%s", args, err, out)
		}
	}
}

// fakeLaunchctl stands in for launchctl, its state in files under home: off-<label> and running-<label>.
func fakeLaunchctl(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
cd "$HOME" || exit 1
job="${2##*/}"
case "$1" in
print) [ -e "off-$job" ] && { echo "Could not find service" >&2; exit 113; }; [ -e "running-$job" ] && printf '\tstate = running\n' || printf '\tstate = not running\n\tlast exit code = 0\n';;
print-disabled) for f in off-*; do [ -e "$f" ] && printf '\t\t"%s" => disabled\n' "${f#off-}"; done; exit 0;;
kickstart) touch "running-$job";;
bootout) touch "off-$job";;
bootstrap) rm -f "off-$(basename "$3" .plist)";;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "plutil"), []byte("#!/bin/sh\nPATH=/usr/bin:/bin\nfor f; do :; done\ncat \"$f\"\n"), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o700); err != nil { // #nosec G306 -- a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestJobs_RunPauseAndResume(t *testing.T) {
	jobsHome(t)
	fakeLaunchctl(t)
	for _, step := range []struct{ act, want, state string }{
		{"pause", "backup is paused. It will not start until you resume it.\n", "1 paused"},
		{"resume", "backup is on again. It starts at its next time.\n", "1 ok"},
		{"run", "backup started.\n", "1 running"},
	} {
		if out, err := runJobs(t, step.act, "backup"); err != nil || out != step.want {
			t.Errorf("%s = %q, %v; want %q", step.act, out, err, step.want)
		}
		if out, err := runJobs(t); err != nil || !strings.Contains(out, step.state) {
			t.Errorf("after %s there is no %q in:\n%s %v", step.act, step.state, out, err)
		}
	}
	for _, act := range []string{"run", "pause"} {
		if out, err := runJobs(t, act, "backup"); err == nil || !strings.Contains(err.Error(), "backup: it is running now") || strings.Contains(out, "started") {
			t.Errorf("%s of a running job: %q, %v", act, out, err)
		}
	}
	if _, err := runJobs(t, "run", "nope"); err == nil || !strings.Contains(err.Error(), "no such job: nope") {
		t.Errorf("unknown job: %v", err)
	}
	out, err := runJobs(t, "pause", "tidy", "--json")
	var doc map[string]string
	if err != nil || json.Unmarshal([]byte(out), &doc) != nil || doc["job"] != "tidy" || doc["action"] != "pause" || doc["message"] == "" {
		t.Errorf("json = %q, %v", out, err)
	}
}
