package jobs

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// OwnPrefix starts the launchd label of every job aimux writes the file of.
const OwnPrefix = "com.aimux.job."

// Scheduled is a job for launchd to start at its times through `aimux jobs exec <name>`.
type Scheduled struct {
	Name string
	When string // "Sun,Wed 01:00", "07:30,13:30" or "daily 07:30"
}

// Installer keeps aimux's own launchd job files as the owner's settings say.
type Installer struct {
	Launchd *Launchd
	LogDir  string // each job's own log goes here
	Dir     string // the SandboxRunner's: a run holds a lock in it
	Aimux   string // the program the files start
	Path    string // the PATH it gets, since launchd's own has no openshell
}

// Apply adds, changes and removes aimux's job files and says what it did. It stops at a job that runs: loading its
// new file would end the run. A paused job stays paused.
func (in *Installer) Apply(ctx context.Context, want []Scheduled) (did []string, err error) {
	files := map[string][]byte{}
	for _, s := range want {
		times, err := parseSchedule(s.When)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
		if files[s.Name] = in.file(s.Name, times); len(files[s.Name]) > maxJobFile {
			return nil, fmt.Errorf("%s: its schedule has too many times", s.Name)
		}
	}
	for _, dir := range []string{in.LogDir, in.Launchd.Dir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	unlock, err := lockWait(ctx, in.Launchd.LockPath)
	if err != nil {
		return nil, err
	}
	defer unlock()
	for _, s := range want { // all of them before the first change, and each again at its turn
		if _, err := in.before(s.Name); err != nil {
			return nil, err
		}
	}
	paused, err := in.Launchd.disabled(ctx)
	if err != nil {
		return nil, err
	}
	// A change that has begun goes on to its end also after Ctrl-C: cut off inside, nobody knows what launchd has. Each
	// step has its own time limit.
	stopped, ctx := ctx, context.WithoutCancel(ctx)
	for _, s := range want {
		if stopped.Err() != nil {
			return did, stopped.Err()
		}
		old, err := in.before(s.Name)
		if err != nil {
			return did, err
		}
		same, had := string(old) == string(files[s.Name]), old != nil
		off := paused[OwnPrefix+s.Name]
		stands, err := in.ask(ctx, s.Name, old)
		if err != nil {
			return did, err
		}
		if same && (off || stands.state != Off) {
			continue
		}
		if err := in.unload(ctx, s.Name, stands); err != nil {
			return did, errors.Join(err, in.reload(ctx, s.Name, old, err))
		}
		if err := in.replace(s.Name, old, files[s.Name]); err != nil {
			if in.still(s.Name, old) == nil {
				err = errors.Join(err, in.restore(ctx, s.Name, old, old, stands.state != Off))
			}
			return did, err
		}
		what := s.Name + ": added"
		if had {
			what = s.Name + ": changed"
		}
		if off {
			did = append(did, what+", still paused")
			continue
		}
		if err := in.load(ctx, s.Name, files[s.Name]); errors.Is(err, errUnsure) {
			return did, err // the file stays: if launchd has the job, it is this one, and else the next apply loads it
		} else if err != nil {
			return did, errors.Join(err, in.restore(ctx, s.Name, files[s.Name], old, stands.state != Off))
		}
		did = append(did, what)
	}
	paths, err := filepath.Glob(in.path("*"))
	if err != nil {
		return did, err
	}
	var left []error
	for _, path := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), OwnPrefix), ".plist")
		if files[name] != nil {
			continue
		}
		if stopped.Err() != nil {
			return did, errors.Join(append(left, stopped.Err())...)
		}
		old, err := readRegular(path)
		if !written(name, old) {
			continue // the owner's, not aimux's
		}
		if err != nil {
			left = append(left, fmt.Errorf("%s: not removed: %w: %s", name, err, path))
			continue
		}
		stands, err := in.ask(ctx, name, old)
		if err != nil {
			return did, errors.Join(append(left, err)...)
		}
		if err := in.unload(ctx, name, stands); err != nil {
			return did, errors.Join(append(left, err, in.reload(ctx, name, old, err))...)
		}
		if paused[OwnPrefix+name] { // or a later job of this name would start out paused
			err = in.Launchd.launchctl(ctx, "enable", target(OwnPrefix+name))
		}
		if err == nil {
			err = in.replace(name, old, nil) // last: the file is how the next apply finds what is left to do
		}
		if err != nil {
			if paused[OwnPrefix+name] {
				err = errors.Join(err, in.Launchd.launchctl(ctx, "disable", target(OwnPrefix+name)))
			}
			return did, errors.Join(append(left, err)...)
		}
		did = append(did, name+": removed")
	}
	return did, errors.Join(left...)
}

