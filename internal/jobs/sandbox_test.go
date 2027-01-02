package jobs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sandboxFixture is a job on a gateway played by a script that keeps its sandboxes in files, as OpenShell 0.1.7 was
// seen to behave: create returns once the sandbox is there, the exit code stays after the end, a name is used once.
type sandboxFixture struct {
	t    *testing.T
	home string
	r    *SandboxRunner
	job  SandboxJob
	out  *bytes.Buffer
}

func newSandboxFixture(t *testing.T) *sandboxFixture {
	t.Helper()
	f := &sandboxFixture{t: t, home: t.TempDir(), out: &bytes.Buffer{}}
	f.set("remote", "false")
	f.set("ends", "0")       // the exit code the command ends with
	f.set("after-gets", "1") // how often it is seen running first
	write(t, filepath.Join(f.home, "openshell"), `#!/bin/sh
PATH=/usr/bin:/bin
cd '`+f.home+`' || exit 1
echo "$@" >> calls; [ "$1" = gateway ] || echo "$OPENSHELL_WORKSPACE" >> workspaces
[ "$1" = gateway ] && { echo "[{\"name\":\"box\",\"is_remote\":$(cat remote)}]"; exit 0; }
[ "$1" = -g ] && [ "$2" = box ] || { echo "no gateway" >&2; exit 1; }
[ -e down ] && { echo "connection refused" >&2; exit 1; }
verb=$4
show() { code=null phase=Ready; if [ "$(cat "box-$1/gets")" -ge "$(cat after-gets)" ]; then code=$(cat ends); phase=Completed; [ "$code" = 0 ] || phase=Error; fi
  [ -e wants-files ] && ! grep -q '/in\.[A-Z0-9]* ' "box-$1/files" 2>/dev/null && { phase=Ready code=null; }
  [ -e phase ] && { phase=$(cat phase) code=null; }
  [ "$verb" = get ] && [ -e phase-once ] && { phase=$(cat phase-once) code=null; rm phase-once; }
  echo "{\"id\":\"$(cat "box-$1/id")\",\"name\":\"$1\",\"labels\":{\"aimux.run\":\"$(cat "box-$1/run" 2>/dev/null)\"},\"phase\":\"$phase\",\"exit_code\":$code,\"conditions\":[{\"message\":\"$(cat message 2>/dev/null)\"}]}"; }
case "$verb" in
create) while [ "$1" != --name ]; do shift; done; n=$2; run=; for a; do case "$a" in aimux.run=*) run=${a#*=};; esac; done
  [ ${#n} -gt 19 ] && { echo "name exceeds maximum length (${#n} > 19)" >&2; exit 1; }
  [ -e refuse ] && { echo "failed to pull image" >&2; exit 1; }
  [ -e "box-$n" ] && { echo "already exists" >&2; exit 1; }
  mkdir "box-$n"; echo 0 > "box-$n/gets"; echo "id-$n" > "box-$n/id"; echo "$run" > "box-$n/run"; echo ran >> runs
  [ -e lose-client ] && exit 1
  show "$n";;
get) n=$5; [ -d "box-$n" ] || { echo "Error: code: 'Some requested entity was not found', message: \"sandbox not found\"" >&2; exit 1; }
  show "$n"; echo $(( $(cat "box-$n/gets") + 1 )) > "box-$n/gets";;
upload) [ -e upload-stuck ] && { touch asked; exec sleep 60; }; [ -e upload-once ] && { rm upload-once; echo "not ready" >&2; exit 1; }
  case "$6" in */in.*) [ -e mark-once ] && { rm mark-once; echo "$6 $7" >> "box-$5/files"; echo "cut off" >&2; exit 1; };; esac
  case "$6$8" in */in.*--no-git-ignore) ;; */in.*|*--no-git-ignore) echo "wrong flags for $6" >&2; exit 1;; esac
  [ -e "$6" ] || { echo "no $6" >&2; exit 1; }; echo "$6 $7" >> "box-$5/files"; [ -e swap-in ] && echo another > "box-$5/id"; true;;
download) [ -e no-download ] && { echo "tar: broken" >&2; exit 1; }; [ -e swap ] && echo another > "box-$5/id"; mkdir -p "$7"; echo report > "$7/report.md"; [ -e link ] && ln -s "$(cat link)" "$7/more"; [ -e pipe ] && mkfifo "$7/more"; [ -e link-log ] && { ln -s '`+f.home+`/secret' "$7/log"; exit 0; }; printf 'line 1\nthe end\n' > "$7/log";;
delete) rm -r "box-$5";;
esac
`, 0o700)
	f.r = &SandboxRunner{Dir: filepath.Join(f.home, "jobs"), OpenShell: filepath.Join(f.home, "openshell"), Poll: time.Millisecond, Out: f.out}
	f.job = SandboxJob{Name: "research-of-the-week", Gateway: "box", Image: "img:1", Command: []string{"/jobs/run", "a b"}}
	return f
}

