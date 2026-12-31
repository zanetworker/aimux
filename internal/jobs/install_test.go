package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
