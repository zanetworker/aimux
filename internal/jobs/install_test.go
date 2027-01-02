package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseSchedule(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"02:00": "daily 02:00", "daily 07:30,13:30": "daily 07:30, 13:30", "Mon 05:30": "weekly Mon 05:30",
	} {
		times, err := parseSchedule(text)
		if err != nil {
			t.Errorf("%q: %v", text, err)
			continue
		}
		plist, err := json.Marshal(map[string]any{"StartCalendarInterval": times})
		if err != nil {
			t.Fatal(err)
		}
		if got := schedule(plist); got != want {
			t.Errorf("%q reads back as %q, want %q (%s)", text, got, want, plist)
		}
	}
	if times, err := parseSchedule("sun,Wed 01:00,13:05"); err != nil || len(times) != 4 || *times[3].Weekday != 3 || *times[3].Hour != 13 || *times[3].Minute != 5 {
		t.Errorf("two days at two times: %v, %v", times, err)
	}
	for _, text := range []string{"", "Mon", "24:00", "1:60", "Someday 01:00", "Mon 01:00 x", "-1:00", "Mon,, 01:00"} {
		if _, err := parseSchedule(text); err == nil {
			t.Errorf("%q was taken", text)
		}
	}
}

// installFixture is a launchd that has no job of aimux's yet.
func installFixture(t *testing.T) (*Installer, func(string) bool, func(string), string) {
	t.Helper()
	l, is, set := actFixture(t)
	home := filepath.Dir(l.Dir)
	raw, err := os.ReadFile(filepath.Join(home, "launchctl")) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	// These job files are XML, as launchd wants them.
	script := strings.Replace(string(raw), `job=$(sed 's/.*"Label":"\([^"]*\)".*/\1/' "$3")`, `job=$(basename "$3" .plist)`, 1)
	// It says what a job runs, which it learned when it got the job.
	script = strings.Replace(script, `touch "loaded-$job";;`, `printf '\targuments = {\n\t\t/bin/aimux\n\t\tjobs\n\t\texec\n\t\t%s\n\t}\n' "${job#com.aimux.job.}" > "loaded-$job"; printf '\tprogram = /bin/aimux\n\tpath = %s\n' "$3" >> "loaded-$job";;`, 1)
	script = strings.Replace(script, `  if [ -e state ]`, `  cat "loaded-$job"; if [ -e state ]`, 1)
	write(t, filepath.Join(home, "launchctl"), script, 0o700)
	write(t, filepath.Join(home, "plutil"), `#!/bin/sh
for f; do :; done
case "$(head -c 1 "$f")" in "{") cat "$f";; *) printf '{"Label":"%s"}' "$(basename "$f" .plist)";; esac
`, 0o700)
	return &Installer{Launchd: l, LogDir: filepath.Join(home, "logs"), Dir: filepath.Join(home, "jobs"), Aimux: "/bin/aimux", Path: "/opt/a&b:/usr/bin"}, is, set, home
}

