package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// actFixture is three job files and a launchctl that keeps its state in files, as launchd was seen to behave: starting
// a job that runs does nothing and still exits 0, and a disabled job cannot be loaded.
func actFixture(t *testing.T) (*Launchd, func(name string) bool, func(name string)) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "agents")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, plist := range map[string]string{
		"tidy":  `{"Label":"com.me.tidy","StartCalendarInterval":{"Hour":2,"Minute":0}}`,
		"serve": `{"Label":"com.me.serve","KeepAlive":true}`,
		"login": `{"Label":"com.me.login","RunAtLoad":true,"StartInterval":300}`,
	} {
		write(t, filepath.Join(dir, "file-of-"+name+".plist"), plist, 0o600) // the file need not be called after the label
		write(t, filepath.Join(home, "loaded-com.me."+name), "", 0o600)
	}
	write(t, filepath.Join(home, "launchctl"), `#!/bin/sh
cd '`+home+`' || exit 1
echo "$@" >> calls
[ -e "broken-$1" ] && { echo "$1 is broken" >&2; exit 5; }
job="${2##*/}"
case "$1" in
print) [ -e "loaded-$job" ] || { echo "Could not find service \"$job\"" >&2; exit 113; }
  [ -e "letting-go-$job" ] && rm -f "letting-go-$job" "loaded-$job"
  if [ -e state ]; then cat state; elif [ -e "running-$job" ]; then printf '\tstate = running\n\tlast exit code = 0\n'; else printf '\tstate = not running\n\tlast exit code = 0\n'; fi;;
print-disabled) echo '	disabled services = {'; for f in disabled-*; do [ -e "$f" ] && printf '\t\t"%s" => %s\n' "${f#disabled-}" "$(cat word 2>/dev/null || echo disabled)"; done; printf '\t\t"com.me.serve" => enabled\n\t}\n';;
kickstart) [ -e "loaded-$job" ] || exit 113; touch "running-$job";;
disable) touch "disabled-$job"; [ -e starts-meanwhile ] && touch "running-$job"; exit 0;;
enable) rm -f "disabled-$job";;
bootout) [ -e "loaded-$job" ] || exit 3; rm -f "running-$job"; if [ -e slow-bootout ]; then touch "letting-go-$job"; else rm -f "loaded-$job"; fi;;
bootstrap) job=$(sed 's/.*"Label":"\([^"]*\)".*/\1/' "$3"); [ -e "disabled-$job" ] && { echo 'Bootstrap failed: 5: Input/output error' >&2; exit 5; }; touch "loaded-$job";;
esac
`, 0o700)
	write(t, filepath.Join(home, "plutil"), "#!/bin/sh\nfor f; do :; done\ncat \"$f\"\n", 0o700)
	l := &Launchd{Dir: dir, Prefixes: []string{"com.me."}, Launchctl: filepath.Join(home, "launchctl"),
		Plutil: filepath.Join(home, "plutil"), AskTimeout: time.Minute, LockPath: filepath.Join(home, "lock")}
	is := func(name string) bool { _, err := os.Stat(filepath.Join(home, name)); return err == nil }
	return l, is, func(name string) { write(t, filepath.Join(home, name), "", 0o600) }
}

func TestRun_StartsTheJob(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"tidy", "com.me.tidy"} {
		l, is, _ := actFixture(t)
		if err := l.Run(context.Background(), name); err != nil || !is("running-com.me.tidy") {
			t.Errorf("%s: err %v, running %v", name, err, is("running-com.me.tidy"))
		}
	}
}

func TestRun_Refusals(t *testing.T) {
	t.Parallel()
	l, is, set := actFixture(t)
	ctx := context.Background()
	if err := l.Run(ctx, "nope"); !errors.Is(err, ErrNoJob) {
		t.Errorf("no such job: %v", err)
	}
	set("running-com.me.tidy")
	if err := l.Run(ctx, "tidy"); !errors.Is(err, ErrRunning) { // launchctl would say it worked
		t.Errorf("a running job: %v", err)
	}
	if err := l.Pause(ctx, "login"); err != nil {
		t.Fatal(err)
	}
	if err := l.Run(ctx, "login"); !errors.Is(err, ErrOff) || is("running-com.me.login") {
		t.Errorf("a paused job: %v", err)
	}
	set("broken-kickstart")
	if err := l.Run(ctx, "serve"); err == nil || !strings.Contains(err.Error(), "kickstart is broken") {
		t.Errorf("launchctl's own words are missing: %v", err)
	}
	set("broken-print")
	for what, do := range map[string]func() error{
		"run":    func() error { return l.Run(ctx, "serve") },
		"pause":  func() error { return l.Pause(ctx, "serve") },
		"resume": func() error { _, err := l.Resume(ctx, "serve"); return err },
	} {
		if err := do(); err == nil || !strings.Contains(err.Error(), "launchctl did not answer") {
			t.Errorf("%s without knowing how the job stands: %v", what, err)
		}
	}
}