func (in *Installer) path(name string) string {
	return filepath.Join(in.Launchd.Dir, OwnPrefix+name+".plist")
}

// ask asks launchd about a job of aimux's, file being its job file, nil for none. It is an error when launchd has
// something else under its label: launchd goes by the label and not by the file.
func (in *Installer) ask(ctx context.Context, name string, file []byte) (launchdFacts, error) {
	stands := in.Launchd.ask(ctx, OwnPrefix+name)
	if stands.silent {
		return stands, fmt.Errorf("%s: %s", name, stands.problem)
	}
	if stands.state != Off && !in.ours(name, stands, file) {
		return stands, fmt.Errorf("launchd has a job %s that was not written by aimux; unload it or rename the job %s", OwnPrefix+name, name)
	}
	return stands, nil
}

// ours reports whether what launchd has is what this job file says, and came from it or from the copy load makes.
func (in *Installer) ours(name string, has launchdFacts, file []byte) bool {
	from := has.from == in.path(name) ||
		filepath.Base(has.from) == OwnPrefix+name+".plist" && filepath.Dir(filepath.Dir(has.from)) == in.Launchd.copies()
	return from && len(has.command) > 0 && has.program == has.command[0] && bytes.Contains(file, []byte(arguments(has.command)))
}

// restore puts a job back as it was before a change that failed: its file, which is now what the change made of it, and
// whether launchd had it.
func (in *Installer) restore(ctx context.Context, name string, now, before []byte, loaded bool) error {
	if err := in.replace(name, now, before); err != nil || !loaded {
		return err
	}
	return in.load(ctx, name, before)
}

// reload gives launchd a job back that it let go of although unload failed with why.
func (in *Installer) reload(ctx context.Context, name string, file []byte, why error) error {
	if errors.Is(why, ErrRunning) || in.Launchd.ask(ctx, OwnPrefix+name).state != Off {
		return nil
	}
	if err := in.still(name, file); err != nil { // someone else took it away, and not only from launchd
		return err
	}
	return in.load(ctx, name, file)
}

// load gives launchd a job with this file, whatever is at the file's path by now.
func (in *Installer) load(ctx context.Context, name string, file []byte) error {
	return in.Launchd.loadFile(ctx, jobFile{name: name, label: OwnPrefix + name, path: in.path(name)}, file)
}

// replace changes a job's file, as long as it is still what it was. nil is no file, before and after.
func (in *Installer) replace(name string, was, file []byte) error {
	if err := in.still(name, was); err != nil {
		return err
	}
	switch {
	case file != nil:
		return writeWhole(in.path(name), file)
	case was != nil:
		return os.Remove(in.path(name))
	}
	return nil
}

// still is an error when a job's file is no longer what it was, nil for none: then it is someone else's now.
func (in *Installer) still(name string, was []byte) error {
	now, err := in.read(name)
	if err == nil && ((now == nil) != (was == nil) || !bytes.Equal(now, was)) {
		err = fmt.Errorf("%s changed meanwhile, so it was left as it is; run this again", in.path(name))
	}
	return err
}

// before is a job's file as it is now, nil for none. It is an error when it is not aimux's.
func (in *Installer) before(name string) ([]byte, error) {
	old, err := in.read(name)
	if err == nil && old != nil && !written(name, old) {
		err = fmt.Errorf("%s was not written by aimux and is in the way of the job %s; move it or rename the job", in.path(name), name)
	}
	return old, err
}

func (in *Installer) read(name string) ([]byte, error) {
	raw, err := readRegular(in.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", in.path(name), err)
	}
	return raw, nil
}

// writtenBy is in every job file aimux writes.
const writtenBy = "Written by `aimux jobs apply`"