func TestInstall_WritesLoadsChangesAndRemoves(t *testing.T) {
	t.Parallel()
	in, is, set, home := installFixture(t)
	ctx := context.Background()
	want := []Scheduled{{Name: "research", When: "Sun 01:00"}, {Name: "digest", When: "06:00"}}
	did, err := in.Apply(ctx, want)
	if err != nil || !slices.Equal(did, []string{"research: added", "digest: added"}) {
		t.Fatalf("%q, %v", did, err)
	}
	file := filepath.Join(in.Launchd.Dir, "com.aimux.job.research.plist")
	raw, err := os.ReadFile(file) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"<string>/bin/aimux</string>", "<string>exec</string>", "<string>research</string>", "/opt/a&amp;b:/usr/bin", "<key>Weekday</key>"} {
		if !strings.Contains(string(raw), part) {
			t.Errorf("the job file has no %s:\n%s", part, raw)
		}
	}
	if !is("loaded-com.aimux.job.research") {
		t.Error("launchd did not get the job")
	}
	calls := func() string {
		raw, _ := os.ReadFile(filepath.Join(home, "calls")) // #nosec G304 -- the test's own file
		return string(raw)
	}
	before := strings.Count(calls(), "bootstrap")
	if did, err := in.Apply(ctx, want); err != nil || len(did) != 0 || strings.Count(calls(), "bootstrap") != before {
		t.Errorf("nothing changed, and it did %q, %v", did, err)
	}
	want[0].When = "Mon 01:00"
	if did, err := in.Apply(ctx, want); err != nil || !slices.Equal(did, []string{"research: changed"}) || !is("loaded-com.aimux.job.research") {
		t.Errorf("a new time: %q, %v", did, err)
	}
	if did, err := in.Apply(ctx, want[:1]); err != nil || !slices.Equal(did, []string{"digest: removed"}) || is("loaded-com.aimux.job.digest") {
		t.Errorf("one less: %q, %v", did, err)
	}
	if _, err := os.Stat(filepath.Join(in.Launchd.Dir, "com.aimux.job.digest.plist")); err == nil {
		t.Error("its job file is still there")
	}
	if !is("loaded-com.me.tidy") {
		t.Error("a job that is not aimux's was touched")
	}

	set("running-com.aimux.job.research")
	want[0].When = "Tue 01:00"
	for _, jobs := range [][]Scheduled{want[:1], nil} { // changing or removing it would end the run
		if _, err := in.Apply(ctx, jobs); !errors.Is(err, ErrRunning) {
			t.Errorf("a job that runs: %v", err)
		}
	}
	if !is("running-com.aimux.job.research") {
		t.Error("the run was stopped")
	}
}

func TestInstall_APausedJobStaysPaused(t *testing.T) {
	t.Parallel()
	in, is, _, _ := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	if err := in.Launchd.Pause(ctx, "com.aimux.job.digest"); err != nil {
		t.Fatal(err)
	}
	did, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "07:00"}})
	if err != nil || !slices.Equal(did, []string{"digest: changed, still paused"}) || is("loaded-com.aimux.job.digest") {
		t.Errorf("%q, %v, loaded %v", did, err, is("loaded-com.aimux.job.digest"))
	}
	if _, err := in.Apply(ctx, nil); err != nil || is("disabled-com.aimux.job.digest") {
		t.Errorf("a removed job leaves its pause behind for the next of that name: %v", err)
	}
}

func TestInstall_ABadJobChangesNothing(t *testing.T) {
	t.Parallel()
	in, is, _, _ := installFixture(t)
	if _, err := in.Apply(context.Background(), []Scheduled{{Name: "good", When: "06:00"}, {Name: "bad", When: "soon"}}); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Errorf("err = %v", err)
	}
	if is("loaded-com.aimux.job.good") {
		t.Error("half of it was applied")
	}
}

func TestList_AimuxsOwnJobsAreListedWithoutAPrefixOfTheirs(t *testing.T) {
	t.Parallel()
	in, _, _, _ := installFixture(t)
	ctx := context.Background()
	write(t, filepath.Join(in.Launchd.Dir, "x.plist"), `{"Label":"com.aimux.job.digest","StartInterval":60}`, 0o600)
	for _, prefixes := range [][]string{nil, {"com.me."}} {
		in.Launchd.Prefixes = prefixes
		if short, label, err := in.Launchd.Named(ctx, "digest"); err != nil || short != "digest" || label != "com.aimux.job.digest" {
			t.Errorf("with prefixes %q: %q %q %v", prefixes, short, label, err)
		}
	}
}

