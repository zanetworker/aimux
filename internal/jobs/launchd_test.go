package jobs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fixture is a home with job files and real programs standing in for launchctl, plutil and the health command, so
// the tests run on Linux too. A job file holds the JSON plutil would print.
func fixture(t *testing.T, health string) (*Launchd, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for label, plist := range map[string]string{
		"com.me.alpha":   `{"Label":"com.me.alpha","StartCalendarInterval":{"Hour":2,"Minute":0}}`,
		"com.me.beta":    `{"Label":"com.me.beta","KeepAlive":true}`,
		"com.me.gamma":   `{"Label":"com.me.gamma","StartInterval":300}`,
		"com.me.delta":   `{"Label":"com.me.delta"}`,
		"com.me.eps":     `{"Label":"com.me.eps","RunAtLoad":true}`,
		"com.other.beta": `not a job file`,
	} {
		write(t, filepath.Join(dir, label+".plist"), plist, 0o600)
	}
	launchctl := filepath.Join(home, "launchctl")
	write(t, launchctl, `#!/bin/sh
case "$2" in
*com.me.alpha) printf '	state = not running\n	runs = 3\n	last exit code = 0\n	stdout path = `+home+`/alpha.out\n	stderr path = `+home+`/alpha.err\n';;
*com.me.beta) printf '	state = running\n	runs = 2\n	pid = 412\n	last terminating signal = Terminated: 15\n';;
*com.me.gamma) printf '	state = not running\n	runs = 9\n	last exit code = 78: EX_CONFIG\n	stdout path = /dev/null\n';;
*com.me.delta) echo 'Could not find service "com.me.delta" in domain for user gui: 501' >&2; exit 113;;
*com.me.eps) printf '	state = not running\n	runs = 0\n	last exit code = (never exited)\n';;
*) echo 'something else went wrong' >&2; exit 1;;
esac
`, 0o700)
	plutil := filepath.Join(home, "plutil")
	write(t, plutil, "#!/bin/sh\nfor f; do :; done\ncat \"$f\"\n", 0o700)
	l := &Launchd{Dir: dir, Prefixes: []string{"com.me."}, Launchctl: launchctl, Plutil: plutil,
		AskTimeout: time.Minute, HealthTimeout: time.Minute} // starting many new scripts at once can take a while
	if health != "" {
		script := filepath.Join(home, "health")
		write(t, script, "#!/bin/sh\n"+health, 0o700)
		l.HealthCommand = []string{script}
	}
	return l, home
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	// No process starts while the file is open for writing: a child that inherits it makes Linux refuse to run the
	// script ("text file busy").
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(text), mode); err != nil { // #nosec G703 -- a test's temp folder
		t.Fatal(err)
	}
}

func byName(t *testing.T, l Listing) map[string]Job {
	t.Helper()
	m := map[string]Job{}
	for _, j := range l.Jobs {
		m[j.Name] = j
	}
	return m
}

func names(l Listing) string {
	var n []string
	for _, j := range l.Jobs {
		n = append(n, j.Name)
	}
	return strings.Join(n, " ")
}

func TestList_WithoutAnySetupLaunchdSaysHowRunsWent(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	write(t, filepath.Join(home, "alpha.out"), "done\n", 0o600)
	at := time.Date(2026, 12, 30, 2, 32, 0, 0, time.Local)
	if err := os.Chtimes(filepath.Join(home, "alpha.out"), at, at); err != nil {
		t.Fatal(err)
	}
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n, want := names(got), "gamma eps alpha beta delta"; n != want { // failed, unknown, ok, off
		t.Errorf("order = %q, want %q", n, want)
	}
	m := byName(t, got)
	for name, want := range map[string]Job{
		"alpha": {State: OK, Schedule: "daily 02:00", LastRun: "2026-12-30 02:32", LogPath: filepath.Join(home, "alpha.out")},
		"beta":  {State: OK, Running: true, Schedule: "always on"},
		"gamma": {State: Failed, Schedule: "every 5 min", Problem: "exit code 78: EX_CONFIG"},
		"delta": {State: Off, Schedule: "on demand"},
		"eps":   {State: Unknown, Schedule: "at login", Problem: "it has not run since you logged in"}, // has not run since login
	} {
		want.Name, want.Label = name, "com.me."+name
		if m[name] != want {
			t.Errorf("%s = %+v\nwant %+v", name, m[name], want)
		}
	}
	if got.Warning != "" {
		t.Errorf("warning = %q, want none", got.Warning)
	}
}