func (f *sandboxFixture) set(name, text string) {
	f.t.Helper()
	write(f.t, filepath.Join(f.home, name), text, 0o600)
}

func (f *sandboxFixture) unset(name string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.home, name)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *sandboxFixture) read(pattern string) string {
	f.t.Helper()
	paths, err := filepath.Glob(filepath.Join(f.home, pattern))
	if err != nil {
		f.t.Fatal(err)
	}
	all := ""
	for _, p := range paths {
		raw, err := os.ReadFile(p) // #nosec G304 -- the test's own files
		if err != nil {
			f.t.Fatal(err)
		}
		all += string(raw)
	}
	return all
}

func (f *sandboxFixture) run() error { return f.r.Run(context.Background(), f.job) }

func (f *sandboxFixture) ran(want int) {
	f.t.Helper()
	if got := strings.Count(f.read("runs"), "ran"); got != want {
		f.t.Errorf("the job ran %d times, want %d; said:\n%s", got, want, f.out)
	}
}

func TestSandboxRun_BringsTheResultsHome(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.Policy, f.job.Providers = "/p.yaml", []string{"claude", "search"}
	f.job.After = []string{"/bin/sh", "-c", "cat report.md > '" + f.home + "/published'"}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
	if f.read("jobs/research-of-the-week/*/out/report.md") != "report\n" || f.read("published") != "report\n" {
		t.Errorf("results %q, published %q", f.read("jobs/research-of-the-week/*/out/report.md"), f.read("published"))
	}
	if !strings.Contains(f.out.String(), "line 1\nthe end\n") {
		t.Errorf("the job's own output is not in the log:\n%s", f.out)
	}
	calls := f.read("calls")
	for _, want := range []string{"--detach", "--label aimux.job=research-of-the-week", "--from img:1", "--policy /p.yaml", "--provider claude --provider search", "/jobs/run a b"} {
		if !strings.Contains(calls, want) {
			t.Errorf("create without %q:\n%s", want, calls)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(f.home, "box-*")); len(left) != 0 {
		t.Errorf("the finished sandbox is still on this computer: %v", left)
	}
}

func TestSandboxRun_AFailedCommandKeepsItsLogAndPublishesNothing(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("ends", "3")
	f.job.After = []string{"/usr/bin/touch", filepath.Join(f.home, "published")}
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "exit code 3") {
		t.Errorf("err = %v", err)
	}
	if !strings.Contains(f.out.String(), "the end") || f.has("published") {
		t.Errorf("published %v, log:\n%s", f.has("published"), f.out)
	}
}

func (f *sandboxFixture) has(name string) bool {
	_, err := os.Stat(filepath.Join(f.home, name))
	return err == nil
}

func TestSandboxRun_ASharedGatewayKeepsItsSandboxes(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("remote", "true")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.read("calls"), "delete") || !strings.Contains(f.out.String(), "openshell -g box --workspace default sandbox delete research-") {
		t.Errorf("calls:\n%s\nsaid:\n%s", f.read("calls"), f.out)
	}
}

func TestSandboxRun_ALostClientLeadsToOneRun(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("lose-client", "") // the sandbox is made, and create fails all the same
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
}

// interrupted stops aimux once the job's sandbox is there.
func (f *sandboxFixture) interrupted() {
	f.t.Helper()
	f.set("after-gets", "1000000")
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.r.Run(ctx, f.job) }()
	for deadline := time.Now().Add(20 * time.Second); f.gets() < 1; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatal("it never asked how the run goes")
		}
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		f.t.Fatalf("err = %v", err)
	}
}

func (f *sandboxFixture) gets() int { return strings.Count(f.readIfAny("calls"), "sandbox get") }

func (f *sandboxFixture) readIfAny(name string) string {
	raw, _ := os.ReadFile(filepath.Join(f.home, name)) // #nosec G304 -- the test's own files
	return string(raw)
}

func TestSandboxRun_AfterAnInterruptionItJoinsTheRunThatGoesOn(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	paths, _ := filepath.Glob(filepath.Join(f.home, "box-*", "gets"))
	write(t, paths[0], "0", 0o600)
	f.set("after-gets", "3")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
	if f.read("jobs/research-of-the-week/*/out/report.md") != "report\n" {
		t.Error("the results did not come home")
	}
}

func TestSandboxRun_AfterAnInterruptionItCollectsTheOldRunAndStartsTheNext(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	f.set("after-gets", "0")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(2)
	if f.read("jobs/research-of-the-week/*/out/report.md") != "report\nreport\n" {
		t.Error("the results of both runs did not come home")
	}
}

func TestSandboxRun_StartsNothingWhileItCannotAskAboutTheLastRun(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	f.set("down", "")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err = %v", err)
	}
	f.unset("down")
	f.ran(1)
}