func TestInstall_LeavesAFileItDidNotWrite(t *testing.T) {
	t.Parallel()
	in, _, _, _ := installFixture(t)
	mine := filepath.Join(in.Launchd.Dir, "com.aimux.job.mine.plist")
	write(t, mine, `{"Label":"com.other.job"}`, 0o600)
	if did, err := in.Apply(context.Background(), nil); err != nil || len(did) != 0 {
		t.Errorf("%q, %v", did, err)
	}
	if _, err := in.Apply(context.Background(), []Scheduled{{Name: "mine", When: "06:00"}}); err == nil || !strings.Contains(err.Error(), "not written by aimux") {
		t.Errorf("err = %v", err)
	}
	if raw, err := os.ReadFile(mine); err != nil || string(raw) != `{"Label":"com.other.job"}` { // #nosec G304 -- the test's own file
		t.Errorf("the owner's file is now %q, %v", raw, err)
	}
}

func TestInstall_SaysWhichJobItCannotRemove(t *testing.T) {
	t.Parallel()
	in, is, set, _ := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}, {Name: "research", When: "07:00"}}); err != nil {
		t.Fatal(err)
	}
	digest, mine := in.path("digest"), in.path("mine")
	write(t, mine, `{"Label":"com.other.job"}`, 0o600)
	for _, path := range []string{digest, mine} {
		if err := os.Chmod(path, 0o660); err != nil { // #nosec G302 -- what the test is about
			t.Fatal(err)
		}
	}
	did, err := in.Apply(ctx, nil)
	if err == nil || !strings.Contains(err.Error(), digest) || !strings.Contains(err.Error(), "other users can write") || strings.Contains(err.Error(), mine) {
		t.Errorf("err = %v", err)
	}
	if !slices.Equal(did, []string{"research: removed"}) || !is("loaded-com.aimux.job.digest") {
		t.Errorf("did %q", did)
	}
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err == nil {
		t.Error("it was taken for one that is right")
	}
	write(t, in.path("zero"), string(in.file("zero", nil)), 0o600)
	set("loaded-com.aimux.job.zero") // and launchd has another job there
	if _, err := in.Apply(ctx, nil); err == nil || !strings.Contains(err.Error(), digest) || !strings.Contains(err.Error(), "aimux.job.zero") {
		t.Errorf("two that cannot be removed: %v", err)
	}
	if err := errors.Join(os.Chmod(digest, 0o600), os.Remove(in.path("zero"))); err != nil {
		t.Fatal(err)
	}
	if did, err := in.Apply(ctx, nil); err != nil || !slices.Equal(did, []string{"digest: removed"}) {
		t.Errorf("once it is right again: %q, %v", did, err)
	}
}

func TestInstall_ARunThatStartsMeanwhileIsNotStopped(t *testing.T) {
	t.Parallel()
	in, is, _, _ := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	// launchd still says it is at rest, and the run holds the job already.
	if err := os.MkdirAll(filepath.Join(in.Dir, "digest"), 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := lock(filepath.Join(in.Dir, "digest", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "07:00"}}); !errors.Is(err, ErrRunning) || !is("loaded-com.aimux.job.digest") {
		t.Errorf("err %v, loaded %v", err, is("loaded-com.aimux.job.digest"))
	}
}

func TestInstall_AFailedChangeKeepsTheOldSchedule(t *testing.T) {
	t.Parallel()
	in, is, set, home := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "launchctl")) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "launchctl"), strings.Replace(string(raw), "bootstrap) ", "bootstrap) [ -e no-new ] && { rm no-new; echo refused >&2; exit 1; }; ", 1), 0o700)
	set("no-new")
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "07:00"}}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("err = %v", err)
	}
	file, err := os.ReadFile(in.path("digest"))
	if err != nil || !strings.Contains(string(file), "<integer>6</integer>") || !is("loaded-com.aimux.job.digest") {
		t.Errorf("loaded %v, %v, file:\n%s", is("loaded-com.aimux.job.digest"), err, file)
	}
}