func TestList_ARunningJobsLogDoesNotSayWhenItLastRan(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	write(t, filepath.Join(home, "beta.out"), "serving\n", 0o600)
	raw, err := os.ReadFile(l.Launchctl)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l.Launchctl, strings.Replace(string(raw), "pid = 412", "stdout path = "+home+"/beta.out", 1), 0o700)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b := byName(t, got)["beta"]; b.LastRun != "" || b.LogPath != filepath.Join(home, "beta.out") {
		t.Errorf("beta = %+v, want its log and no last run", b)
	}
}

func TestList_TheLabelInTheFileWinsOverTheFilesName(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "")
	if err := os.Rename(filepath.Join(l.Dir, "com.me.alpha.plist"), filepath.Join(l.Dir, "renamed.plist")); err != nil {
		t.Fatal(err)
	}
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := byName(t, got)["alpha"]; a.Label != "com.me.alpha" || a.State != OK {
		t.Errorf("alpha = %+v in %q", a, names(got))
	}
}

func TestList_NoPrefixListsEveryJobByItsWholeLabel(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "")
	l.Prefixes = nil
	got, err := l.List(context.Background())
	if err != nil || len(got.Jobs) != 6 {
		t.Fatalf("got %q, %v; want all six", names(got), err)
	}
	other := byName(t, got)["com.other.beta"]
	if other.State != Unknown || other.Schedule != "" { // launchctl failed, and its job file cannot be read
		t.Errorf("other = %+v", other)
	}
}

func TestList_TwoPrefixesKeepSameNamedJobsApart(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "")
	l.Prefixes = []string{"com.me.", "com.other."}
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := byName(t, got)
	if m["com.me.beta"].Label == "" || m["com.other.beta"].Label == "" || m["alpha"].Label == "" {
		t.Errorf("names = %q", names(got))
	}
}

func TestList_TheHealthCommandKnowsMoreThanAnExitCode(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, `cat <<'J'
{"jobs":[
 {"label":"com.me.alpha","status":"error","schedule":"some nights","last_run":"2026-12-29 02:00","error_line":"==> ERROR: it broke","description":"Tidies."},
 {"label":"com.me.beta","status":"ok","overdue":true},
 {"label":"com.me.delta","status":"ok"},
 {"label":"com.gone.job","status":"error"}
]}
J
`)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := byName(t, got)
	if a := m["alpha"]; a.State != Failed || a.Problem != "ERROR: it broke" || a.LastRun != "2026-12-29 02:00" || a.Description != "Tidies." || a.Schedule != "daily 02:00" {
		t.Errorf("alpha = %+v", a)
	}
	if b := m["beta"]; b.State != Overdue || !b.Running || b.Problem == "" {
		t.Errorf("beta = %+v, want overdue, with why, and running", b)
	}
	if g := m["gamma"]; g.State != Failed { // not mentioned: launchd's word stands
		t.Errorf("gamma = %+v", g)
	}
	if d := m["delta"]; d.State != Off {
		t.Errorf("delta = %+v, want off: launchd will not start it", d)
	}
	if len(got.Jobs) != 5 {
		t.Errorf("jobs = %q", names(got))
	}
}

// launchctlSays puts body in place of what launchctl prints for com.me.alpha.
func launchctlSays(t *testing.T, l *Launchd, body string) {
	t.Helper()
	raw, err := os.ReadFile(l.Launchctl)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l.Launchctl, strings.Replace(string(raw), "case \"$2\" in\n", "case \"$2\" in\n*com.me.alpha) "+body+";;\n", 1), 0o700)
}