func TestPause_KeepsTheJobOffAndResumeBringsItBackWithoutStartingIt(t *testing.T) {
	t.Parallel()
	l, is, _ := actFixture(t)
	ctx := context.Background()
	for range 2 { // pausing a paused job is fine
		if err := l.Pause(ctx, "tidy"); err != nil {
			t.Fatal(err)
		}
	}
	if is("loaded-com.me.tidy") || !is("disabled-com.me.tidy") { // disabled: it stays off after the next login
		t.Error("the job can still start")
	}
	got, err := l.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m := byName(t, got)
	if j := m["tidy"]; !j.Paused || j.State != Off {
		t.Errorf("tidy = %+v, want paused", j)
	}
	if j := m["serve"]; j.Paused || j.State != OK {
		t.Errorf("serve = %+v, want ok", j)
	}
	for range 2 {
		if starts, err := l.Resume(ctx, "tidy"); err != nil || starts {
			t.Fatalf("resume: starts %v, %v", starts, err)
		}
	}
	if !is("loaded-com.me.tidy") || is("disabled-com.me.tidy") || is("running-com.me.tidy") {
		t.Error("the job is not back at rest")
	}
}

func TestPause_NeverStopsARunInProgress(t *testing.T) {
	t.Parallel()
	l, is, set := actFixture(t)
	set("running-com.me.tidy")
	if err := l.Pause(context.Background(), "tidy"); !errors.Is(err, ErrRunning) {
		t.Errorf("err = %v", err)
	}
	if !is("running-com.me.tidy") || is("disabled-com.me.tidy") {
		t.Error("the running job was touched")
	}
}

func TestPauseAndResume_AFailureLeavesTheJobAsItWas(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	l, is, set := actFixture(t)
	set("broken-bootout")
	if err := l.Pause(ctx, "tidy"); err == nil || !is("loaded-com.me.tidy") || is("disabled-com.me.tidy") {
		t.Errorf("pause: %v, disabled %v", err, is("disabled-com.me.tidy"))
	}
	l, is, set = actFixture(t)
	if err := l.Pause(ctx, "tidy"); err != nil {
		t.Fatal(err)
	}
	set("broken-bootstrap")
	if _, err := l.Resume(ctx, "tidy"); err == nil || !strings.Contains(err.Error(), "bootstrap is broken") || !is("disabled-com.me.tidy") {
		t.Errorf("resume: %v, disabled %v", err, is("disabled-com.me.tidy"))
	}
}

func TestResume_SaysWhenLoadingStartsTheJob(t *testing.T) {
	t.Parallel()
	l, _, _ := actFixture(t)
	ctx := context.Background()
	for _, name := range []string{"login", "serve"} { // RunAtLoad, KeepAlive
		if err := l.Pause(ctx, name); err != nil {
			t.Fatal(err)
		}
		if starts, err := l.Resume(ctx, name); err != nil || !starts {
			t.Errorf("%s: starts %v, %v", name, starts, err)
		}
	}
}

func TestList_APausedJobIsNotOverdue(t *testing.T) {
	t.Parallel()
	l, _, _ := actFixture(t)
	health := filepath.Join(l.Dir, "..", "health")
	write(t, health, "#!/bin/sh\necho '{\"jobs\":[{\"label\":\"com.me.tidy\",\"status\":\"error\",\"overdue\":true,\"error_line\":\"ERROR: old\"}]}'\n", 0o700)
	l.HealthCommand, l.HealthTimeout = []string{health}, time.Minute
	if err := l.Pause(context.Background(), "tidy"); err != nil {
		t.Fatal(err)
	}
	got, err := l.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if j := byName(t, got)["tidy"]; j.State != Off || !j.Paused || j.Problem != "" {
		t.Errorf("tidy = %+v, want paused with nothing to look at", j)
	}
}