func TestInstall_ALabelInUseByAnotherFileIsNotTaken(t *testing.T) {
	t.Parallel()
	in, is, set, _ := installFixture(t)
	set("loaded-com.aimux.job.digest")
	if _, err := in.Apply(context.Background(), []Scheduled{{Name: "digest", When: "06:00"}}); err == nil || !strings.Contains(err.Error(), "not written by aimux") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(in.path("digest")); err == nil || !is("loaded-com.aimux.job.digest") {
		t.Error("the other job was replaced")
	}
}

func TestInstall_AFailedStartLeavesNoFile(t *testing.T) {
	t.Parallel()
	in, _, set, _ := installFixture(t)
	set("broken-bootstrap")
	if did, err := in.Apply(context.Background(), []Scheduled{{Name: "digest", When: "06:00"}}); err == nil || len(did) != 0 {
		t.Errorf("%q, %v", did, err)
	}
	if _, err := os.Stat(in.path("digest")); err == nil {
		t.Error("a job reported as failed would start at the next login")
	}
}

func TestInstall_NoAnswerIsNoYes(t *testing.T) {
	t.Parallel()
	in, _, set, _ := installFixture(t)
	want := []Scheduled{{Name: "digest", When: "06:00"}}
	if _, err := in.Apply(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	set("broken-print")
	if did, err := in.Apply(context.Background(), want); err == nil {
		t.Errorf("launchd did not say how the job stands, and it said %q", did)
	}
}

func TestInstall_AnotherJobUnderItsLabelIsLeftAlone(t *testing.T) {
	t.Parallel()
	in, is, _, home := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "loaded-com.aimux.job.digest")
	loaded, err := os.ReadFile(file) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	own := string(loaded)
	for what, theirs := range map[string]string{ // aimux's file is there, and launchd has something else
		"other command":              strings.ReplaceAll(own, "/bin/aimux", "/bin/other"),
		"other program":              strings.Replace(own, "program = /bin/aimux", "program = /bin/other", 1),
		"from a folder like aimux's": own[:strings.Index(own, "\tpath = ")] + "\tpath = /opt/aimux-job-backup/com.aimux.job.digest.plist\n",
		"from elsewhere":             own[:strings.Index(own, "\tpath = ")] + "\tpath = /opt/theirs/com.aimux.job.digest.plist\n",
		"from a file of theirs":      own[:strings.Index(own, "\tpath = ")] + "\tpath = " + filepath.Join(in.Launchd.Dir, "theirs.plist") + "\n",
	} {
		write(t, file, theirs, 0o600)
		for _, want := range [][]Scheduled{{{Name: "digest", When: "06:00"}}, {{Name: "digest", When: "07:00"}}, nil} {
			if did, err := in.Apply(ctx, want); err == nil || !strings.Contains(err.Error(), "not written by aimux") || !is("loaded-com.aimux.job.digest") {
				t.Errorf("%s, %v: %q, %v, loaded %v", what, want, did, err, is("loaded-com.aimux.job.digest"))
			}
		}
	}
	// After a login launchd has it from its own folder.
	write(t, file, own[:strings.Index(own, "\tpath = ")]+"\tpath = "+in.path("digest")+"\n", 0o600)
	if did, err := in.Apply(ctx, nil); err != nil || !slices.Equal(did, []string{"digest: removed"}) {
		t.Errorf("%q, %v", did, err)
	}
}

// rewriteLaunchctl changes the stand-in for launchctl.
func rewriteLaunchctl(t *testing.T, home, old, new string) {
	t.Helper()
	path := filepath.Join(home, "launchctl")
	raw, err := os.ReadFile(path) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, strings.Replace(string(raw), old, new, 1), 0o700)
}