func TestList_AFailureStaysWhileTheJobRunsAgain(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "")
	launchctlSays(t, l, `printf '\tstate = running\n\tlast exit code = 3\n'`)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := byName(t, got)["alpha"]; a.State != Failed || !a.Running || a.Problem != "exit code 3" {
		t.Errorf("alpha = %+v, want failed and running", a)
	}
}

// launchd gives the signal in place of an exit code. A crash is a failure; a stop someone asked for is not.
func TestList_ACrashIsAFailureAndAStopIsNot(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		says    string
		state   State
		problem string
	}{
		"crashed":                {`\tstate = not running\n\tlast terminating signal = Segmentation fault: 11\n`, Failed, "stopped by Segmentation fault: 11"},
		"crashed, runs again":    {`\tstate = running\n\tlast terminating signal = Abort trap: 6\n`, Failed, "stopped by Abort trap: 6"},
		"stopped":                {`\tstate = not running\n\tlast terminating signal = Terminated: 15\n`, Unknown, ""},
		"restarted by its owner": {`\tstate = running\n\tlast terminating signal = Killed: 9\n`, OK, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, _ := fixture(t, "")
			launchctlSays(t, l, "printf '"+tc.says+"'")
			got, err := l.List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if a := byName(t, got)["alpha"]; a.State != tc.state || a.Problem != tc.problem {
				t.Errorf("alpha = %q %q, want %q %q", a.State, a.Problem, tc.state, tc.problem)
			}
		})
	}
}

// Running again proves nothing about the run before: with the health command failing, its exit code 0 does not either.
func TestList_WithoutHealthARunningJobsLastRunIsUnknownToo(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "exit 3")
	launchctlSays(t, l, `printf '\tstate = running\n\tlast exit code = 0\n'`)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := byName(t, got)["alpha"]; a.State != Unknown || !a.Running {
		t.Errorf("alpha = %+v, want unknown and running", a)
	}
}

func TestList_AHealthCommandGivenUpLeavesNothingRunning(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	pidFile, script := filepath.Join(home, "child.pid"), filepath.Join(home, "slow-health")
	write(t, script, "#!/bin/sh\nsleep 300 &\necho $! > "+pidFile+".new\nmv "+pidFile+".new "+pidFile+"\nwait\n", 0o700)
	l.HealthCommand = []string{script}
	ctx, giveUp := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = l.List(ctx) }()
	pid := 0
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(time.Minute); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	wait("the health command did not start", func() bool {
		raw, err := os.ReadFile(pidFile) // #nosec G304 -- a file this test wrote
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		return pid > 0
	})
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	giveUp()
	<-done
	wait("the health command's child still runs", func() bool {
		stat, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() // #nosec G204 -- a number
		return len(strings.TrimSpace(string(stat))) == 0 || stat[0] == 'Z'
	})
}

// However it ends, it can leave a child that holds its output open. The child goes, or every reading would leave one more.
func TestList_AChildTheHealthCommandLeftIsStopped(t *testing.T) {
	t.Parallel()
	for _, exit := range []string{"0", "3"} {
		t.Run("exit "+exit, func(t *testing.T) { t.Parallel(); leftChildIsStopped(t, exit) })
	}
}

func leftChildIsStopped(t *testing.T, exit string) {
	t.Helper()
	l, home := fixture(t, "")
	pidFile, script := filepath.Join(home, "child.pid"), filepath.Join(home, "careless-health")
	write(t, script, "#!/bin/sh\nsleep 300 &\necho $! > "+pidFile+"\necho '{\"jobs\":[]}'\nexit "+exit+"\n", 0o700)
	l.HealthCommand = []string{script}
	if _, err := l.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidFile) // #nosec G304 -- a file this test wrote
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		stat, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() // #nosec G204 -- a number
		if len(strings.TrimSpace(string(stat))) == 0 || stat[0] == 'Z' {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the child still runs")
		}
	}
}