func TestSandboxRun_ALineDownWhileItWaitsLosesNothing(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("after-gets", "3")
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		for f.gets() < 1 {
			time.Sleep(time.Millisecond)
		}
		_ = os.WriteFile(filepath.Join(f.home, "down"), nil, 0o600)
		for at := f.gets(); f.gets() < at+3; {
			time.Sleep(time.Millisecond)
		}
		_ = os.Remove(filepath.Join(f.home, "down"))
	}()
	err := f.run()
	<-stop
	if err != nil || f.read("jobs/research-of-the-week/*/out/report.md") != "report\n" {
		t.Errorf("err = %v; said:\n%s", err, f.out)
	}
	f.ran(1)
}

func TestSandboxRun_AFailedPublishIsTriedAgainWithoutTheRun(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.After = []string{"/bin/sh", "-c", "test -e '" + f.home + "/open' && echo again >> '" + f.home + "/published'"}
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "after") {
		t.Errorf("err = %v", err)
	}
	f.ran(1)
	f.set("open", "")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(2)
	if f.read("published") != "again\nagain\n" {
		t.Errorf("published %q, want the old run and the new one", f.read("published"))
	}
}

func TestSandboxRun_ResultsThatDoNotArriveKeepTheSandbox(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("no-download", "")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "tar: broken") {
		t.Errorf("err = %v", err)
	}
	if strings.Contains(f.read("calls"), "delete") {
		t.Error("a sandbox was deleted before its results were here")
	}
	f.unset("no-download")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.read("jobs/research-of-the-week/*/out/report.md") != "report\nreport\n" {
		t.Error("the first run's results were not fetched later")
	}
}

func TestSandboxRun_NoSandboxNoRun(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("refuse", "")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "failed to pull image") {
		t.Errorf("err = %v", err)
	}
	f.unset("refuse")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
}

func TestSandboxRun_NeverTouchesASandboxThatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	paths, _ := filepath.Glob(filepath.Join(f.home, "box-*", "id"))
	write(t, paths[0], "someone-elses", 0o600)
	f.set("after-gets", "0")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(f.read("calls"), "sandbox download"); n != 1 || !f.has(filepath.Base(filepath.Dir(paths[0]))) {
		t.Errorf("%d downloads, want only the new run's; the other sandbox still there: %v", n, f.has(filepath.Base(filepath.Dir(paths[0]))))
	}
}

func TestSandboxRun_DoesNotFollowALinkTheJobLeft(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("secret", "my key")
	f.set("link-log", "")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "my key") {
		t.Error("a link in the results led to a file of the Mac")
	}
}

func TestSandboxRun_GivesUpAfterItsTimeAndSaysWhereTheRunIs(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("after-gets", "1000000")
	f.job.Timeout = 300 * time.Millisecond
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "still runs") || !strings.Contains(err.Error(), "research-") {
		t.Errorf("err = %v", err)
	}
}

func TestSandboxRun_OneAtATime(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.After = []string{"/bin/sh", "-c", "touch '" + f.home + "/in'; while [ ! -e '" + f.home + "/go' ]; do sleep 0.01; done"}
	done := make(chan error, 1)
	go func() { done <- f.run() }()
	for deadline := time.Now().Add(20 * time.Second); !f.has("in"); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the first run never got to its end")
		}
	}
	second := &SandboxRunner{Dir: f.r.Dir, OpenShell: f.r.OpenShell, Poll: time.Millisecond, Out: &bytes.Buffer{}}
	if err := second.Run(context.Background(), f.job); !errors.Is(err, ErrRunning) {
		t.Errorf("a second one: %v", err)
	}
	f.set("go", "")
	if err := <-done; err != nil {
		t.Error(err)
	}
	f.ran(1)
}

func TestSandboxRun_KeepsTheLastRuns(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.r.Keep = 2
	for range 4 {
		if err := f.run(); err != nil {
			t.Fatal(err)
		}
	}
	if runs, _ := filepath.Glob(filepath.Join(f.home, "jobs/research-of-the-week/*/run.json")); len(runs) != 2 {
		t.Errorf("%d runs kept, want 2", len(runs))
	}
}

func TestSandboxRun_AGatewayThatIsNotThere(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.Gateway = "typo"
	if err := f.run(); err == nil || !strings.Contains(err.Error(), `no gateway "typo"`) {
		t.Errorf("err = %v", err)
	}
	if runs := f.read("jobs/research-of-the-week/*/run.json"); runs != "" {
		t.Errorf("a run that never was is written down, and would be in the way: %s", runs)
	}
	// One left by a gateway taken off this computer later must not stop the job for good either.
	dir := filepath.Join(f.home, "jobs", f.job.Name, "20260101-000000.000")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "run.json"), `{"sandbox":"old-1","gateway":"typo"}`, 0o600)
	f.job.Gateway = "box"
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
	if !strings.Contains(f.out.String(), "old-1") || !strings.Contains(f.out.String(), `no gateway "typo"`) {
		t.Errorf("the log does not say what was given up:\n%s", f.out)
	}
}