func TestInstall_CtrlCStopsBetweenJobsAndNotInsideOne(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"bootout", "bootstrap"} {
		in, is, set, home := installFixture(t)
		if _, err := in.Apply(context.Background(), []Scheduled{{Name: "one", When: "06:00"}, {Name: "two", When: "06:00"}}); err != nil {
			t.Fatal(err)
		}
		rewriteLaunchctl(t, home, step+`) `, step+`) [ -e hold ] && { rm hold; touch held; while [ ! -e go ]; do sleep 0.01; done; }; `)
		set("hold")
		ctx, stop := context.WithCancel(context.Background())
		go func() {
			for !is("held") {
				time.Sleep(time.Millisecond)
			}
			stop()
			time.Sleep(50 * time.Millisecond) // time enough to be cut off, if it were
			set("go")
		}()
		did, err := in.Apply(ctx, []Scheduled{{Name: "one", When: "07:00"}, {Name: "two", When: "07:00"}})
		if !errors.Is(err, context.Canceled) || !slices.Equal(did, []string{"one: changed"}) {
			t.Errorf("%s: %q, %v", step, did, err)
		}
		for name, hour := range map[string]string{"one": "7", "two": "6"} {
			file, err := os.ReadFile(in.path(name))
			if err != nil || !strings.Contains(string(file), "<integer>"+hour+"</integer>") || !is("loaded-com.aimux.job."+name) {
				t.Errorf("%s: %s is loaded %v, %v, file:\n%s", step, name, is("loaded-com.aimux.job."+name), err, file)
			}
		}
	}
}

func TestInstall_LaunchdTookItAndSaidNo(t *testing.T) {
	t.Parallel()
	in, is, _, home := installFixture(t)
	rewriteLaunchctl(t, home, `> "loaded-$job"; printf`, `> "loaded-$job"; trap 'exit 1' EXIT; printf`)
	did, err := in.Apply(context.Background(), []Scheduled{{Name: "digest", When: "06:00"}})
	if err != nil || !slices.Equal(did, []string{"digest: added"}) || !is("loaded-com.aimux.job.digest") {
		t.Errorf("%q, %v", did, err)
	}
	if _, err := os.Stat(in.path("digest")); err != nil {
		t.Error("launchd has the job, and its file is gone")
	}
}

func TestInstall_LetGoOfAndNotConfirmed(t *testing.T) {
	t.Parallel()
	in, is, _, home := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	rewriteLaunchctl(t, home, `bootout) `, `bootout) rm -f "loaded-$job"; echo "no answer" >&2; exit 1; `)
	for _, want := range [][]Scheduled{{{Name: "digest", When: "07:00"}}, nil} {
		if did, err := in.Apply(ctx, want); err == nil || len(did) != 0 || !is("loaded-com.aimux.job.digest") {
			t.Errorf("%v: %q, %v, loaded %v", want, did, err, is("loaded-com.aimux.job.digest"))
		}
	}
}

func TestInstall_AFileThatComesDuringTheChangeStays(t *testing.T) {
	t.Parallel()
	for _, want := range [][]Scheduled{{{Name: "digest", When: "07:00"}}, nil} {
		in, _, _, home := installFixture(t)
		ctx := context.Background()
		if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
			t.Fatal(err)
		}
		rewriteLaunchctl(t, home, `bootout) `, `bootout) echo theirs > '`+in.path("digest")+`'; `)
		if did, err := in.Apply(ctx, want); err == nil || len(did) != 0 {
			t.Errorf("%v: %q, %v", want, did, err)
		}
		if raw, err := os.ReadFile(in.path("digest")); err != nil || string(raw) != "theirs\n" {
			t.Errorf("%v: the other file is now %q, %v", want, raw, err)
		}
	}
}