func TestPause_ARunThatStartsMeanwhileGoesOn(t *testing.T) {
	t.Parallel()
	l, is, set := actFixture(t)
	set("starts-meanwhile")
	if err := l.Pause(context.Background(), "tidy"); !errors.Is(err, ErrRunning) {
		t.Errorf("err = %v", err)
	}
	if !is("running-com.me.tidy") || is("disabled-com.me.tidy") {
		t.Errorf("running %v, disabled %v", is("running-com.me.tidy"), is("disabled-com.me.tidy"))
	}
}

func TestPause_NeedsLaunchdToSayTheJobRests(t *testing.T) {
	t.Parallel()
	for _, said := range []string{"\tstate = spawn scheduled\n", "\tstate = \n", "\tpid = 41\n"} {
		l, is, set := actFixture(t)
		set("running-com.me.tidy")
		write(t, filepath.Join(filepath.Dir(l.Dir), "state"), said, 0o600)
		if err := l.Pause(context.Background(), "tidy"); err == nil || !is("running-com.me.tidy") || is("disabled-com.me.tidy") {
			t.Errorf("%q was read as at rest: %v", said, err)
		}
	}
}

func TestPauseAndResume_ManyAtOnce(t *testing.T) {
	t.Parallel()
	l, is, _ := actFixture(t)
	ctx := context.Background()
	atOnce := func(do func() error) {
		errs := make(chan error)
		for range 6 {
			go func() { errs <- do() }()
		}
		for range 6 {
			if err := <-errs; err != nil {
				t.Error(err)
			}
		}
	}
	atOnce(func() error { return l.Pause(ctx, "tidy") })
	if is("loaded-com.me.tidy") || !is("disabled-com.me.tidy") {
		t.Error("after six pauses the job is not paused")
	}
	atOnce(func() error { _, err := l.Resume(ctx, "tidy"); return err })
	if !is("loaded-com.me.tidy") || is("disabled-com.me.tidy") {
		t.Error("after six resumes the job is not on")
	}
}

func TestResume_AFailureDoesNotTurnOffAJobThatWasOnlyUnloaded(t *testing.T) {
	t.Parallel()
	l, is, set := actFixture(t)
	if err := os.Remove(filepath.Join(filepath.Dir(l.Dir), "loaded-com.me.tidy")); err != nil {
		t.Fatal(err)
	}
	set("broken-bootstrap")
	if _, err := l.Resume(context.Background(), "tidy"); err == nil || is("disabled-com.me.tidy") {
		t.Errorf("err %v, disabled %v", err, is("disabled-com.me.tidy"))
	}
}

func TestPause_IsOverOnlyWhenLaunchdHasLetGo(t *testing.T) {
	t.Parallel()
	l, is, set := actFixture(t)
	set("slow-bootout")
	if err := l.Pause(context.Background(), "tidy"); err != nil || is("loaded-com.me.tidy") {
		t.Errorf("err %v, still loaded %v", err, is("loaded-com.me.tidy"))
	}
}