func TestSandboxRun_OnlyTheJobsOwnGatewayCounts(t *testing.T) { // not parallel: it sets the environment
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, "#!/bin/sh\n", "#!/bin/sh\nenv | /usr/bin/grep ^OPENSHELL_ >> '"+f.home+"/env'\n", 1), 0o700)
	for _, name := range []string{"OPENSHELL_GATEWAY", "OPENSHELL_GATEWAY_ENDPOINT", "OPENSHELL_GATEWAY_INSECURE", "OPENSHELL_WORKSPACE", "OPENSHELL_THEME"} {
		t.Setenv(name, "x")
	}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got := f.read("env"); strings.Contains(got, "GATEWAY") || strings.Contains(got, "WORKSPACE=x") || !strings.Contains(got, "THEME") {
		t.Errorf("openshell was told: %s", got)
	}
}

func TestSandboxRun_StoppedBetweenTheDownloadAndItsNote(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	dirs, _ := filepath.Glob(filepath.Join(f.home, "jobs", f.job.Name, "*", "run.json"))
	out := filepath.Join(filepath.Dir(dirs[0]), "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(out, "report.md"), "came before\n", 0o600)
	f.set("after-gets", "0")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got := f.read("jobs/research-of-the-week/*/out/report.md"); got != "came before\nreport\n" {
		t.Errorf("results %q; said:\n%s", got, f.out)
	}
}

func TestSandboxRun_ASandboxSwappedDuringTheDownload(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("swap", "")
	f.job.After = []string{"/usr/bin/touch", filepath.Join(f.home, "published")}
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("err = %v", err)
	}
	if f.has("published") || f.read("jobs/research-of-the-week/*/out/report.md") != "" {
		t.Error("files of another sandbox were taken for the job's results")
	}
}

func TestSandboxRun_AStoppedSandboxHasEnded(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("phase", "Stopped")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("err = %v", err)
	}
	f.unset("phase")
	if err := f.run(); err != nil { // the next one is not held up
		t.Fatal(err)
	}
	f.ran(2)
}

func TestSandboxRun_AnErrorThatSettles(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.r.Poll = 20 * time.Millisecond
	f.set("phase-once", "Error") // the container ended and its exit code is not there yet
	if err := f.run(); err != nil || f.has("phase-once") {
		t.Errorf("err = %v; was the error seen: %v", err, !f.has("phase-once"))
	}
	f.set("phase", "Error")
	f.set("message", "no more memory")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "no more memory") {
		t.Errorf("one that stays: %v", err)
	}
}

func TestSandboxRun_FailedRunsArePrunedToo(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.r.Keep = 2
	f.set("ends", "3")
	for range 4 {
		if err := f.run(); err == nil {
			t.Fatal("it did not fail")
		}
	}
	if runs, _ := filepath.Glob(filepath.Join(f.home, "jobs/research-of-the-week/*/run.json")); len(runs) != 2 {
		t.Errorf("%d runs kept, want 2", len(runs))
	}
}

func TestSandboxRun_AfterHasATimeLimitAndKnowsItsRun(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.Timeout = 2 * time.Second
	f.job.After = []string{"/bin/sh", "-c", "echo $AIMUX_RUN >> '" + f.home + "/told'; [ -e '" + f.home + "/open' ] || exec sleep 60"}
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "after 2s") {
		t.Errorf("err = %v", err)
	}
	f.set("open", "")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	told := strings.Fields(f.read("told"))
	if len(told) != 3 || told[0] != told[1] || told[1] == told[2] || !strings.HasPrefix(told[0], "research-") {
		t.Errorf("`after` was told %q, want one name for a run and its second try, and another for the next", told)
	}
}

func TestSandboxRun_PublishesNoResultsThatLeadOut(t *testing.T) {
	t.Parallel()
	for what, fine := range map[string]bool{"link ../../../../secret": false, "link /etc/passwd": false, "link nothing-there": false, "pipe x": false, "link report.md": true} {
		f := newSandboxFixture(t)
		name, text, _ := strings.Cut(what, " ")
		f.set("secret", "my key")
		f.set(name, text)
		f.job.After = []string{"/usr/bin/touch", filepath.Join(f.home, "published")}
		err := f.run()
		if (err == nil) != fine || f.has("published") != fine || (!fine && !strings.Contains(err.Error(), `"more"`)) {
			t.Errorf("%s: err %v, published %v", what, err, f.has("published"))
		}
	}
}

func TestSandboxRun_OldResultsDoNotGoToANewPublisher(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.After = []string{"/usr/bin/false"}
	if err := f.run(); err == nil {
		t.Fatal("it did not fail")
	}
	f.job.After = []string{"/bin/sh", "-c", "echo $AIMUX_RUN >> '" + f.home + "/published'"}
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(f.read("published"), "research-"); n != 1 {
		t.Errorf("published %d runs, want only the new one:\n%s", n, f.read("published"))
	}
	if !strings.Contains(f.out.String(), "has changed since") {
		t.Errorf("the log does not say where the old results are:\n%s", f.out)
	}
}