func TestInstall_AFileThatComesMeanwhileIsNotOverwritten(t *testing.T) {
	t.Parallel()
	in, _, _, home := installFixture(t)
	raw, err := os.ReadFile(filepath.Join(home, "launchctl")) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	second := in.path("second")
	write(t, filepath.Join(home, "launchctl"), strings.Replace(string(raw), `bootstrap) `, `bootstrap) echo theirs > '`+second+`'; `, 1), 0o700)
	if _, err := in.Apply(context.Background(), []Scheduled{{Name: "first", When: "06:00"}, {Name: "second", When: "06:00"}}); err == nil || !strings.Contains(err.Error(), "not written by aimux") {
		t.Errorf("err = %v", err)
	}
	if raw, err := os.ReadFile(second); err != nil || string(raw) != "theirs\n" { // #nosec G304 -- the test's own file
		t.Errorf("the other file is now %q, %v", raw, err)
	}
}

func TestInstall_AFileThatCannotBeRemovedStaysPaused(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may remove it")
	}
	in, is, _, _ := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	if err := in.Launchd.Pause(ctx, "com.aimux.job.digest"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(in.Launchd.Dir, 0o500); err != nil { // #nosec G302 -- a folder
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(in.Launchd.Dir, 0o700) }) // #nosec G302 -- a folder
	if _, err := in.Apply(ctx, nil); err == nil || !is("disabled-com.aimux.job.digest") {
		t.Errorf("err %v, paused %v", err, is("disabled-com.aimux.job.digest"))
	}
}

func TestInstall_ARemovalThatFailsCanBeDoneAgain(t *testing.T) {
	t.Parallel()
	in, is, set, home := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	if err := in.Launchd.Pause(ctx, "com.aimux.job.digest"); err != nil {
		t.Fatal(err)
	}
	set("broken-enable")
	if _, err := in.Apply(ctx, nil); err == nil {
		t.Error("the pause is still there, and it says nothing")
	}
	if err := os.Remove(filepath.Join(home, "broken-enable")); err != nil {
		t.Fatal(err)
	}
	if did, err := in.Apply(ctx, nil); err != nil || !slices.Equal(did, []string{"digest: removed"}) || is("disabled-com.aimux.job.digest") {
		t.Errorf("%q, %v, paused %v", did, err, is("disabled-com.aimux.job.digest"))
	}
}

// pausedDigest is an installed job that is paused.
func pausedDigest(t *testing.T) (*Installer, func(string) bool, string) {
	t.Helper()
	in, is, _, home := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	if err := in.Launchd.Pause(ctx, "com.aimux.job.digest"); err != nil {
		t.Fatal(err)
	}
	return in, is, home
}

func TestInstall_ARemovalThatFailsStaysPaused(t *testing.T) {
	t.Parallel()
	in, is, home := pausedDigest(t)
	rewriteLaunchctl(t, home, `enable) rm`, `enable) echo theirs > '`+in.path("digest")+`'; rm`)
	if did, err := in.Apply(context.Background(), nil); err == nil || len(did) != 0 || !is("disabled-com.aimux.job.digest") {
		t.Errorf("another file: %q, %v, paused %v", did, err, is("disabled-com.aimux.job.digest"))
	}
	if raw, err := os.ReadFile(in.path("digest")); err != nil || string(raw) != "theirs\n" {
		t.Errorf("the other file is now %q, %v", raw, err)
	}

	in, is, home = pausedDigest(t)
	rewriteLaunchctl(t, home, `enable) rm -f "disabled-$job"`, `enable) rm -f "disabled-$job"; exit 1`)
	if _, err := in.Apply(context.Background(), nil); err == nil || !is("disabled-com.aimux.job.digest") {
		t.Errorf("enabled and said no: %v, paused %v", err, is("disabled-com.aimux.job.digest"))
	}
}