func TestList_AHangingLaunchctlOrPlutilDoesNotHangTheList(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "")
	l.AskTimeout = 8 * time.Second
	launchctlSays(t, l, "sleep 60")
	write(t, l.Plutil, "#!/bin/sh\nfor f; do :; done\ncase \"$f\" in *beta*) sleep 60;; esac\ncat \"$f\"\n", 0o700)
	start := time.Now()
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := byName(t, got)
	if m["alpha"].State != Unknown || m["alpha"].Problem != "launchctl did not answer" || m["beta"].Schedule != "" || len(got.Jobs) != 5 {
		t.Errorf("alpha = %+v, beta = %+v, %d jobs", m["alpha"], m["beta"], len(got.Jobs))
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("took %s", took)
	}
}

func TestList_AWarningFromPlutilDoesNotSpoilItsJSON(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "")
	write(t, l.Plutil, "#!/bin/sh\nfor f; do :; done\necho 'a warning' >&2\ncat \"$f\"\n", 0o700)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s := byName(t, got)["alpha"].Schedule; s != "daily 02:00" {
		t.Errorf("schedule = %q", s)
	}
}

func TestLog_ANameNeverMeansAnotherJobsLabel(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	label := "com.me.com.me.alpha" // without the prefix: another job's label
	write(t, filepath.Join(l.Dir, label+".plist"), `{"Label":"`+label+`"}`, 0o600)
	write(t, filepath.Join(home, "alpha.out"), "alpha\n", 0o600)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if j := byName(t, got)[label]; j.Label != label {
		t.Errorf("names = %q, want %q by its whole label", names(got), label)
	}
	if log, err := l.Log(context.Background(), "com.me.alpha", 5); err != nil || log.Job != "alpha" {
		t.Errorf("log = %+v, %v", log, err)
	}
}

func TestLog_APipeIsRefusedNotWaitedFor(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	pipe := filepath.Join(home, "pipe")
	if err := exec.Command("mkfifo", pipe).Run(); err != nil { // #nosec G204 -- a path in a temp folder
		t.Skip(err)
	}
	l, _ = fixture(t, `echo '{"jobs":[{"label":"com.me.alpha","status":"ok","log":"`+pipe+`"}]}'`)
	done := make(chan error, 1)
	go func() { _, err := l.Log(context.Background(), "alpha", 5); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("still waiting for the pipe")
	}
}