func TestSandboxRun_ANameThatIsTakenIsNotAdopted(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, `[ -e "box-$n" ] &&`, `[ -e taken ] && { mkdir "box-$n"; echo 0 > "box-$n/gets"; echo theirs > "box-$n/id"; }; [ -e "box-$n" ] &&`, 1), 0o700)
	f.set("taken", "")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("err = %v", err)
	}
	if calls := f.read("calls"); strings.Contains(calls, "download") || strings.Contains(calls, "delete") {
		t.Errorf("someone else's sandbox was used:\n%s", calls)
	}
}

func TestSandboxRun_StopsWhatAfterStarted(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.Timeout = time.Second
	f.job.After = []string{"/bin/sh", "-c", "(sleep 4; touch '" + f.home + "/late') & wait"}
	if err := f.run(); err == nil {
		t.Error("it did not run out of time")
	}
	time.Sleep(4 * time.Second)
	if f.has("late") {
		t.Error("a program that `after` started went on")
	}
}

func TestSandboxRun_ResultsThatAreHereNeedNoGateway(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	dir := filepath.Join(f.home, "jobs", f.job.Name, "20260101-000000.000")
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.job.After = []string{"/bin/sh", "-c", "cat log >> '" + f.home + "/published'"}
	write(t, filepath.Join(dir, "out", "log"), "came before\n", 0o600)
	write(t, filepath.Join(dir, "run.json"), `{"sandbox":"old-1","id":"x","gateway":"box","exit_code":0,"after":["/bin/sh","-c",`+strconv.Quote(f.job.After[2])+`]}`, 0o600)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if got := f.read("published"); !strings.HasPrefix(got, "came before\n") {
		t.Errorf("published %q; said:\n%s", got, f.out)
	}
}

func TestSandboxRun_StartsNoMoreWhenTooManyWait(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.r.Keep = 2
	f.job.After = []string{"/bin/sh", "-c", "[ -e '" + f.home + "/open' ]"}
	var err error
	for range 5 {
		if err = f.run(); err == nil {
			t.Fatal("it did not fail")
		}
	}
	f.ran(2)
	if !strings.Contains(err.Error(), "2 earlier runs") {
		t.Errorf("err = %v", err)
	}
	f.set("open", "") // once it is repaired, nothing was lost and it goes on
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(3)
}

func TestSandboxRun_NoDeleteLineForASandboxThatIsNotItsOwn(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("remote", "true")
	dir := filepath.Join(f.home, "jobs", f.job.Name, "20260101-000000.000")
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "run.json"), `{"sandbox":"old-1","id":"x","gateway":"box","exit_code":0}`, 0o600)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.out.String(), "delete old-1") {
		t.Errorf("it says to delete a sandbox that is gone, whoever has the name now:\n%s", f.out)
	}
}

func TestSandboxRun_TheLogCannotDriveATerminal(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, `the end\n`, `\033[2J\033]0;title\007the end\n`, 1), 0o700)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(f.out.String(), "\033\007") || !strings.Contains(f.out.String(), "the end\n") {
		t.Errorf("log: %q", f.out)
	}
}

func TestSandboxRun_AfterALostClientOnlyItsOwnSandboxIsAdopted(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, `[ -e lose-client ] && exit 1`, `[ -e lose-client ] && { echo theirs > "box-$n/run"; exit 1; }`, 1), 0o700)
	f.set("lose-client", "")
	if err := f.run(); err == nil {
		t.Error("a sandbox without the run's own mark was taken for it")
	}
	if calls := f.read("calls"); strings.Contains(calls, "download") || strings.Contains(calls, "delete") {
		t.Errorf("someone else's sandbox was used:\n%s", calls)
	}
}

func TestSandboxRun_ARecoveredDownloadStillCleansUp(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	boxes, _ := filepath.Glob(filepath.Join(f.home, "box-*"))
	files, _ := filepath.Glob(filepath.Join(f.home, "jobs", f.job.Name, "*", "run.json"))
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	write(t, files[0], strings.Replace(string(raw), `"collected": false`, `"exit_code": 0, "collected": false`, 1), 0o600)
	if err := os.Mkdir(filepath.Join(filepath.Dir(files[0]), "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.set("after-gets", "0")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.has(filepath.Base(boxes[0])) {
		t.Errorf("its sandbox is still there; said:\n%s", f.out)
	}
}

func TestSandboxRun_UnpublishedResultsAreNotCleanedAway(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.r.Keep = 1
	f.job.After = []string{"/usr/bin/false"}
	if err := f.run(); err == nil {
		t.Fatal("it did not fail")
	}
	files, _ := filepath.Glob(filepath.Join(f.home, "jobs", f.job.Name, "*", "out"))
	f.job.After = nil
	for range 3 {
		if err := f.run(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Error("the log says the results are there, and they were deleted")
	}
}

func TestSandboxRun_SaysWhenItCouldNotCleanUp(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, `> "$7/log";;`, `> "$7/log"; touch got;;`, 1), 0o700)
	raw = f.read("openshell") // the gateway answers once more, for the check after the download, and is then away
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, "verb=$4\n", "verb=$4\n[ -e got2 ] && { echo away >&2; exit 1; }; [ -e got ] && touch got2\n", 1), 0o700)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if s := f.out.String(); !strings.Contains(s, "may still be on the gateway") || strings.Contains(f.read("calls"), "delete") {
		t.Errorf("said:\n%s", s)
	}
}