func TestList_ReadsTheOldWordForDisabledToo(t *testing.T) {
	t.Parallel()
	l, _, _ := actFixture(t)
	write(t, filepath.Join(filepath.Dir(l.Dir), "word"), "true", 0o600)
	if err := l.Pause(context.Background(), "tidy"); err != nil {
		t.Fatal(err)
	}
	got, err := l.List(context.Background())
	if err != nil || !byName(t, got)["tidy"].Paused {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestAct_OnlyOnAJobFileThatSaysWhoItIs(t *testing.T) {
	t.Parallel()
	l, _, _ := actFixture(t)
	if err := os.Mkdir(filepath.Join(l.Dir, "com.me.folder.plist"), 0o700); err != nil { // launchd would load all in it
		t.Fatal(err)
	}
	write(t, filepath.Join(l.Dir, "com.me.unread.plist"), `{"no":"label"}`, 0o600)
	for _, name := range []string{"folder", "unread"} {
		if _, err := l.Resume(context.Background(), name); err == nil || !strings.Contains(err.Error(), "job file") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(filepath.Dir(l.Dir), "calls")); strings.Contains(string(raw), "bootstrap") { // #nosec G304 -- the test's own file
		t.Error("launchd was asked to load one")
	}
}

func TestLog_OfAPausedJob(t *testing.T) {
	t.Parallel()
	l, _, _ := actFixture(t)
	ctx, out := context.Background(), filepath.Join(filepath.Dir(l.Dir), "tidy.log")
	write(t, filepath.Join(l.Dir, "file-of-tidy.plist"), `{"Label":"com.me.tidy","StandardOutPath":"`+out+`"}`, 0o600)
	write(t, out, "ERROR: disk is full\n", 0o600)
	if err := l.Pause(ctx, "tidy"); err != nil {
		t.Fatal(err)
	}
	log, err := l.Log(ctx, "tidy", 5)
	if err != nil || strings.Join(log.Lines, "") != "ERROR: disk is full" {
		t.Errorf("%+v, %v", log, err)
	}
	if got, err := l.List(ctx); err != nil || byName(t, got)["tidy"].LogPath != out {
		t.Errorf("the list does not name its log: %+v, %v", got, err)
	}
}

func TestAct_ByLabelOnly(t *testing.T) {
	t.Parallel()
	l, is, _ := actFixture(t)
	write(t, filepath.Join(l.Dir, "x.plist"), `{"Label":"com.me.com.me.gone"}`, 0o600) // its name is another job's label
	l.LabelOnly = true
	for _, name := range []string{"com.me.gone", "tidy"} {
		if err := l.Run(context.Background(), name); !errors.Is(err, ErrNoJob) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := l.Run(context.Background(), "com.me.tidy"); err != nil || !is("running-com.me.tidy") {
		t.Errorf("its label: %v", err)
	}
}

func TestResume_NotAFileThatBecameAnotherJobMeanwhile(t *testing.T) {
	t.Parallel()
	l, is, _ := actFixture(t)
	ctx := context.Background()
	if err := l.Pause(ctx, "tidy"); err != nil {
		t.Fatal(err)
	}
	home := filepath.Dir(l.Dir)
	raw, err := os.ReadFile(l.Launchctl)
	if err != nil {
		t.Fatal(err)
	}
	swap := `enable) echo '{"Label":"com.other.job"}' > '` + filepath.Join(l.Dir, "file-of-tidy.plist") + `'; `
	write(t, filepath.Join(home, "launchctl"), strings.Replace(string(raw), "enable) ", swap, 1), 0o700)
	if _, err := l.Resume(ctx, "tidy"); err == nil || !strings.Contains(err.Error(), "changed meanwhile") || is("loaded-com.other.job") {
		t.Errorf("err %v, the other job loaded %v", err, is("loaded-com.other.job"))
	}
	if !is("disabled-com.me.tidy") {
		t.Error("the job is not paused as it was")
	}
}

func TestResume_TriesAgainWhileLaunchdLetsGo(t *testing.T) {
	t.Parallel()
	l, is, _ := actFixture(t)
	ctx := context.Background()
	if err := l.Pause(ctx, "tidy"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(l.Launchctl)
	if err != nil {
		t.Fatal(err)
	}
	write(t, l.Launchctl, strings.Replace(string(raw), "bootstrap) ", "bootstrap) [ -e tried ] || { touch tried; exit 5; }; ", 1), 0o700)
	if _, err := l.Resume(ctx, "tidy"); err != nil || !is("loaded-com.me.tidy") {
		t.Errorf("err %v, loaded %v", err, is("loaded-com.me.tidy"))
	}
}

func TestLog_LaunchdsOwnPathsComeFirstAndARelativeOneIsNotFollowed(t *testing.T) {
	l, _, _ := actFixture(t)
	home := filepath.Dir(l.Dir)
	write(t, filepath.Join(home, "live.log"), "live\n", 0o600)
	write(t, filepath.Join(home, "state"), "\tstate = not running\n\tstdout path = "+filepath.Join(home, "live.log")+"\n", 0o600)
	time.Sleep(10 * time.Millisecond)
	write(t, filepath.Join(home, "edited.log"), "newer\n", 0o600)
	write(t, filepath.Join(l.Dir, "file-of-tidy.plist"), `{"Label":"com.me.tidy","StandardOutPath":"`+filepath.Join(home, "edited.log")+`"}`, 0o600)
	if log, err := l.Log(context.Background(), "tidy", 5); err != nil || strings.Join(log.Lines, "") != "live" {
		t.Errorf("%+v, %v", log, err)
	}
	write(t, filepath.Join(home, "state"), "\tstate = not running\n", 0o600)
	write(t, filepath.Join(l.Dir, "file-of-tidy.plist"), `{"Label":"com.me.tidy","StandardOutPath":"edited.log"}`, 0o600)
	t.Chdir(home)
	if log, err := l.Log(context.Background(), "tidy", 5); !errors.Is(err, ErrNoLog) {
		t.Errorf("a file of the folder aimux is in was read: %+v, %v", log, err)
	}
}

// The file can be replaced even while launchctl starts, so what launchctl reads must not be the job's own path.
func TestResume_LoadsWhatWasCheckedAndNotThePath(t *testing.T) {
	t.Parallel()
	l, is, _ := actFixture(t)
	ctx := context.Background()
	if err := l.Pause(ctx, "tidy"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(l.Launchctl)
	if err != nil {
		t.Fatal(err)
	}
	swap := `bootstrap) echo "$3" > given; echo '{"Label":"com.other.job"}' > '` + filepath.Join(l.Dir, "file-of-tidy.plist") + `'; `
	write(t, l.Launchctl, strings.Replace(string(raw), "bootstrap) ", swap, 1), 0o700)
	if _, err := l.Resume(ctx, "tidy"); err != nil || is("loaded-com.other.job") || !is("loaded-com.me.tidy") {
		t.Errorf("err %v, the other job loaded %v, tidy loaded %v", err, is("loaded-com.other.job"), is("loaded-com.me.tidy"))
	}
	given, err := os.ReadFile(filepath.Join(filepath.Dir(l.Dir), "given"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(strings.TrimSpace(string(given)))); !os.IsNotExist(err) { // #nosec G703 -- the test's own path
		t.Errorf("the copy %s is left behind: %v", given, err)
	}
}

func TestReadRegular_NotAFolderOrAPipe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, pipe, filepath.Join(dir, "none")} {
		if raw, err := readRegular(path); err == nil {
			t.Errorf("%s was read: %q", path, raw)
		}
	}
}

func TestReadRegular_AsStrictAsLaunchctl(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "job.plist")
	write(t, path, "{}", 0o600)
	for mode, fine := range map[os.FileMode]bool{0o600: true, 0o644: true, 0o664: false, 0o646: false} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if raw, err := readRegular(path); (err == nil) != fine || (fine && string(raw) != "{}") {
			t.Errorf("mode %o: %q, %v", mode, raw, err)
		}
	}
	for size, fine := range map[int64]bool{maxJobFile: true, maxJobFile + 1: false} {
		if err := errors.Join(os.Chmod(path, 0o600), os.Truncate(path, size)); err != nil {
			t.Fatal(err)
		}
		if _, err := readRegular(path); (err == nil) != fine {
			t.Errorf("%d bytes: %v", size, err)
		}
	}
	for uid, fine := range map[uint32]bool{0: true, 501: true, 502: false} {
		if trusted(uid, 501) != fine {
			t.Errorf("a file of user %d, read by user 501: trusted is %v", uid, !fine)
		}
	}
}

func TestList_AnOwnJobSaysWhyInItsLog(t *testing.T) {
	t.Parallel()
	l, _, set := actFixture(t)
	set("loaded-com.aimux.job.own")
	home := filepath.Dir(l.Dir)
	log := filepath.Join(home, "own.log")
	write(t, filepath.Join(home, "state"), "\tstate = not running\n\tlast exit code = 1\n\tstdout path = "+log+"\n", 0o600)
	write(t, filepath.Join(l.Dir, "own.plist"), `{"Label":"com.aimux.job.own"}`, 0o600)
	problem := func(name string) string {
		t.Helper()
		all, err := l.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range all.Jobs {
			if j.Name == name {
				return j.Problem
			}
		}
		t.Fatalf("no job %s in %+v", name, all.Jobs)
		return ""
	}
	for text, want := range map[string]string{
		"Error: an old one\nError: the job failed in its sandbox with exit code 3\n": "the job failed in its sandbox with exit code 3",
		"no reason here\n": "exit code 1",
	} {
		write(t, log, text, 0o600)
		if got := problem("own"); got != want {
			t.Errorf("after %q: %q, want %q", text, got, want)
		}
	}
	write(t, log, "Error: an old one\nstarting the next\n", 0o600)
	write(t, filepath.Join(home, "state"), "\tstate = not running\n\tlast terminating signal = Abort trap: 6\n\tstdout path = "+log+"\n", 0o600)
	if got := problem("own"); got != "stopped by Abort trap: 6" {
		t.Errorf("a crash: %q", got)
	}
	write(t, filepath.Join(home, "state"), "\tstate = not running\n\tlast exit code = 1\n\tstdout path = "+log+"\n", 0o600)
	write(t, log, "Error: words of another program\n", 0o600)
	if got := problem("tidy"); got != "exit code 1" {
		t.Errorf("a job that is not aimux's: %q", got)
	}
}