func TestLog_AHugeLastLineKeepsItsEnd(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	write(t, filepath.Join(home, "alpha.out"), "first\n"+strings.Repeat("x", logTail+10)+"THE END\n", 0o600)
	got, err := l.Log(context.Background(), "alpha", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 1 || !strings.HasPrefix(got.Lines[0], "…") || !strings.HasSuffix(got.Lines[0], "THE END") {
		t.Errorf("%d lines", len(got.Lines))
	}
}

func TestSchedule(t *testing.T) {
	t.Parallel()
	for plist, want := range map[string]string{
		`{"StartCalendarInterval":{"Hour":2,"Minute":5}}`:                                                                                           "daily 02:05",
		`{"StartCalendarInterval":{"Weekday":1,"Hour":9,"Minute":0}}`:                                                                               "weekly Mon 09:00",
		`{"StartCalendarInterval":{"Weekday":7,"Hour":9,"Minute":0}}`:                                                                               "weekly Sun 09:00",
		`{"StartCalendarInterval":{"Day":1,"Hour":6,"Minute":0}}`:                                                                                   "monthly day 1 06:00",
		`{"StartCalendarInterval":{"Month":3,"Day":1,"Hour":0,"Minute":0}}`:                                                                         "yearly 1 Mar 00:00",
		`{"StartCalendarInterval":{"Minute":15}}`:                                                                                                   "hourly at :15",
		`{"StartCalendarInterval":[{"Hour":2,"Minute":0},{"Hour":14,"Minute":0}]}`:                                                                  "daily 02:00, 14:00",
		`{"StartCalendarInterval":[{"Weekday":0,"Hour":1,"Minute":0},{"Weekday":3,"Hour":1,"Minute":0}]}`:                                           "weekly Sun, Wed 01:00",
		`{"StartCalendarInterval":[{"Weekday":0,"Hour":1,"Minute":0},{"Weekday":3,"Hour":2,"Minute":0}]}`:                                           "weekly Sun 01:00, weekly Wed 02:00",
		`{"StartCalendarInterval":[{"Hour":1,"Minute":0},{"Hour":2,"Minute":0},{"Hour":3,"Minute":0},{"Hour":4,"Minute":0},{"Hour":5,"Minute":0}]}`: "daily 01:00, 02:00 and 3 more",
		`{"StartCalendarInterval":[{"Hour":1,"Minute":0},{"Day":2,"Hour":0,"Minute":0},{"Day":3,"Hour":0,"Minute":0},{"Minute":5}]}`:                "daily 01:00, monthly day 2 00:00 and 2 more",
		// A field left out matches every value: these run more often than one time a day would say.
		`{"StartCalendarInterval":{"Hour":2}}`:                                  "on a calendar",
		`{"StartCalendarInterval":{"Weekday":1,"Day":3,"Hour":2,"Minute":0}}`:   "on a calendar",
		`{"StartCalendarInterval":{"Month":3,"Hour":2,"Minute":0}}`:             "on a calendar",
		`{"StartCalendarInterval":{"Weekday":9,"Hour":9,"Minute":0}}`:           "on a calendar",
		`{"StartCalendarInterval":{}}`:                                          "on a calendar",
		`{"StartCalendarInterval":[]}`:                                          "on demand",
		`{"StartCalendarInterval":"soon"}`:                                      "on a calendar",
		`{"StartCalendarInterval":{"Hour":4,"Minute":30},"StartInterval":7200}`: "daily 04:30, every 2 h",
		`{"StartInterval":300,"WatchPaths":["/x"]}`:                             "every 5 min, when files change",
		`{"StartInterval":45}`:                                                  "every 45 s",
		`{"StartInterval":300}`:                                                 "every 5 min",
		`{"StartInterval":7200}`:                                                "every 2 h",
		`{"KeepAlive":true,"StartInterval":300}`:                                "always on",
		`{"KeepAlive":{"SuccessfulExit":false},"StartInterval":300}`:            "every 5 min, restarts on conditions",
		`{"KeepAlive":false,"RunAtLoad":true}`:                                  "at login",
		`{"WatchPaths":["/tmp/x"]}`:                                             "when files change",
		`{}`:                                                                    "on demand",
		`not json`:                                                              "",
	} {
		if got := schedule([]byte(plist)); got != want {
			t.Errorf("%s: %q, want %q", plist, got, want)
		}
	}
}

func TestList_HealthWordsBecomeStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		facts string
		want  State
	}{
		{`"status":"ok"`, OK},
		{`"status":"ok","overdue":true`, Overdue},
		{`"status":"waiting"`, Waiting},
		{`"status":"waiting","overdue":true`, Overdue},
		{`"status":"error"`, Failed},
		{`"status":"no log"`, OK}, // it does not know: launchd's exit code 0 stands
		{`"status":"a word from the future"`, OK},
	} {
		l, _ := fixture(t, `echo '{"jobs":[{"label":"com.me.alpha",`+tc.facts+`}]}'`)
		got, err := l.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if s := byName(t, got)["alpha"].State; s != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.facts, s, tc.want)
		}
	}
}