func TestSandboxRun_RefusedResultsAreCleanedUpInTime(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.r.Keep = 2
	f.set("link", "/etc/passwd")
	f.job.After = []string{"/usr/bin/true"}
	for range 4 {
		if err := f.run(); err == nil {
			t.Fatal("it did not fail")
		}
	}
	if runs, _ := filepath.Glob(filepath.Join(f.home, "jobs/research-of-the-week/*/run.json")); len(runs) != 2 {
		t.Errorf("%d runs kept, want 2", len(runs))
	}
}

func TestSandboxRun_ANoteWithoutAnExitCodeStopsNothing(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	dir := filepath.Join(f.home, "jobs", f.job.Name, "20260101-000000.000")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "run.json"), `{"sandbox":"old-1","gateway":"box","collected":true,"done":true,"problem":"x"}`, 0o600)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
}

func TestSandboxRun_InAWorkspace(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.set("remote", "true")
	f.job.Workspace = "nightly"
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	seen := strings.Fields(f.read("workspaces"))
	if len(seen) < 4 || slices.Contains(seen, "default") {
		t.Errorf("workspaces asked for: %q", seen)
	}
	if !strings.Contains(f.out.String(), "openshell -g box --workspace nightly sandbox delete research-") {
		t.Errorf("said:\n%s", f.out)
	}
	// A run keeps the workspace it was started in, whatever the settings say later.
	f = newSandboxFixture(t)
	f.job.Workspace = "nightly"
	f.interrupted()
	f.job.Workspace = ""
	f.set("after-gets", "0")
	before := strings.Count(f.read("workspaces"), "nightly")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if strings.Count(f.read("workspaces"), "nightly") == before || !strings.HasSuffix(f.read("workspaces"), "default\n") {
		t.Errorf("workspaces:\n%s", f.read("workspaces"))
	}
}

func TestSandboxRun_StoppedAfterTheResultsCame(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	boxes, _ := filepath.Glob(filepath.Join(f.home, "box-*"))
	files, _ := filepath.Glob(filepath.Join(f.home, "jobs", f.job.Name, "*", "run.json"))
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	write(t, files[0], strings.Replace(string(raw), `"collected": false`, `"exit_code": 0, "collected": true`, 1), 0o600)
	out := filepath.Join(filepath.Dir(files[0]), "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(out, "log"), "said before the stop\n", 0o600)
	f.set("after-gets", "0")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.has(filepath.Base(boxes[0])) || !strings.Contains(f.out.String(), "said before the stop") {
		t.Errorf("sandbox still there: %v; said:\n%s", f.has(filepath.Base(boxes[0])), f.out)
	}
}

// fullAfter is a log that takes no more once it has n lines.
type fullAfter struct{ n int }

func (w *fullAfter) Write(p []byte) (int, error) {
	if w.n--; w.n < 0 {
		return 0, errors.New("no space left")
	}
	return len(p), nil
}

func TestSandboxRun_ALogThatCannotBeWrittenStopsNothing(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.job.After = []string{"/usr/bin/touch", filepath.Join(f.home, "published")}
	f.r.Out = &fullAfter{n: 1}
	if err := f.r.Run(context.Background(), f.job); err != nil || !f.has("published") {
		t.Errorf("err %v, published %v", err, f.has("published"))
	}
}

func TestSandboxRun_NoMemberOfTheWorkspaceIsNotInTheWayLater(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, "verb=$4\n", "verb=$4\n[ \"$OPENSHELL_WORKSPACE\" = theirs ] && { echo \"not a member of workspace 'theirs'\" >&2; exit 1; }\n", 1), 0o700)
	f.job.Workspace = "theirs"
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "not a member") {
		t.Errorf("err = %v", err)
	}
	f.job.Workspace = ""
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.ran(1)
}