// written reports whether aimux wrote this file, for the job of this name.
func written(name string, file []byte) bool {
	return bytes.Contains(file, []byte(writtenBy)) && bytes.Contains(file, []byte("<string>"+OwnPrefix+name+"</string>"))
}

// unload takes a job that is at rest from launchd. Meanwhile it holds the lock a run needs, so launchd starting one at
// this very moment does not get a run cut off.
func (in *Installer) unload(ctx context.Context, name string, stands launchdFacts) error {
	if err := (standing{file: jobFile{name: name}, did: stands}).rests(); err != nil {
		return err
	}
	if stands.state == Off {
		return nil
	}
	dir := filepath.Join(in.Dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := lock(filepath.Join(dir, "lock"))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer unlock()
	return in.Launchd.unload(ctx, OwnPrefix+name)
}

// file is the launchd job file of one job.
func (in *Installer) file(name string, times []calendarTime) []byte {
	var b strings.Builder
	text := func(tag, s string) {
		b.WriteString("<" + tag + ">")
		_ = xml.EscapeText(&b, []byte(s)) // a strings.Builder does not fail
		b.WriteString("</" + tag + ">\n")
	}
	b.WriteString(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` +
		"\n<!-- " + writtenBy + " from ~/.aimux/config.yaml; changes made here are lost. -->\n<plist version=\"1.0\">\n<dict>\n")
	text("key", "Label")
	text("string", OwnPrefix+name)
	text("key", "ProgramArguments")
	b.WriteString(arguments([]string{in.Aimux, "jobs", "exec", name}))
	text("key", "EnvironmentVariables")
	b.WriteString("<dict>\n")
	text("key", "PATH")
	text("string", in.Path)
	b.WriteString("</dict>\n")
	for _, stream := range []string{"StandardOutPath", "StandardErrorPath"} {
		text("key", stream)
		text("string", filepath.Join(in.LogDir, name+".log"))
	}
	text("key", "StartCalendarInterval")
	b.WriteString("<array>\n")
	for _, t := range times {
		b.WriteString("<dict>\n")
		for _, part := range []struct {
			key   string
			value *int
		}{{"Weekday", t.Weekday}, {"Hour", t.Hour}, {"Minute", t.Minute}} {
			if part.value != nil {
				text("key", part.key)
				text("integer", strconv.Itoa(*part.value))
			}
		}
		b.WriteString("</dict>\n")
	}
	b.WriteString("</array>\n</dict>\n</plist>\n")
	return []byte(b.String())
}

// arguments is a command as it stands in a job file.
func arguments(command []string) string {
	var b strings.Builder
	b.WriteString("<array>\n")
	for _, arg := range command {
		b.WriteString("<string>")
		_ = xml.EscapeText(&b, []byte(arg)) // a strings.Builder does not fail
		b.WriteString("</string>\n")
	}
	b.WriteString("</array>\n")
	return b.String()
}

// parseSchedule reads "[days] times": days as "Sun,Wed" or "daily", times as "07:30,13:30".
func parseSchedule(text string) ([]calendarTime, error) {
	bad := fmt.Errorf(`the schedule %q is not one aimux reads; write it like "02:00", "daily 07:30,13:30" or "Sun,Wed 01:00"`, text)
	parts := strings.Fields(text)
	if len(parts) == 0 || len(parts) > 2 {
		return nil, bad
	}
	days := []*int{nil}
	if len(parts) == 2 && !strings.EqualFold(parts[0], "daily") {
		days = nil
		for word := range strings.SplitSeq(parts[0], ",") {
			at := slices.IndexFunc([]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}, func(d string) bool { return strings.EqualFold(d, word) })
			if at < 0 {
				return nil, bad
			}
			days = append(days, &at)
		}
	}
	var all []calendarTime
	for _, day := range days {
		for clock := range strings.SplitSeq(parts[len(parts)-1], ",") {
			at, err := time.Parse("15:04", clock)
			if err != nil {
				return nil, bad
			}
			hour, minute := at.Hour(), at.Minute()
			all = append(all, calendarTime{Weekday: day, Hour: &hour, Minute: &minute})
		}
	}
	return all, nil
}