func TestList_AHealthCommandThatFailsIsNotReplacedByExitCodes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ health, warning string }{
		"it fails":     {"echo 'no such file' >&2; exit 3", "no such file"},
		"not JSON":     {"echo hello", "did not print the JSON"},
		"no jobs list": {`echo '{"problems":[]}'`, "did not print the JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, _ := fixture(t, tc.health)
			got, err := l.List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			m := byName(t, got)
			// The owner set it because exit codes do not tell: 0 proves nothing, anything else still does.
			if m["alpha"].State != Unknown || m["gamma"].State != Failed {
				t.Errorf("alpha %q, gamma %q; want unknown, failed", m["alpha"].State, m["gamma"].State)
			}
			if !strings.Contains(got.Warning, tc.warning) {
				t.Errorf("warning = %q, want %q in it", got.Warning, tc.warning)
			}
		})
	}
}

// Overdue is no word on how the last run went, so a failed one stays failed.
func TestList_OverdueDoesNotHideAFailure(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, `echo '{"jobs":[{"label":"com.me.gamma","status":"no log","overdue":true}]}'`)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if g := byName(t, got)["gamma"]; g.State != Failed || g.Problem != "exit code 78: EX_CONFIG" {
		t.Errorf("gamma = %q %q, want failed with its exit code", g.State, g.Problem)
	}
}

func TestList_AHealthCommandThatHangsIsGivenUp(t *testing.T) {
	t.Parallel()
	l, _ := fixture(t, "sleep 30")
	l.HealthTimeout = 200 * time.Millisecond
	start := time.Now()
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %s", took)
	}
	if !strings.Contains(got.Warning, "took longer than") {
		t.Errorf("warning = %q", got.Warning)
	}
}

func TestList_NoJobsFolderIsAnEmptyList(t *testing.T) {
	t.Parallel()
	l := &Launchd{Dir: filepath.Join(t.TempDir(), "none")}
	got, err := l.List(context.Background())
	if err != nil || len(got.Jobs) != 0 {
		t.Errorf("got %+v, %v; want no jobs, no error", got, err)
	}
}

func TestLog_LastLinesOfTheFileHealthNames(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "alpha.log")
	write(t, log, "one\ntwo\nthree\n", 0o600)
	l, _ := fixture(t, `echo '{"jobs":[{"label":"com.me.alpha","status":"ok","log":"`+log+`"}]}'`)
	got, err := l.Log(context.Background(), "alpha", 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != log || strings.Join(got.Lines, "|") != "two|three" {
		t.Errorf("got %+v", got)
	}
	if all, _ := l.Log(context.Background(), "alpha", 50); len(all.Lines) != 3 {
		t.Errorf("asked for more than there is: %q", all.Lines)
	}
	if none, err := l.Log(context.Background(), "alpha", -3); err != nil || len(none.Lines) != 0 {
		t.Errorf("a negative count: %q, %v; want no lines", none.Lines, err)
	}
}

func TestLog_ABigFileIsReadFromItsEnd(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "alpha.log")
	write(t, log, strings.Repeat("x", 3*logTail)+"\nlast\n", 0o600)
	l, _ := fixture(t, `echo '{"jobs":[{"label":"com.me.alpha","status":"ok","log":"`+log+`"}]}'`)
	got, err := l.Log(context.Background(), "alpha", 10)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Lines, "|") != "last" { // the cut first line is left out
		t.Errorf("got %d lines", len(got.Lines))
	}
}

func TestLog_WithoutHealthItIsTheJobsOwnOutput(t *testing.T) {
	t.Parallel()
	l, home := fixture(t, "")
	write(t, filepath.Join(home, "alpha.out"), "", 0o600)
	write(t, filepath.Join(home, "alpha.err"), "what broke\n", 0o600)
	got, err := l.Log(context.Background(), "alpha", 5)
	if err != nil || strings.Join(got.Lines, "|") != "what broke" { // the output is empty, the errors are not
		t.Errorf("got %+v, %v", got, err)
	}
	if byLabel, err := l.Log(context.Background(), "com.me.alpha", 5); err != nil || byLabel.Path != got.Path {
		t.Errorf("by its label: %+v, %v", byLabel, err)
	}
	if _, err := l.Log(context.Background(), "gamma", 5); !errors.Is(err, ErrNoLog) { // /dev/null
		t.Errorf("a job without a log: %v, want ErrNoLog", err)
	}
}