func TestSandboxRun_StoppedWhileItCleansUpItDoesSoLater(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, `delete) rm`, `delete) [ -e stuck ] && { rm stuck; touch asked; exec sleep 60; }; rm`, 1), 0o700)
	f.set("stuck", "")
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for !f.has("asked") {
			time.Sleep(time.Millisecond)
		}
		stop()
	}()
	if err := f.r.Run(ctx, f.job); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	boxes, _ := filepath.Glob(filepath.Join(f.home, "box-*"))
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if f.has(filepath.Base(boxes[0])) {
		t.Errorf("its sandbox is still there; said:\n%s", f.out)
	}
}

// OpenShell says "sandbox not found" also to who may not look into the workspace.
func TestSandboxRun_ALostWorkspaceIsNotALostSandbox(t *testing.T) {
	t.Parallel()
	for said, starts := range map[string]int{"not a member of workspace 'theirs'": 1, "connection refused": 1, "workspace 'theirs' not found": 2} {
		f := newSandboxFixture(t)
		f.job.Workspace = "theirs"
		f.interrupted()
		raw := f.read("openshell")
		write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, "verb=$4\n", "verb=$4\n[ \"$OPENSHELL_WORKSPACE\" = theirs ] && { [ $verb = get ] && echo 'sandbox not found' >&2 || echo \""+said+"\" >&2; exit 1; }\n", 1), 0o700)
		f.set("after-gets", "1")
		f.job.Workspace = ""
		if err := f.run(); (err == nil) != (starts == 2) {
			t.Errorf("%s: err = %v", said, err)
		}
		f.ran(starts)
	}
}

// withInputs is a job that gets a folder and a file, and only goes on once it has them.
func withInputs(t *testing.T) (f *sandboxFixture, want string) {
	t.Helper()
	f = newSandboxFixture(t)
	notes, script := filepath.Join(f.home, "my notes"), filepath.Join(f.home, "run.sh")
	if err := os.Mkdir(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	f.set("run.sh", "")
	f.set("wants-files", "")
	f.job.Inputs = []string{notes, script}
	return f, notes + " /sandbox/in/\n" + script + " /sandbox/in/\n"
}

// got checks the files the one sandbox of the job got: the inputs, and last the mark that they are all there.
func (f *sandboxFixture) got(want string) {
	f.t.Helper()
	lines := strings.SplitAfter(f.read("box-*/files"), "\n")
	all := strings.Join(lines[:len(lines)-2], "")
	if mark := lines[len(lines)-2]; all != want || !regexp.MustCompile(`/in\.[A-Z0-9]{26} /sandbox/\n$`).MatchString(mark) {
		f.t.Errorf("it got:\n%s\nthen %s\nwant:\n%s", all, mark, want)
	}
}

func TestSandboxRun_GetsItsInputs(t *testing.T) {
	t.Parallel()
	f, want := withInputs(t)
	f.set("remote", "true") // so its sandbox stays
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.got(want)
	f.ran(1)
	if calls := f.read("calls"); !strings.Contains(calls, "--env AIMUX_IN=/sandbox/in ") || strings.Count(calls, "sandbox upload") != 3 {
		t.Errorf("calls:\n%s", calls)
	}

	f = newSandboxFixture(t)
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if calls := f.read("calls"); strings.Contains(calls, "AIMUX_IN=") || strings.Contains(calls, "upload") {
		t.Errorf("without inputs:\n%s", calls)
	}
}

func TestSandboxRun_InputsThatDoNotGetThereAreSentAgain(t *testing.T) {
	t.Parallel()
	f, want := withInputs(t)
	f.set("remote", "true")
	f.set("upload-once", "")
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	f.got(want)
	f.ran(1)
	if !strings.Contains(f.out.String(), "not ready") {
		t.Errorf("said:\n%s", f.out)
	}
}

// The command may be at work once the mark is there, so after that only the mark is sent again.
func TestSandboxRun_InputsAreNotSentOverARunningJob(t *testing.T) {
	t.Parallel()
	f, want := withInputs(t)
	f.set("remote", "true")
	f.set("mark-once", "")
	f.set("after-gets", "6") // still at work when the mark is sent again
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	if files := f.read("box-*/files"); strings.Count(files, want) != 1 || strings.Count(files, "/in.") != 2 {
		t.Errorf("it got:\n%s", files)
	}
	f.ran(1)
}

// A later start may not send them: the owner can have changed what is in those places, or in the settings.
func TestSandboxRun_StoppedWhileItSendsTheInputs(t *testing.T) {
	t.Parallel()
	f, _ := withInputs(t)
	f.set("upload-stuck", "")
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for !f.has("asked") {
			time.Sleep(time.Millisecond)
		}
		stop()
	}()
	if err := f.r.Run(ctx, f.job); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	f.unset("upload-stuck")
	f.unset("wants-files")
	f.job.Inputs = nil
	if err := f.run(); err != nil {
		t.Fatal(err)
	}
	calls := f.read("calls")
	if strings.Count(calls, "sandbox upload") != 1 || strings.Count(calls, "sandbox create") != 2 || strings.Count(calls, "sandbox delete") != 2 {
		t.Errorf("calls:\n%s", calls)
	}
	if !strings.Contains(f.out.String(), "before its inputs were there") {
		t.Errorf("said:\n%s", f.out)
	}
}