func TestInstall_RefusedByLaunchd(t *testing.T) {
	t.Parallel()
	for _, had := range []bool{false, true} {
		for name, c := range map[string]struct {
			bootstrap, print string
			file             string // what has to be in the job's file afterwards
		}{
			"someone replaces the file while aimux asks": {`touch asked; exit 1; `, `[ -e asked ] && echo theirs > 'PATH'; `, "theirs"},
			"launchd does not say whether it took it":    {`touch asked; exit 1; `, `[ -e asked ] && exit 1; `, "<integer>7</integer>"},
		} {
			in, _, _, home := installFixture(t)
			ctx := context.Background()
			if had {
				if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
					t.Fatal(err)
				}
			}
			rewriteLaunchctl(t, home, `bootstrap) `, `bootstrap) `+c.bootstrap)
			rewriteLaunchctl(t, home, `print) `, `print) `+strings.Replace(c.print, "PATH", in.path("digest"), 1))
			if did, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "07:00"}}); err == nil || len(did) != 0 {
				t.Errorf("%s, had %v: %q, %v", name, had, did, err)
			}
			if raw, err := os.ReadFile(in.path("digest")); err != nil || !strings.Contains(string(raw), c.file) {
				t.Errorf("%s, had %v: the file is now %q, %v", name, had, raw, err)
			}
		}
	}
}

func TestInstall_AnotherRegistrationIsNotThisOne(t *testing.T) {
	t.Parallel()
	in, _, _, home := installFixture(t)
	ctx := context.Background()
	if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
		t.Fatal(err)
	}
	// Someone loads the old file meanwhile, so launchd has the job, with the old schedule.
	rewriteLaunchctl(t, home, `bootstrap) `, `bootstrap) set -- "$1" "$2" '`+in.path("digest")+`'; trap 'exit 1' EXIT; `)
	if did, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "07:00"}}); err == nil || len(did) != 0 {
		t.Errorf("%q, %v", did, err)
	}
	if raw, err := os.ReadFile(in.path("digest")); err != nil || !strings.Contains(string(raw), "<integer>6</integer>") {
		t.Errorf("the file is now %q, %v", raw, err)
	}
}

func TestInstall_APipeInTheWayDoesNotHoldItUp(t *testing.T) {
	t.Parallel()
	for _, want := range [][]Scheduled{{{Name: "digest", When: "07:00"}}, nil} {
		in, _, _, _ := installFixture(t)
		if err := syscall.Mkfifo(in.path("digest"), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := in.Apply(context.Background(), want); done <- err }()
		select {
		case err := <-done:
			if (err == nil) != (want == nil) {
				t.Errorf("%v: %v", want, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%v: it waits for the pipe", want)
		}
	}
}

func TestInstall_AJobSomeoneElseRemovesMeanwhileStaysAway(t *testing.T) {
	t.Parallel()
	for _, want := range [][]Scheduled{{{Name: "digest", When: "07:00"}}, nil} {
		in, is, _, home := installFixture(t)
		ctx := context.Background()
		if _, err := in.Apply(ctx, []Scheduled{{Name: "digest", When: "06:00"}}); err != nil {
			t.Fatal(err)
		}
		rewriteLaunchctl(t, home, `bootout) `, `bootout) rm -f "loaded-$job" '`+in.path("digest")+`'; exit 1; `)
		if did, err := in.Apply(ctx, want); err == nil || len(did) != 0 || is("loaded-com.aimux.job.digest") {
			t.Errorf("%v: %q, %v, loaded %v", want, did, err, is("loaded-com.aimux.job.digest"))
		}
	}
}

func TestInstall_AScheduleTooBigForAJobFileChangesNothing(t *testing.T) {
	t.Parallel()
	in, is, _, _ := installFixture(t)
	times := make([]string, 0, 24*60)
	for m := range 24 * 60 {
		times = append(times, fmt.Sprintf("%02d:%02d", m/60, m%60))
	}
	did, err := in.Apply(context.Background(), []Scheduled{{Name: "small", When: "06:00"}, {Name: "big", When: "Mon,Tue,Wed,Thu,Fri,Sat,Sun " + strings.Join(times, ",")}})
	if err == nil || !strings.Contains(err.Error(), "big") || len(did) != 0 || is("loaded-com.aimux.job.small") {
		t.Errorf("%q, %v", did, err)
	}
}