func TestList_ReadsARealJobFileWithMacOSsPlutil(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" { // Linux has a plutil of its own, without -convert json
		t.Skip("plutil is macOS only")
	}
	l, _ := fixture(t, "")
	l.Plutil = ""
	write(t, filepath.Join(l.Dir, "com.me.alpha.plist"), `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>Label</key><string>com.me.alpha</string>
<key>StartCalendarInterval</key><dict><key>Weekday</key><integer>0</integer><key>Hour</key><integer>4</integer><key>Minute</key><integer>0</integer></dict></dict></plist>
`, 0o600)
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s := byName(t, got)["alpha"].Schedule; s != "weekly Sun 04:00" {
		t.Errorf("schedule = %q", s)
	}
}

func TestLog_Refusals(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "none.log")
	l, _ := fixture(t, `echo '{"jobs":[{"label":"com.me.alpha","status":"ok","log":"`+missing+`"}]}'`)
	if _, err := l.Log(context.Background(), "nope", 5); !errors.Is(err, ErrNoJob) {
		t.Errorf("unknown job: %v, want ErrNoJob", err)
	}
	if _, err := l.Log(context.Background(), "../../etc/passwd", 5); !errors.Is(err, ErrNoJob) {
		t.Errorf("a path for a name: %v, want ErrNoJob", err)
	}
	if _, err := l.Log(context.Background(), "alpha", 5); !errors.Is(err, ErrNoLog) {
		t.Errorf("a log that is not there: %v, want ErrNoLog", err)
	}
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := byName(t, got)["alpha"]; a.LogPath != "" {
		t.Errorf("a log that is not there is offered: %q", a.LogPath)
	}
}

func TestLogAndProblem_CannotDriveTheTerminal(t *testing.T) {
	t.Parallel()
	log := filepath.Join(t.TempDir(), "alpha.log")
	write(t, log, "\x1b]0;owned\x07\x1b[31mred\x1b[0m\tend\x9b2J\r\n", 0o600)
	l, _ := fixture(t, `cat <<'J'
{"jobs":[{"label":"com.me.alpha","status":"error","error_line":"\u001b[2Jboom","log":"`+log+`"}]}
J
`)
	got, err := l.Log(context.Background(), "alpha", 5)
	if err != nil {
		t.Fatal(err)
	}
	if want := "red end"; strings.Join(got.Lines, "|") != want {
		t.Errorf("lines = %q, want %q", got.Lines, want)
	}
	list, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := byName(t, list)["alpha"].Problem; p != "boom" {
		t.Errorf("problem = %q, want boom", p)
	}
}

func TestList_TheHealthCommandRunsInItsOwnFolder(t *testing.T) {
	l, home := fixture(t, `[ -e ./here ] && echo '{"jobs":[{"label":"com.me.alpha","status":"error","error_line":"the wrong folder"}]}' || echo '{"jobs":[]}'`)
	untrusted := t.TempDir() // where aimux was started
	write(t, filepath.Join(untrusted, "here"), "", 0o600)
	t.Chdir(untrusted)
	l.HealthDir = home
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := byName(t, got)["alpha"]; a.State != OK {
		t.Errorf("alpha = %+v: the command ran where aimux was started", a)
	}
}

func TestLog_ARelativePathIsUnderTheHealthCommandsFolder(t *testing.T) {
	l, home := fixture(t, `echo '{"jobs":[{"label":"com.me.alpha","status":"ok","log":"logs/a.log"}]}'`)
	if err := os.Mkdir(filepath.Join(home, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "logs", "a.log"), "right\n", 0o600)
	t.Chdir(t.TempDir())
	l.HealthDir = home
	got, err := l.Log(context.Background(), "alpha", 5)
	if err != nil || strings.Join(got.Lines, "") != "right" {
		t.Errorf("log = %+v, %v", got, err)
	}
}