// A run that ended without its inputs, and whose log could not be fetched. Its sandbox can also be started again on the
// gateway, which makes it one that runs and has no inputs.
func TestSandboxRun_ALaterStartNeverSendsInputs(t *testing.T) {
	t.Parallel()
	for again, creates := range map[bool]int{false: 2, true: 1} {
		f, _ := withInputs(t)
		f.unset("wants-files")
		f.set("after-gets", "0")
		f.set("ends", "1")
		f.set("no-download", "")
		if err := f.run(); err == nil {
			t.Fatal("it worked")
		}
		f.unset("no-download")
		if again {
			f.set("after-gets", "10")
		}
		f.job.Inputs = nil
		if err := f.run(); err == nil {
			t.Error("its failure was not told")
		}
		calls := f.read("calls")
		if strings.Contains(calls, "sandbox upload") || strings.Count(calls, "sandbox create") != creates {
			t.Errorf("started again %v, calls:\n%s", again, calls)
		}
		if strings.Count(f.out.String(), "the end") != creates { // the log of each run
			t.Errorf("started again %v, a log was not fetched:\n%s", again, f.out)
		}
	}
}

func TestSandboxRun_InputsGoToItsOwnSandboxOnly(t *testing.T) {
	t.Parallel()
	f, _ := withInputs(t)
	f.set("swap-in", "")
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("err = %v", err)
	}
	if calls := f.read("calls"); strings.Count(calls, "sandbox upload") != 1 || strings.Contains(calls, "sandbox delete") {
		t.Errorf("calls:\n%s", calls)
	}
}

func TestSandboxRun_InputsThatNeverGetThereEndTheRun(t *testing.T) {
	t.Parallel()
	f, _ := withInputs(t)
	f.set("upload-stuck", "")
	f.job.Timeout = 300 * time.Millisecond
	began := time.Now()
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "inputs") {
		t.Errorf("err = %v", err)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
	if calls := f.read("calls"); !strings.Contains(calls, "sandbox delete") {
		t.Errorf("calls:\n%s", calls)
	}
}

func TestSandboxRun_InputsItCannotSend(t *testing.T) {
	t.Parallel()
	f, _ := withInputs(t)
	link, pipe := filepath.Join(f.home, "link"), filepath.Join(f.home, "a-pipe")
	if err := errors.Join(os.Symlink(f.job.Inputs[0], link), syscall.Mkfifo(pipe, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, pipe, filepath.Join(f.home, "none")} {
		f.job.Inputs = []string{path}
		if err := f.run(); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: err = %v", path, err)
		}
	}
	if calls := f.read("calls"); strings.Contains(calls, "sandbox create") {
		t.Errorf("calls:\n%s", calls)
	}
}

// The shell that starts the job in the sandbox, as it is.
func TestSandboxShell_WaitsForTheInputs(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	in, out := filepath.Join(home, "in"), filepath.Join(home, "out")
	start := func(wait string) *exec.Cmd {
		cmd := exec.Command("/bin/sh", "-c", sandboxShell, "sh", "/bin/sh", "-c", `cat "$AIMUX_IN/a"; echo "$1"`, "sh", "x y") // #nosec G204 -- the test's own words
		cmd.Env = []string{"PATH=/usr/bin:/bin", "AIMUX_OUT=" + out, "AIMUX_IN=" + in, "AIMUX_READY=" + in + ".X", "AIMUX_IN_WAIT=" + wait}
		return cmd
	}
	late := start("1")
	if err := late.Run(); err == nil {
		t.Error("it started without its files")
	}
	if log, _ := os.ReadFile(filepath.Join(out, "log")); !strings.Contains(string(log), "input files") { // #nosec G304 -- the test's own file
		t.Errorf("its log says %q", log)
	}
	cmd := start("60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(in, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(in, "a"), "from the Mac\n", 0o600)
	write(t, in+".X", "", 0o600)
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if log, _ := os.ReadFile(filepath.Join(out, "log")); string(log) != "from the Mac\nx y\n" { // #nosec G304 -- the test's own file
		t.Errorf("its log says %q", log)
	}
}

func TestSandboxRun_ASandboxTheListStillHasIsNotGone(t *testing.T) {
	t.Parallel()
	f := newSandboxFixture(t)
	f.interrupted()
	raw := f.read("openshell")
	write(t, filepath.Join(f.home, "openshell"), strings.Replace(raw, "case \"$verb\" in\n", "[ $verb = list ] && { ls | sed -n 's/^box-//p'; exit 0; }\n[ $verb = get ] && { echo 'sandbox not found' >&2; exit 1; }\ncase \"$verb\" in\n", 1), 0o700)
	if err := f.run(); err == nil {
		t.Error("it took the run for lost")
	}
	f.ran(1)
}
